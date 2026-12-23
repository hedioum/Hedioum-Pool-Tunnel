// Package relay is the data plane of a relay box (role "relay", v0.14): it ends the
// apps' pipes, authenticated with the users' own keys, and carries each of their
// streams byte for byte to the user's foreign over the relay's own pool, behind a
// tunproto.StreamAs header that names the user and the device.
//
// The relay never parses an app's target, never resolves a name and never dials
// the internet: a name an app asks for reaches the foreign untouched, so a censor's
// resolver near the relay neither learns it nor answers it with a block page.
package relay

import (
	"bytes"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// DefaultMaxUserStreams is how many streams one user may have open through the
// relay at once, over all their pipes and devices.
const DefaultMaxUserStreams = 512

// maxStreamsPerPipe caps concurrent streams on one app pipe, as a foreign does.
const maxStreamsPerPipe = 2048

// streamHeaderTimeout bounds reading a new stream's type byte (and a device id).
const streamHeaderTimeout = 30 * time.Second

// OpenFunc opens a stream on an upstream's pool: on its UDP sub-pool when udp is
// set, counted under the user's name for fairness.
type OpenFunc func(udp bool, user string) (net.Conn, error)

// Upstream is one foreign the relay carries streams to.
type Upstream struct {
	Name string
	open OpenFunc
	// cachePath keeps the last user list on disk ("" = memory only).
	cachePath string
	// onUsers is told how many users have a pipe open now (it sizes the UDP pool).
	onUsers func(int)

	mu       sync.Mutex
	users    userList
	gen      int64
	lastSync time.Time
	syncErr  string
	poke     chan struct{}
	// loginPoke asks for a sync on behalf of a login (WaitKeys); loginBegan is when the
	// last such sync began.
	loginPoke  chan struct{}
	loginBegan time.Time
	// The last sync attempt: when it began, and (once it ended, well or not) when the one
	// that ended last began; synced is closed and replaced at each end (WaitKeys).
	syncBegan, doneBegan time.Time
	synced               chan struct{}

	bytesUp, bytesDown atomic.Uint64
	streams            atomic.Int64
}

// Relay holds the upstreams, the keys that open the relay, and the apps' pipes.
type Relay struct {
	seed string // the relay's own key; it opens no upstream
	// MaxUserStreams caps the open streams of one user (0 = DefaultMaxUserStreams).
	MaxUserStreams int

	timing syncTiming

	mu        sync.Mutex
	ups       []*Upstream
	index     map[string]principal // key -> whose
	keys      atomic.Pointer[[]string]
	pipes     map[string]map[*appPipe]struct{} // key -> its open pipes
	userOpen  map[string]int                   // upstream\x00user -> open streams
	lastNotes map[*Upstream]int                // users online last told to onUsers
}

// principal is the user a key belongs to.
type principal struct {
	up   *Upstream
	user string
}

// New returns a relay whose own key is seed.
func New(seed string) *Relay {
	r := &Relay{seed: seed, index: map[string]principal{}, pipes: map[string]map[*appPipe]struct{}{},
		userOpen: map[string]int{}, lastNotes: map[*Upstream]int{}, timing: defaultSyncTiming}
	r.rebuildLocked()
	return r
}

// AddUpstream registers a foreign. open opens streams on its pool; cachePath keeps
// its user list across restarts ("" = none); onUsers, if set, is told the number of
// users online whenever it changes. The cached list is loaded at once, so apps get
// in before the first sync.
func (r *Relay) AddUpstream(name string, open OpenFunc, cachePath string, onUsers func(int)) *Upstream {
	u := &Upstream{Name: name, open: open, cachePath: cachePath, onUsers: onUsers, users: userList{}, poke: make(chan struct{}, 1), loginPoke: make(chan struct{}, 1), synced: make(chan struct{})}
	if cachePath != "" {
		gen, list, err := loadCache(cachePath)
		switch {
		case err != nil:
			slog.Warn("relay: the cached user list cannot be read; waiting for the foreign", "upstream", name, "err", err)
		case list != nil:
			u.users, u.gen = list, gen
			slog.Info("relay: users from the cache", "upstream", name, "users", len(list), "gen", gen)
		}
	}
	r.mu.Lock()
	r.ups = append(r.ups, u)
	r.rebuildLocked()
	r.mu.Unlock()
	return u
}

// Upstreams lists the registered foreigns.
func (r *Relay) Upstreams() []*Upstream {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*Upstream(nil), r.ups...)
}

