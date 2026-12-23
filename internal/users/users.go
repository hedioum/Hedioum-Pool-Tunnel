// Package users is the foreign's book of people who connect with keys of their own:
// which keys open the server, who each session belongs to, the traffic each user
// used, and whether a user may open a stream right now (expiry, quota, devices).
//
// The owner's key (the config's auth_token, also the hubs' key) is part of the key
// set but has no limits and no usage record.
//
// Relays (v0.14) are principals of their own: a relay's key opens a pipe that may
// only carry the streams of users the relay let in (tunproto.StreamAs), each served
// as that user's device (Relayed), and the relay's sync. A relay-only user's key does
// not open a direct pipe: it is not in the key set, so such a pipe meets the decoy.
package users

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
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

	byName    map[string]*user  // the users by name
	relays    map[string]*relay // by key
	relayList []config.Relay    // the relays in use, in file order
	gen       atomic.Int64      // changes with every change of users or relays (SyncGen)
	genCh     chan struct{}     // closed (and replaced) when gen moves on; under mu
	direct    atomic.Pointer[pairing.Route]

	// The lists RelayUsers derived, per relay id, for one generation: a relay asking
	// again and again costs no HKDF and holds mu only to copy the keys. One entry per
	// relay id ever asked about (a few). The lists are shared: never changed.
	cacheMu    sync.Mutex
	relayCache map[string]relayCached
}

type relayCached struct {
	gen  int64
	list []tunproto.RelayUser
}

type relay struct {
	cfg      config.Relay
	sessions map[*Session]struct{}
	relayed  int // the users' device sessions behind this relay, under m.mu
}

type user struct {
	cfg      config.User
	usage    *counter
	sessions map[*Session]struct{}
	relayed  map[string]*Session // the sessions of the user's devices behind relays, by device
	state    Status              // last state seen by Enforce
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
	m := &Manager{master: master, usagePath: usagePath, users: map[string]*user{}, usage: map[string]*counter{},
		byName: map[string]*user{}, relays: map[string]*relay{}}
	// A generation of this boot never repeats one of an earlier boot.
	m.gen.Store(time.Now().UnixNano())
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
// whose key changed, are closed; the limits of the others apply from now on. A user
// who became relay-only loses the direct pipes, one who became direct-only the
// streams through relays.
func (m *Manager) Update(list []config.User) {
	m.mu.Lock()
	next := make(map[string]*user, len(list))
	byName := make(map[string]*user, len(list))
	var drop []*Session
	var cut []net.Conn // streams through a relay the user lost, of sessions that stay
	for _, cu := range list {
		u := m.users[cu.Key]
		if u == nil {
			u = &user{sessions: map[*Session]struct{}{}, relayed: map[string]*Session{}, state: OK}
		}
		u.cfg = cu
		for s := range u.sessions {
			if (cu.Routes == config.RoutesRelay && !s.relayed) || (s.relayed && !relayedMay(cu, s)) {
				drop = append(drop, s)
				m.forgetLocked(s)
				continue
			}
			for c, r := range s.streams {
				if r != nil && !cu.MayUseRelay(r.cfg.ID) {
					cut = append(cut, c)
				}
			}
		}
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
		byName[cu.Name] = u
	}
	for k, u := range m.users {
		if next[k] == nil {
			for s := range u.sessions {
				drop = append(drop, s)
				m.forgetLocked(s)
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
	m.users, m.byName = next, byName
	m.rekeyLocked()
	m.mu.Unlock()
	for _, s := range drop {
		s.closeSession()
	}
	for _, c := range cut {
		c.Close()
	}
	m.Enforce()
}

// SetRelays replaces the relays (a reload). The pipes of removed relays, and of
// relays whose key or id changed, are closed. A relay without an id, or whose key is
// the master's or a user's, is left out.
func (m *Manager) SetRelays(list []config.Relay) {
	m.mu.Lock()
	next := make(map[string]*relay, len(list))
	var use []config.Relay
	var drop []*Session
	for _, cr := range list {
		if cr.Key == m.master || m.users[cr.Key] != nil || next[cr.Key] != nil {
			slog.Warn("a relay's key is already in use; the relay is left out", "relay", cr.Name)
			continue
		}
		if cr.ID == "" {
			slog.Warn("a relay has no id; the relay is left out", "relay", cr.Name)
			continue
		}
		r := m.relays[cr.Key]
		if r != nil && r.cfg.ID != cr.ID {
			for s := range r.sessions {
				drop = append(drop, s)
			}
			r = nil
		}
		if r == nil {
			r = &relay{sessions: map[*Session]struct{}{}}
		}
		r.cfg = cr
		next[cr.Key] = r
		use = append(use, cr)
	}
	for k, r := range m.relays {
		if next[k] == nil {
			for s := range r.sessions {
				drop = append(drop, s)
			}
		}
	}
	m.relays, m.relayList = next, use
	m.rekeyLocked()
	m.mu.Unlock()
	for _, s := range drop {
		s.closeSession()
	}
}

// rekeyLocked rebuilds the key set (the master first, then the users who may use a
// direct pipe, then the relays) and moves the generation on.
func (m *Manager) rekeyLocked() {
	keys := []string{m.master}
	for k, u := range m.users {
		if u.cfg.Routes != config.RoutesRelay {
			keys = append(keys, k)
		}
	}
	for k := range m.relays {
		if m.users[k] == nil {
			keys = append(keys, k)
		}
	}
	m.keys.Store(&keys)
	m.gen.Add(1)
	if m.genCh != nil {
		close(m.genCh)
	}
	m.genCh = make(chan struct{})
}

// Changed is closed once the users or relays change after the call (a relay's sync
// waits on it: a long poll).
func (m *Manager) Changed() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.genCh
}

// UserConfigs lists the users in use.
func (m *Manager) UserConfigs() []config.User {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]config.User, 0, len(m.users))
	for _, u := range m.users {
		out = append(out, u.cfg)
	}
	return out
}

// Relays lists the relays in use, in file order.
func (m *Manager) Relays() []config.Relay {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]config.Relay(nil), m.relayList...)
}

