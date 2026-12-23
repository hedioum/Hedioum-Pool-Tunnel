// Package users is the foreign's book of people who connect with keys of their own:
// which keys open the server, who each session belongs to, the traffic each user
// used, and whether a user may open a stream right now (expiry, quota, devices).
//
// The owner's key (the config's auth_token, also the hubs' key) is part of the key
// set but has no limits and no usage record.
package users

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// Status says whether a session may open streams, and why not.
type Status string

const (
	OK       Status = "ok"
	Disabled Status = "disabled"
	Expired  Status = "expired"
	Quota    Status = "quota"   // the traffic allowance is used up
	Devices  Status = "devices" // other devices are using this user
)

// activeWindow is how long a session counts as in use after it last received
// anything. Every client pings each pipe every 20-45 s, so a living device always
// stays inside it, and a device that left stops counting after it.
const activeWindow = 60 * time.Second

// Manager holds the key set, the live sessions and the usage of every user.
type Manager struct {
	master    string
	usagePath string

	mu    sync.Mutex
	users map[string]*user // by key
	keys  atomic.Pointer[[]string]
	usage map[string]*counter // by user name; survives key resets
	dirty bool
}

type user struct {
	cfg      config.User
	usage    *counter
	sessions map[*Session]struct{}
	state    Status // last state seen by Enforce
}

type counter struct {
	Up    atomic.Int64
	Down  atomic.Int64
	Seen  atomic.Int64 // unix seconds of the last session
	Reset atomic.Int64 // unix seconds of the last reset (config.User.UsageReset)
}

type usageRecord struct {
	Up       int64 `json:"up"`
	Down     int64 `json:"down"`
	LastSeen int64 `json:"last_seen,omitempty"`
	ResetAt  int64 `json:"reset_at,omitempty"`
}

// New builds the manager for the master key and users, loading the usage file at
// usagePath ("" keeps usage in memory only).
func New(master string, list []config.User, usagePath string) *Manager {
	m := &Manager{master: master, usagePath: usagePath, users: map[string]*user{}, usage: map[string]*counter{}}
	m.loadUsage()
	m.Update(list)
	return m
}

func (m *Manager) loadUsage() {
	if m.usagePath == "" {
		return
	}
	b, err := os.ReadFile(m.usagePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("user usage file unreadable; counting from zero", "path", m.usagePath, "err", err)
		}
		return
	}
	var recs map[string]usageRecord
	if err := json.Unmarshal(b, &recs); err != nil {
		slog.Warn("user usage file damaged; counting from zero", "path", m.usagePath, "err", err)
		return
	}
	for name, r := range recs {
		c := &counter{}
		c.Up.Store(r.Up)
		c.Down.Store(r.Down)
		c.Seen.Store(r.LastSeen)
		c.Reset.Store(r.ResetAt)
		m.usage[name] = c
	}
}

// Keys lists every key that opens the server, the master first. The slice is
// shared: callers must not change it.
func (m *Manager) Keys() []string {
	if m == nil {
		return nil
	}
	return *m.keys.Load()
}

// Update replaces the user list (a reload). Sessions of removed users, and of users
// whose key changed, are closed; the limits of the others apply from now on.
func (m *Manager) Update(list []config.User) {
	m.mu.Lock()
	next := make(map[string]*user, len(list))
	keys := []string{m.master}
	var drop []*Session
	for _, cu := range list {
		u := m.users[cu.Key]
		if u == nil {
			u = &user{sessions: map[*Session]struct{}{}, state: OK}
		}
		u.cfg = cu
		c := m.usage[cu.Name]
		if c == nil {
			c = &counter{}
			m.usage[cu.Name] = c
		}
		if u.usage != c {
			// Only a user seen for the first time gets here (the name and key of an
			// existing user stay with one counter), so no open session reads it.
			u.usage = c
		}
		if r := cu.UsageReset.Unix(); !cu.UsageReset.IsZero() && r > u.usage.Reset.Load() {
			u.usage.Up.Store(0)
			u.usage.Down.Store(0)
			u.usage.Reset.Store(r)
			m.dirty = true
		}
		next[cu.Key] = u
		keys = append(keys, cu.Key)
	}
	for k, u := range m.users {
		if next[k] == nil {
			for s := range u.sessions {
				drop = append(drop, s)
			}
		}
	}
	names := map[string]bool{}
	for _, cu := range list {
		names[cu.Name] = true
	}
	for name := range m.usage {
		if !names[name] {
			delete(m.usage, name)
			m.dirty = true
		}
	}
	m.users = next
	m.keys.Store(&keys)
	m.mu.Unlock()
	for _, s := range drop {
		s.closeSession()
	}
	m.Enforce()
}