// Keys lists every key that opens the relay, its own first (the mimics' Keys).
func (r *Relay) Keys() []string { return *r.keys.Load() }

// lookup returns whose key this is.
func (r *Relay) lookup(key string) (principal, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.index[key]
	return p, ok
}

// rebuildLocked recomputes the key index from the upstreams' lists and closes the
// pipes of every key that is gone or now names another user. A key two upstreams
// share goes to the first one. Caller holds r.mu.
func (r *Relay) rebuildLocked() {
	next := map[string]principal{}
	for _, u := range r.ups {
		u.mu.Lock()
		for k, name := range u.users {
			if k == r.seed {
				continue
			}
			if other, dup := next[k]; dup {
				slog.Warn("relay: two foreigns list the same key; the first keeps it", "kept", other.up.Name, "user", other.user, "ignored", u.Name)
				continue
			}
			next[k] = principal{up: u, user: name}
		}
		u.mu.Unlock()
	}
	for k, pipes := range r.pipes {
		if p, ok := next[k]; ok && p == r.index[k] {
			continue
		}
		for ap := range pipes {
			ap.sess.Close()
		}
	}
	r.index = next
	keys := make([]string, 0, len(next)+1)
	keys = append(keys, r.seed)
	for k := range next {
		keys = append(keys, k)
	}
	sort.Strings(keys[1:])
	r.keys.Store(&keys)
}

// setUsers replaces an upstream's list (a sync) and applies it.
func (r *Relay) setUsers(u *Upstream, gen int64, list userList) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u.mu.Lock()
	u.users, u.gen, u.lastSync, u.syncErr = list, gen, time.Now(), ""
	u.mu.Unlock()
	r.rebuildLocked()
}

// appPipe is one app connection to the relay.
type appPipe struct {
	sess   *yamux.Session
	key    string
	who    principal
	src    string
	device atomic.Value // string: hex of the StreamDevice id
}

func (p *appPipe) deviceHex() string {
	s, _ := p.device.Load().(string)
	return s
}

// ServePipe serves an app pipe that authenticated with key, from src (the app's
// address, PROXY protocol included), until it closes. A key the relay does not
// list (its own included) closes the pipe at once.
func (r *Relay) ServePipe(sess *yamux.Session, key, src string) {
	defer sess.Close()
	who, ok := r.lookup(key)
	if !ok {
		return
	}
	ap := &appPipe{sess: sess, key: key, who: who, src: src}
	if !r.addPipe(ap) {
		return
	}
	defer r.removePipe(ap)
	slog.Debug("relay: app pipe", "upstream", who.up.Name, "user", who.user, "src", src)

	slots := make(chan struct{}, maxStreamsPerPipe)
	for first := true; ; first = false {
		st, err := sess.AcceptStream()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			st.Close()
			continue
		}
		_ = st.SetReadDeadline(time.Now().Add(streamHeaderTimeout))
		if first {
			// Apps of v0.13+ name their device on the first stream. It is read here,
			// before any other stream is served, so every header names it.
			t, err := tunproto.ReadStreamType(st)
			if err != nil {
				st.Close()
				<-slots
				continue
			}
			if t == tunproto.StreamDevice {
				id := make([]byte, tunproto.DeviceIDLen)
				if _, err := io.ReadFull(st, id); err == nil {
					ap.device.Store(hex.EncodeToString(id))
				}
				st.Close()
				<-slots
				continue
			}
			go func() {
				defer func() { <-slots }()
				r.serveStream(ap, st, t)
			}()
			continue
		}
		go func() {
			defer func() { <-slots }()
			t, err := tunproto.ReadStreamType(st)
			if err != nil {
				st.Close()
				return
			}
			r.serveStream(ap, st, t)
		}()
	}
}

// addPipe records an app pipe, unless its key went away meanwhile.
func (r *Relay) addPipe(ap *appPipe) bool {
	r.mu.Lock()
	if p, ok := r.index[ap.key]; !ok || p != ap.who {
		r.mu.Unlock()
		return false
	}
	set := r.pipes[ap.key]
	if set == nil {
		set = map[*appPipe]struct{}{}
		r.pipes[ap.key] = set
	}
	set[ap] = struct{}{}
	n, notify := r.onlineLocked(ap.who.up)
	r.mu.Unlock()
	notify(n)
	return true
}