// SetDirect sets what the apps are told about reaching the foreign itself (the
// direct route): its address (when known), SNI and public mimic ports.
func (m *Manager) SetDirect(r pairing.Route) {
	r.Kind = pairing.RouteDirect
	m.direct.Store(&r)
}

// Direct is the direct route as last set (nil: none).
func (m *Manager) Direct() *pairing.Route {
	if m == nil {
		return nil
	}
	return m.direct.Load()
}

// RoutesOf lists the routes of user u (see RoutesFor).
func (m *Manager) RoutesOf(u config.User) []pairing.Route {
	m.mu.Lock()
	defer m.mu.Unlock()
	return RoutesFor(u, m.direct.Load(), m.relayList)
}

// SyncGen is the generation of the users and relays: it changes with every change.
func (m *Manager) SyncGen() int64 { return m.gen.Load() }

// RelayUsers lists the users relay name may let in (every route but direct-only, the
// disabled and limited ones too: the foreign refuses their streams with the reason)
// with the generation they belong to. Each key is the user's RelayAuthKey for that
// relay (from its id), never the user's own key, and the master key is never among
// them. A relay not in use gets nobody.
func (m *Manager) RelayUsers(name string) (int64, []tunproto.RelayUser) {
	type pending struct{ name, key string }
	m.mu.Lock()
	gen := m.gen.Load()
	id := ""
	for _, r := range m.relayList {
		if r.Name == name {
			id = r.ID
		}
	}
	if id == "" {
		m.mu.Unlock()
		return gen, []tunproto.RelayUser{}
	}
	m.cacheMu.Lock()
	c, ok := m.relayCache[id]
	m.cacheMu.Unlock()
	if ok && c.gen == gen {
		m.mu.Unlock()
		return gen, c.list
	}
	var todo []pending
	for _, u := range m.users {
		if !u.cfg.MayUseRelay(id) || u.cfg.Key == m.master {
			continue
		}
		todo = append(todo, pending{u.cfg.Name, u.cfg.Key})
	}
	m.mu.Unlock()
	// The keys are derived outside mu: the users' pipes do not wait for them.
	out := make([]tunproto.RelayUser, 0, len(todo))
	for _, p := range todo {
		out = append(out, tunproto.RelayUser{Name: p.name, Key: tunproto.RelayAuthKey(p.key, id)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	m.cacheMu.Lock()
	if m.relayCache == nil {
		m.relayCache = map[string]relayCached{}
	}
	if old, ok := m.relayCache[id]; !ok || old.gen <= gen {
		m.relayCache[id] = relayCached{gen, out}
	}
	m.cacheMu.Unlock()
	return gen, out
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

	relay   *relay              // set on a relay's own pipe (the relay principal)
	relayed bool                // a user's device behind a relay: shared by its streams
	via     *relay              // relayed: the relay it came through first (counted there)
	cur     *relay              // relayed: the relay of its last stream, under m.mu
	streams map[net.Conn]*relay // relayed: the open streams and the relay each came through, under m.mu
	open    atomic.Int32        // relayed: how many streams are open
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
		if r := m.relays[key]; r != nil {
			s.relay = r
			r.sessions[s] = struct{}{}
			return s
		}
		return nil
	}
	if u.cfg.Routes == config.RoutesRelay {
		return nil // relay-only: never on a direct pipe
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
func (s *Session) Owner() bool { return s == nil || (s.u == nil && s.relay == nil) }

// Relay is the relay's name when the session is a relay's own pipe, else "".
func (s *Session) Relay() string {
	if s == nil || s.relay == nil {
		return ""
	}
	return s.relay.cfg.Name
}

// relayedMay reports whether user cu may still use the relays relayed session s came
// through (a user who became direct-only, or lost one of those relays, may not).
func relayedMay(cu config.User, s *Session) bool {
	for _, r := range []*relay{s.via, s.cur} {
		if r != nil && !cu.MayUseRelay(r.cfg.ID) {
			return false
		}
	}
	return cu.Routes != config.RoutesDirect
}

// relayedUserLocked is user name when the relay of via may carry them with the key
// keyID names, else nil. Caller holds m.mu.
func (m *Manager) relayedUserLocked(via *Session, name, keyID string) *user {
	if m.relays[via.relay.cfg.Key] != via.relay {
		return nil // the relay was removed
	}
	u := m.byName[name]
	if u == nil || !u.cfg.MayUseRelay(via.relay.cfg.ID) {
		return nil
	}
	if keyID == "" || keyID != tunproto.KeyID(tunproto.RelayAuthKey(u.cfg.Key, via.relay.cfg.ID)) {
		return nil // no key named, a key of no relay of this user, or a reset one
	}
	return u
}

// RelayedKey is what the inner layer of a stream the relay of via carries for user
// name is checked with: the user's own key (which no relay holds) and the relay's id.
// ok is false whenever Relayed would refuse the user.
func (m *Manager) RelayedKey(via *Session, name, keyID string) (key, relayID string, ok bool) {
	if m == nil || via == nil || via.relay == nil {
		return "", "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.relayedUserLocked(via, name, keyID)
	if u == nil {
		return "", "", false
	}
	return u.cfg.Key, via.relay.cfg.ID, true
}

// Relayed returns the session of user name's device behind the relay whose pipe is
// via: one session per device (the id the app gave, else its address by /24 or /64),
// shared by all its streams, through any relay, and released a while after its last
// stream ended. It is nil when via is no relay pipe, no user has that name, or the
// user may not use relays, or when keyID does not name the user's current key
// (tunproto.KeyID; every relay sends it, so "" is refused too).
func (m *Manager) Relayed(via *Session, name, device, src, keyID string) *Session {
	if m == nil || via == nil || via.relay == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.relayedUserLocked(via, name, keyID)
	if u == nil {
		return nil
	}
	// What the relay says of the app is checked: an address, or nothing.
	ip := src
	if h, _, err := net.SplitHostPort(src); err == nil {
		ip = h
	}
	if a, err := netip.ParseAddr(ip); err != nil || a.Zone() != "" {
		ip = ""
	} else {
		ip = a.Unmap().String()
	}
	dev, named := "", false
	if id, err := hex.DecodeString(device); err == nil && len(id) == tunproto.DeviceIDLen {
		dev, named = "id:"+hex.EncodeToString(id), true
	} else if ip != "" {
		dev = deviceOf(ip)
	} else {
		dev = "relay:" + via.relay.cfg.Name // an app the relay could not place: one device per relay
	}
	if s := u.relayed[dev]; s != nil {
		now := time.Now()
		if !s.inUse(now.Add(-activeWindow).UnixNano()) {
			// The device went quiet (its pings end at the relay) and stopped counting:
			// it has to win a device slot again, as on a new pipe.
			s.admitted.Store(false)
		}
		s.active.Store(now.UnixNano()) // not released before its stream is tracked
		s.cur = via.relay
		return s
	}
	// A relay names devices at will: a new one is refused once the user, or the relay,
	// has as many as any real use needs.
	if len(u.relayed) >= maxRelayedDevices(u.cfg.MaxDevices) || via.relay.relayed >= MaxRelayedPerRelay {
		slog.Debug("a relay named too many devices", "relay", via.relay.cfg.Name, "user", u.cfg.Name)
		return nil
	}
	s := &Session{m: m, u: u, name: u.cfg.Name, usage: u.usage, ip: ip, device: dev, named: named,
		relayed: true, via: via.relay, cur: via.relay, streams: map[net.Conn]*relay{}}
	s.active.Store(time.Now().UnixNano())
	u.sessions[s] = struct{}{}
	u.relayed[dev] = s
	via.relay.relayed++
	u.usage.Seen.Store(time.Now().Unix())
	m.dirty = true
	return s
}

// Track registers one stream of a relayed session: the returned conn counts the
// user's traffic, and done must be called when the stream ends. Closing the session
// (the user removed or out) closes its streams, never the relay's pipe. ok is false
// when the session was dropped since Relayed returned it (the user removed, or no
// longer allowed on relays): the stream must not be served.
func (s *Session) Track(c net.Conn) (conn net.Conn, done func(), ok bool) {
	return s.TrackVia(c, nil)
}

// TrackVia is Track for a stream that came through the relay whose pipe is via (nil:
// the relay of the session's last stream). The stream is closed when its user may no
// longer use that relay, also when the device's other streams use relays still allowed.
func (s *Session) TrackVia(c net.Conn, via *Session) (conn net.Conn, done func(), ok bool) {
	if s == nil || !s.relayed {
		return s.Conn(c), func() {}, true
	}
	s.m.mu.Lock()
	if s.m.byName[s.name] != s.u || s.u.relayed[s.device] != s {
		s.m.mu.Unlock()
		return nil, func() {}, false
	}
	r := s.cur
	if via != nil && via.relay != nil {
		r = via.relay
	}
	if r != nil && !s.u.cfg.MayUseRelay(r.cfg.ID) {
		s.m.mu.Unlock()
		return nil, func() {}, false
	}
	s.streams[c] = r
	s.open.Add(1)
	s.m.mu.Unlock()
	s.active.Store(time.Now().UnixNano())
	var once sync.Once
	return s.Conn(c), func() {
		once.Do(func() {
			s.m.mu.Lock()
			delete(s.streams, c)
			s.open.Add(-1)
			s.m.mu.Unlock()
			s.active.Store(time.Now().UnixNano())
		})
	}, true
}

// inUse reports whether the session counts as a device in use: it received something
// since cutoff, or (behind a relay) has a stream open.
func (s *Session) inUse(cutoff int64) bool {
	return s.active.Load() >= cutoff || s.open.Load() > 0
}

// forgetLocked takes a relayed session out of its user's book.
func (m *Manager) forgetLocked(s *Session) {
	if !s.relayed {
		return
	}
	delete(s.u.sessions, s)
	if s.u.relayed[s.device] == s {
		delete(s.u.relayed, s.device)
		if s.via != nil {
			s.via.relayed--
		}
	}
}

// MaxRelayedPerRelay bounds the device sessions one relay may hold open on the foreign.
var MaxRelayedPerRelay = 4096

// maxRelayedDevices bounds one user's device sessions behind relays: twice the device
// limit, and never fewer than 16 (devices that went quiet still hold one for a while).
func maxRelayedDevices(maxDevices int) int {
	return max(2*maxDevices, 16)
}

// User is the session's user name ("" for the owner).
func (s *Session) User() string {
	if s == nil {
		return ""
	}
	return s.name
}

// Close unregisters the session (the pipe is gone).
func (s *Session) Close() {
	if s == nil || s.m == nil {
		return
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	switch {
	case s.relay != nil:
		delete(s.relay.sessions, s)
	case s.relayed:
		s.m.forgetLocked(s)
	case s.u != nil:
		delete(s.u.sessions, s)
	}
}

func (s *Session) closeSession() {
	if s.relayed {
		// Shared by the device's streams: close those open now; the session stays
		// for the next ones, which hear why they are refused.
		s.m.mu.Lock()
		open := make([]net.Conn, 0, len(s.streams))
		for c := range s.streams {
			open = append(open, c)
		}
		s.m.mu.Unlock()
		for _, c := range open {
			c.Close()
		}
		return
	}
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
// It stops counting at the user's limit, and a user's sessions are bounded (pipes, and
// maxRelayedDevices behind relays).
func (m *Manager) otherDevicesLocked(s *Session) int {
	cutoff := time.Now().Add(-activeWindow).UnixNano()
	limit := s.u.cfg.MaxDevices
	devs := make(map[string]bool, limit)
	for o := range s.u.sessions {
		if o.device != s.device && !devs[o.device] && o.admitted.Load() && o.inUse(cutoff) {
			devs[o.device] = true
			if limit > 0 && len(devs) >= limit {
				break
			}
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
	idle := now.Add(-2 * activeWindow).UnixNano()
	for _, u := range m.users {
		for _, s := range u.relayed {
			if !s.inUse(idle) { // a device behind a relay that left
				m.forgetLocked(s)
			}
		}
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
			if s.admitted.Load() && s.inUse(cutoff) { // a refused device is not online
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
	if s.Owner() {
		// The owner learns the routes too (direct and every relay), so the owner's app
		// knows relays exist and makes a user of its own for them: relays never get the
		// owner key.
		if s == nil || s.m == nil {
			return Account{Owner: true, State: OK}
		}
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return Account{Owner: true, State: OK, Routes: RoutesFor(config.User{}, s.m.direct.Load(), s.m.relayList)}
	}
	if s.u == nil { // a relay's own pipe
		return Account{State: OK}
	}
	st := s.check(false)
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	c := s.u.cfg
	routes := RoutesFor(c, s.m.direct.Load(), s.m.relayList)
	if s.relayed {
		// Through a relay: the user's relays, never the direct route (it comes from the
		// token). The answer travels inside the inner layer, so the relay that carries
		// it neither reads it nor can forge it, and the app learns its relays from it.
		routes = slices.DeleteFunc(routes, func(r pairing.Route) bool { return r.Kind != pairing.RouteRelay })
	}
	return Account{User: c.Name, State: st, Used: s.usage.Up.Load() + s.usage.Down.Load(),
		QuotaBytes: c.QuotaBytes, Expires: c.Expires, MaxDevices: c.MaxDevices, Routes: routes}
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