// Session is one authenticated pipe.
type Session struct {
	m        *Manager
	u        *user    // nil for the master key; its cfg is read under m.mu only
	name     string   // the user's name when the pipe opened
	usage    *counter // the user's counter (the same one across reloads)
	ip       string
	device   string // what counts as one device: the id the app gave, or the address by /24 or /64; under m.mu
	named    bool   // the device was named by the app
	close    func()
	active   atomic.Int64 // unix nanoseconds of the last read
	admitted atomic.Bool  // served a stream: this device holds a device slot
	once     sync.Once
}

// Open registers a pipe that authenticated with key from ip. close tears the pipe
// down (used when the user is removed or runs out). It returns nil when key no
// longer opens the server (removed between the handshake and now).
func (m *Manager) Open(key, ip string, close func()) *Session {
	if m == nil { // no user book (tests): every pipe is the owner's
		return &Session{ip: ip, close: close}
	}
	s := &Session{m: m, ip: ip, device: deviceOf(ip), close: close}
	s.active.Store(time.Now().UnixNano())
	if key == m.master {
		return s
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[key]
	if u == nil {
		return nil
	}
	s.u, s.name, s.usage = u, u.cfg.Name, u.usage
	u.sessions[s] = struct{}{}
	u.usage.Seen.Store(time.Now().Unix())
	m.dirty = true
	return s
}

// SetDevice counts the session as the device id names instead of by its address.
// It is said once, before the pipe carries anything; later calls are ignored.
func (s *Session) SetDevice(id []byte) {
	if s == nil || s.m == nil || len(id) == 0 {
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.named || s.admitted.Load() {
		return
	}
	s.device, s.named = "id:"+hex.EncodeToString(id), true
}

// Owner reports whether the session uses the master key.
func (s *Session) Owner() bool { return s == nil || s.u == nil }

// User is the session's user name ("" for the owner).
func (s *Session) User() string {
	if s == nil {
		return ""
	}
	return s.name
}

// Close unregisters the session (the pipe is gone).
func (s *Session) Close() {
	if s == nil || s.u == nil {
		return
	}
	s.m.mu.Lock()
	delete(s.u.sessions, s)
	s.m.mu.Unlock()
}

func (s *Session) closeSession() {
	s.once.Do(func() {
		if s.close != nil {
			s.close()
		}
	})
}

// Conn wraps the pipe's plaintext conn so its traffic is counted and its activity
// seen. The owner's pipes are not counted.
func (s *Session) Conn(c net.Conn) net.Conn {
	if s == nil {
		return c
	}
	return &countConn{Conn: c, s: s}
}

type countConn struct {
	net.Conn
	s *Session
}

func (c *countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.s.active.Store(time.Now().UnixNano())
		if c.s.usage != nil {
			c.s.usage.Up.Add(int64(n))
		}
	}
	return n, err
}

func (c *countConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 && c.s.usage != nil {
		c.s.usage.Down.Add(int64(n))
	}
	return n, err
}

// Allow decides whether the session may open a stream now. An allowed session
// takes one of its user's device slots for as long as it stays in use.
func (s *Session) Allow() Status { return s.check(true) }

func (s *Session) check(admit bool) Status {
	if s == nil || s.u == nil {
		return OK
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	st := s.m.stateLocked(s.u, time.Now())
	if st != OK {
		return st
	}
	if max := s.u.cfg.MaxDevices; max > 0 && !s.admitted.Load() {
		if s.m.otherDevicesLocked(s) >= max {
			return Devices
		}
	}
	if admit {
		s.admitted.Store(true)
	}
	return OK
}

// otherDevicesLocked counts the addresses, other than s's, that hold a device slot
// of s's user and are in use.
func (m *Manager) otherDevicesLocked(s *Session) int {
	cutoff := time.Now().Add(-activeWindow).UnixNano()
	devs := map[string]bool{}
	for o := range s.u.sessions {
		if o.device != s.device && o.admitted.Load() && o.active.Load() >= cutoff {
			devs[o.device] = true
		}
	}
	return len(devs)
}

// deviceOf is what counts as one device: the address, widened to its /24 (IPv4) or
// /64 (IPv6). A phone behind a carrier NAT may show a few addresses of one pool for
// its pipes, and must not count as several devices; two homes rarely share a /24.
func deviceOf(ip string) string {
	a := net.ParseIP(ip)
	switch {
	case a == nil:
		return ip
	case a.To4() != nil:
		return a.Mask(net.CIDRMask(24, 32)).String()
	default:
		return a.Mask(net.CIDRMask(64, 128)).String()
	}
}

func (m *Manager) stateLocked(u *user, now time.Time) Status {
	switch {
	case u.cfg.Disabled:
		return Disabled
	case !u.cfg.Expires.IsZero() && !now.Before(u.cfg.Expires):
		return Expired
	case u.cfg.QuotaBytes > 0 && u.usage.Up.Load()+u.usage.Down.Load() >= u.cfg.QuotaBytes:
		return Quota
	}
	return OK
}

// Enforce closes, once, the pipes of every user that just stopped being allowed
// (expired, out of traffic, disabled). The apps reconnect, authenticate, and are
// told why their streams are refused; those new pipes are left open.
func (m *Manager) Enforce() {
	now := time.Now()
	var drop []*Session
	m.mu.Lock()
	for _, u := range m.users {
		st := m.stateLocked(u, now)
		if st != OK && u.state == OK {
			for s := range u.sessions {
				drop = append(drop, s)
			}
		}
		u.state = st
	}
	m.mu.Unlock()
	for _, s := range drop {
		s.closeSession()
	}
}

// Run enforces the limits and saves the usage until stop closes, then saves once more.
func (m *Manager) Run(stop <-chan struct{}) {
	enforce := time.NewTicker(10 * time.Second)
	save := time.NewTicker(time.Minute)
	defer enforce.Stop()
	defer save.Stop()
	for {
		select {
		case <-stop:
			m.Save()
			return
		case <-enforce.C:
			m.Enforce()
		case <-save.C:
			m.Save()
		}
	}
}

// Save writes the usage file when anything changed since the last save.
func (m *Manager) Save() {
	if m == nil || m.usagePath == "" {
		return
	}
	m.mu.Lock()
	recs := make(map[string]usageRecord, len(m.usage))
	changed := m.dirty
	for name, c := range m.usage {
		recs[name] = usageRecord{Up: c.Up.Load(), Down: c.Down.Load(), LastSeen: c.Seen.Load(), ResetAt: c.Reset.Load()}
	}
	for _, u := range m.users {
		if len(u.sessions) > 0 {
			changed = true
			u.usage.Seen.Store(time.Now().Unix())
			r := recs[u.cfg.Name]
			r.LastSeen = u.usage.Seen.Load()
			recs[u.cfg.Name] = r
		}
	}
	m.dirty = false
	m.mu.Unlock()
	if !changed {
		return
	}
	b, _ := json.Marshal(recs)
	if err := writeAtomic(m.usagePath, b); err != nil {
		slog.Warn("could not save user usage", "path", m.usagePath, "err", err)
	}
}

// Usage is what one user has used.
type Usage struct {
	Up, Down int64
	LastSeen time.Time
	Online   int // devices in use now
}

// UsageOf reports a user's usage.
func (m *Manager) UsageOf(name string) Usage {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out Usage
	if c := m.usage[name]; c != nil {
		out.Up, out.Down = c.Up.Load(), c.Down.Load()
		if t := c.Seen.Load(); t > 0 {
			out.LastSeen = time.Unix(t, 0)
		}
	}
	cutoff := time.Now().Add(-activeWindow).UnixNano()
	for _, u := range m.users {
		if u.cfg.Name != name {
			continue
		}
		devs := map[string]bool{}
		for s := range u.sessions {
			if s.admitted.Load() && s.active.Load() >= cutoff { // a refused device is not online
				devs[s.device] = true
			}
		}
		out.Online = len(devs)
	}
	return out
}

// Account is what a session may learn about its own user.
type Account struct {
	Owner      bool      `json:"owner,omitempty"`
	User       string    `json:"user,omitempty"`
	State      Status    `json:"state"`
	Used       int64     `json:"used,omitempty"`
	QuotaBytes int64     `json:"quota_bytes,omitempty"`
	Expires    time.Time `json:"expires,omitzero"`
	MaxDevices int       `json:"max_devices,omitempty"`
	// Routes (v0.14) are the user's current ways to reach the server, so an app learns
	// a relay added after its token was made. Older apps ignore it.
	Routes []pairing.Route `json:"routes,omitempty"`
}

// Account describes the session's user; State is what Allow would answer now.
func (s *Session) Account() Account {
	if s == nil || s.u == nil {
		return Account{Owner: true, State: OK}
	}
	st := s.check(false)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	c := s.u.cfg
	return Account{User: c.Name, State: st, Used: s.usage.Up.Load() + s.usage.Down.Load(),
		QuotaBytes: c.QuotaBytes, Expires: c.Expires, MaxDevices: c.MaxDevices}
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