func (r *Relay) removePipe(ap *appPipe) {
	r.mu.Lock()
	if set := r.pipes[ap.key]; set != nil {
		delete(set, ap)
		if len(set) == 0 {
			delete(r.pipes, ap.key)
		}
	}
	n, notify := r.onlineLocked(ap.who.up)
	r.mu.Unlock()
	notify(n)
}

// onlineLocked counts the users of u with a pipe open and returns the call that
// tells u's onUsers, when the number changed (a no-op otherwise). Caller holds r.mu.
func (r *Relay) onlineLocked(u *Upstream) (int, func(int)) {
	n := len(r.onlineUsersLocked(u))
	if u.onUsers == nil || r.lastNotes[u] == n {
		return n, func(int) {}
	}
	r.lastNotes[u] = n
	return n, u.onUsers
}

// onlineUsersLocked maps each user of u with a pipe open to their pipe count.
func (r *Relay) onlineUsersLocked(u *Upstream) map[string]int {
	out := map[string]int{}
	for _, set := range r.pipes {
		for ap := range set {
			if ap.who.up == u {
				out[ap.who.user]++
			}
		}
	}
	return out
}

// streamTypes are the app streams the relay carries to the foreign.
var streamTypes = map[byte]bool{
	tunproto.StreamTCP:       true,
	tunproto.StreamUDP:       true,
	tunproto.StreamSpeedtest: true,
	tunproto.StreamVersion:   true,
	tunproto.StreamAccount:   true,
}

// serveStream carries one app stream whose type byte has been read; the header
// deadline is still set. The owner's admin stream, a device id after the first
// stream and unknown types are closed: the owner manages users over the direct
// route, and a relay key can never be made to act as the owner.
func (r *Relay) serveStream(ap *appPipe, st net.Conn, t byte) {
	defer st.Close()
	if !streamTypes[t] {
		return
	}
	user := ap.who.user
	up := ap.who.up
	if !r.takeSlot(up, user) {
		slog.Debug("relay: stream cap of a user reached; refusing a stream", "user", user, "cap", r.maxUserStreams())
		return
	}
	defer r.freeSlot(up, user)

	out, err := up.open(t == tunproto.StreamUDP, user)
	if err != nil {
		slog.Debug("relay: no pipe to the foreign", "upstream", up.Name, "err", err)
		return
	}
	defer out.Close()
	// The header and the app's type byte in one write: one record, not three.
	var hdr bytes.Buffer
	if err := tunproto.WriteAsHeader(&hdr, tunproto.AsHeader{User: user, Device: ap.deviceHex(), Src: ap.src, KeyID: tunproto.KeyID(ap.key)}); err != nil {
		return
	}
	hdr.WriteByte(t)
	if _, err := out.Write(hdr.Bytes()); err != nil {
		return
	}
	_ = st.SetReadDeadline(time.Time{})
	up.streams.Add(1)
	defer up.streams.Add(-1)
	// The rest of the stream, the TCP target included, is the app's and the
	// foreign's business: copied as it is, both ways, half-close carried.
	netx.Relay(st, &countedConn{Conn: out, up: &up.bytesUp, down: &up.bytesDown})
}

func (r *Relay) maxUserStreams() int {
	if r.MaxUserStreams > 0 {
		return r.MaxUserStreams
	}
	return DefaultMaxUserStreams
}

func (r *Relay) takeSlot(up *Upstream, user string) bool {
	k := up.Name + "\x00" + user
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.userOpen[k] >= r.maxUserStreams() {
		return false
	}
	r.userOpen[k]++
	return true
}

func (r *Relay) freeSlot(up *Upstream, user string) {
	k := up.Name + "\x00" + user
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.userOpen[k]--; r.userOpen[k] <= 0 {
		delete(r.userOpen, k)
	}
}

// countedConn counts the bytes towards the foreign (up) and back (down).
type countedConn struct {
	net.Conn
	up, down *atomic.Uint64
}

func (c *countedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.down.Add(uint64(n))
	return n, err
}

func (c *countedConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.up.Add(uint64(n))
	return n, err
}
