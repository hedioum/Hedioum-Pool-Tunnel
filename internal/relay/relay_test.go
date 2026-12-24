package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

const (
	aliceKey = "0123456789abcdef0123456789abcdef"
	bobKey   = "fedcba9876543210fedcba9876543210"
	seedKey  = "00000000000000000000000000000001"
)

// seen is one stream as the fake foreign received it.
type seen struct {
	hdr    tunproto.AsHeader
	inner  byte
	target string // TCP only
}

// fakeForeign serves StreamRelaySync and StreamAs on yamux sessions, as part A's
// foreign does: a TCP stream answers "ok <target>\n" and then echoes; other inner
// types echo.
type fakeForeign struct {
	t     *testing.T
	mu    sync.Mutex
	users []tunproto.RelayUser
	gen   int64
	got   chan seen
	other chan byte // stream types other than StreamAs/StreamRelaySync
	syncs int
	down  bool          // refuse syncs (the foreign is unreachable)
	moved chan struct{} // closed and replaced by setUsers (long polls wait on it)
}

func (f *fakeForeign) syncs1() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.syncs
}

func newFakeForeign(t *testing.T, users ...tunproto.RelayUser) *fakeForeign {
	return &fakeForeign{t: t, users: users, gen: 1, got: make(chan seen, 64), other: make(chan byte, 64), moved: make(chan struct{})}
}

func (f *fakeForeign) setUsers(users ...tunproto.RelayUser) {
	f.mu.Lock()
	f.users, f.gen = users, f.gen+1
	close(f.moved)
	f.moved = make(chan struct{})
	f.mu.Unlock()
}

func (f *fakeForeign) serve(sess *yamux.Session) {
	for {
		st, err := sess.AcceptStream()
		if err != nil {
			return
		}
		go f.stream(st)
	}
}

func (f *fakeForeign) stream(st net.Conn) {
	defer st.Close()
	t, err := tunproto.ReadStreamType(st)
	if err != nil {
		return
	}
	switch t {
	case tunproto.StreamRelaySync:
		var q tunproto.SyncRequest
		if tunproto.ReadJSON(st, &q) != nil {
			return
		}
		f.mu.Lock()
		f.syncs++
		if q.Wait > 0 && q.Since == f.gen && !f.down {
			// A long poll, as the foreign holds it: until the users change.
			moved := f.moved
			f.mu.Unlock()
			select {
			case <-moved:
			case <-time.After(time.Duration(q.Wait) * time.Second):
				_ = tunproto.WriteSyncReply(st, tunproto.SyncReply{Gen: q.Since, Users: []tunproto.RelayUser{}})
				return
			}
			f.mu.Lock()
		}
		rep := tunproto.SyncReply{Gen: f.gen, Full: true, Users: append([]tunproto.RelayUser{}, f.users...)}
		down := f.down
		f.mu.Unlock()
		if !down {
			_ = tunproto.WriteSyncReply(st, rep)
		}
	case tunproto.StreamAs:
		h, err := tunproto.ReadAsHeader(st)
		if err != nil {
			return
		}
		inner, err := tunproto.ReadStreamType(st)
		if err != nil {
			return
		}
		s := seen{hdr: h, inner: inner}
		if inner == tunproto.StreamTCP {
			if s.target, err = tunproto.ReadTCPTarget(st); err != nil {
				return
			}
			f.got <- s
			_, _ = io.WriteString(st, "ok "+s.target+"\n")
		} else {
			f.got <- s
		}
		_, _ = io.Copy(st, st)
	default:
		f.other <- t
	}
}

// link connects a fresh yamux client (returned) to a server served by serve.
func link(t *testing.T, serve func(*yamux.Session)) *yamux.Session {
	t.Helper()
	a, b := net.Pipe()
	srv, err := yamux.Server(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := yamux.Client(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	go serve(srv)
	t.Cleanup(func() { cli.Close(); srv.Close() })
	return cli
}

// opener is an upstream's pool: one yamux session to a fake foreign. It records
// what each stream was opened for.
type opener struct {
	sess  *yamux.Session
	mu    sync.Mutex
	udp   []bool
	users []string
}

func (o *opener) open(udp bool, user string) (net.Conn, error) {
	o.mu.Lock()
	o.udp, o.users = append(o.udp, udp), append(o.users, user)
	o.mu.Unlock()
	return o.sess.OpenStream()
}

// rig is a relay with one or more fake foreigns.
type rig struct {
	r   *Relay
	ups map[string]*Upstream
	ff  map[string]*fakeForeign
	op  map[string]*opener
}

func newRig(t *testing.T, foreigns map[string]*fakeForeign) *rig {
	t.Helper()
	g := &rig{r: New(seedKey), ups: map[string]*Upstream{}, ff: foreigns, op: map[string]*opener{}}
	for name, f := range foreigns {
		o := &opener{sess: link(t, f.serve)}
		g.op[name] = o
		g.ups[name] = g.r.AddUpstream(name, o.open, "", nil)
		if err := g.r.SyncOnce(g.ups[name]); err != nil {
			t.Fatalf("sync %s: %v", name, err)
		}
	}
	return g
}

// app opens an app pipe with key and returns the app's end.
func (g *rig) app(t *testing.T, key string) (*yamux.Session, chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	cli := link(t, func(s *yamux.Session) { g.r.ServePipe(s, key, "198.51.100.7"); close(done) })
	return cli, done
}

func tcpStream(t *testing.T, app *yamux.Session, target string) (net.Conn, string) {
	t.Helper()
	st, err := app.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	if err := tunproto.WriteTCPHeader(st, target); err != nil {
		t.Fatal(err)
	}
	_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
	line := make([]byte, 0, 64)
	b := make([]byte, 1)
	for {
		if _, err := st.Read(b); err != nil {
			return st, string(line)
		}
		if b[0] == '\n' {
			return st, string(line)
		}
		line = append(line, b[0])
	}
}

func recv(t *testing.T, ch chan seen) seen {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("the foreign received no stream")
	}
	return seen{}
}

// resolved counts the name lookups of this process. No test here resolves a name:
// the package's own lookups are the relay's. The resolver is set once, before any
// test, as pools of earlier tests may still be dialing.
var resolved atomic.Int64

func TestMain(m *testing.M) {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
		resolved.Add(1)
		return nil, errors.New("no resolving on a relay")
	}}
	os.Exit(m.Run())
}

// failResolver fails the test if anything resolved a name while it ran.
func failResolver(t *testing.T) {
	t.Helper()
	before := resolved.Load()
	t.Cleanup(func() {
		if n := resolved.Load() - before; n > 0 {
			t.Errorf("the relay tried to resolve a name (%d lookups)", n)
		}
	})
}

func TestRelayCarriesNamesUnresolved(t *testing.T) {
	failResolver(t)
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	g := newRig(t, map[string]*fakeForeign{"nl": ff})
	app, _ := g.app(t, aliceKey)
	// A blocked name the censor's resolver would answer with 10.10.34.36.
	st, line := tcpStream(t, app, "blocked.example.test:443")
	defer st.Close()
	if line != "ok blocked.example.test:443" {
		t.Fatalf("the app got %q", line)
	}
	s := recv(t, ff.got)
	if s.inner != tunproto.StreamTCP || s.target != "blocked.example.test:443" {
		t.Fatalf("the foreign got type %#x target %q, want the name untouched", s.inner, s.target)
	}
	if s.hdr.User != "alice" || s.hdr.Src != "198.51.100.7" || s.hdr.KeyID != tunproto.KeyID(aliceKey) {
		t.Fatalf("header %+v", s.hdr)
	}
	// The payload goes through byte for byte, both ways.
	payload := bytes.Repeat([]byte("hedioum\x00\xff"), 5000)
	go func() { _, _ = st.Write(payload) }()
	back := make([]byte, len(payload))
	if _, err := io.ReadFull(st, back); err != nil || !bytes.Equal(back, payload) {
		t.Fatalf("echo through the relay: %v", err)
	}
	if o := g.op["nl"]; len(o.users) < 2 || o.users[len(o.users)-1] != "alice" || o.udp[len(o.udp)-1] {
		t.Fatalf("the stream was opened for %v udp %v, want alice on the TCP pool", o.users, o.udp)
	}
}

func TestRelayCarriesEveryAppType(t *testing.T) {
	failResolver(t)
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	g := newRig(t, map[string]*fakeForeign{"nl": ff})
	app, _ := g.app(t, aliceKey)
	for _, ty := range []byte{tunproto.StreamUDP, tunproto.StreamSpeedtest, tunproto.StreamVersion, tunproto.StreamAccount} {
		st, err := app.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Write([]byte{ty, 1, 2, 3}); err != nil {
			t.Fatal(err)
		}
		s := recv(t, ff.got)
		if s.inner != ty {
			t.Fatalf("sent %#x, the foreign got %#x", ty, s.inner)
		}
		// The foreign refuses a header without the key id: every type carries it.
		if s.hdr.KeyID != tunproto.KeyID(aliceKey) {
			t.Fatalf("type %#x: key id %q", ty, s.hdr.KeyID)
		}
		b := make([]byte, 3)
		_ = st.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(st, b); err != nil || !bytes.Equal(b, []byte{1, 2, 3}) {
			t.Fatalf("type %#x: the rest of the stream did not go through untouched: %v %v", ty, b, err)
		}
		st.Close()
	}
	o := g.op["nl"]
	udp := 0
	for _, u := range o.udp {
		if u {
			udp++
		}
	}
	if udp != 1 {
		t.Fatalf("%d streams went to the UDP pool, want exactly the UDP one", udp)
	}
}

// closedByRelay reports whether the relay closed st without the foreign seeing it.
func closedByRelay(t *testing.T, st net.Conn) bool {
	t.Helper()
	_ = st.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, err := st.Read(make([]byte, 1))
	return err == io.EOF
}

func TestRelayDropsAdminAndUnknownTypes(t *testing.T) {
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	g := newRig(t, map[string]*fakeForeign{"nl": ff})
	app, _ := g.app(t, aliceKey)
	// Admin (the owner's), the relay's own frames (an app must never pose as the
	// relay) and an unknown type.
	for _, ty := range []byte{tunproto.StreamAdmin, tunproto.StreamAs, tunproto.StreamRelaySync, 0x7f} {
		st, err := app.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		payload := []byte{ty}
		if ty == tunproto.StreamAdmin {
			payload = append(payload, 0, 2, '{', '}')
		}
		if _, err := st.Write(payload); err != nil {
			t.Fatal(err)
		}
		if !closedByRelay(t, st) {
			t.Fatalf("type %#x was not closed", ty)
		}
	}
	select {
	case s := <-ff.got:
		t.Fatalf("the foreign got a stream %+v", s)
	case ty := <-ff.other:
		t.Fatalf("the foreign got a stream of type %#x", ty)
	case <-time.After(300 * time.Millisecond):
	}
}

// The device id is the foreign's business (it rides inside the app's inner layer): a
// device stream is closed, and the relay names no device of its own.
func TestRelaySendsNoDeviceID(t *testing.T) {
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	g := newRig(t, map[string]*fakeForeign{"nl": ff})
	app, _ := g.app(t, aliceKey)
	id := bytes.Repeat([]byte{0xab, 0x01}, tunproto.DeviceIDLen/2)
	dev, err := app.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = dev.Write(append([]byte{tunproto.StreamDevice}, id...))
	if !closedByRelay(t, dev) {
		t.Fatal("the device stream was answered")
	}
	st, line := tcpStream(t, app, "example.com:80")
	defer st.Close()
	if line == "" {
		t.Fatal("no answer")
	}
	if s := recv(t, ff.got); s.hdr.Device != "" {
		t.Fatalf("the relay named device %q", s.hdr.Device)
	}
	select {
	case ty := <-ff.other:
		t.Fatalf("the device stream reached the foreign as %#x", ty)
	default:
	}
}

func TestRelayPicksTheUpstreamByKey(t *testing.T) {
	nl := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	de := newFakeForeign(t, tunproto.RelayUser{Name: "bob", Key: bobKey})
	g := newRig(t, map[string]*fakeForeign{"nl": nl, "de": de})
	app, _ := g.app(t, bobKey)
	st, _ := tcpStream(t, app, "example.com:443")
	defer st.Close()
	if s := recv(t, de.got); s.hdr.User != "bob" {
		t.Fatalf("de got user %q", s.hdr.User)
	}
	select {
	case s := <-nl.got:
		t.Fatalf("bob's stream reached the other foreign: %+v", s)
	default:
	}
	if keys := g.r.Keys(); len(keys) != 3 || keys[0] != seedKey {
		t.Fatalf("keys %v: want the seed first, then both users", keys)
	}
}

func TestRelayClosesUnknownKeys(t *testing.T) {
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	g := newRig(t, map[string]*fakeForeign{"nl": ff})
	for _, key := range []string{bobKey, seedKey} {
		app, done := g.app(t, key)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("a pipe with key %s… stayed open", key[:4])
		}
		_ = app
	}
}

func TestRelayCapsAUsersStreams(t *testing.T) {
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	g := newRig(t, map[string]*fakeForeign{"nl": ff})
	g.r.MaxUserStreams = 2
	app, _ := g.app(t, aliceKey)
	a, la := tcpStream(t, app, "a.example:1")
	b, lb := tcpStream(t, app, "b.example:1")
	if la == "" || lb == "" {
		t.Fatal("the first two streams must pass")
	}
	c, lc := tcpStream(t, app, "c.example:1")
	if lc != "" {
		t.Fatalf("the third stream passed the cap: %q", lc)
	}
	c.Close()
	a.Close()
	b.Close()
	// Freed slots are reused.
	deadline := time.Now().Add(3 * time.Second)
	for {
		d, ld := tcpStream(t, app, "d.example:1")
		d.Close()
		if ld != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("closed streams did not free their slots")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSyncRemovalClosesPipesAndCacheSurvives(t *testing.T) {
	dir := t.TempDir()
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey}, tunproto.RelayUser{Name: "bob", Key: bobKey})
	r := New(seedKey)
	o := &opener{sess: link(t, ff.serve)}
	path := cachePath(dir, "nl/1")
	up := r.AddUpstream("nl/1", o.open, path, nil)
	if err := r.SyncOnce(up); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 || filepath.Dir(path) != dir || strings.Contains(filepath.Base(path), "/") {
		t.Fatalf("cache %s mode %v", path, fi.Mode().Perm())
	}

	g := &rig{r: r}
	alice, aliceDone := g.app(t, aliceKey)
	bob, bobDone := g.app(t, bobKey)
	// Wait until both pipes are registered.
	for range 100 {
		r.mu.Lock()
		n := len(r.pipes)
		r.mu.Unlock()
		if n == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ff.setUsers(tunproto.RelayUser{Name: "bob", Key: bobKey})
	if err := r.SyncOnce(up); err != nil {
		t.Fatal(err)
	}
	select {
	case <-aliceDone:
	case <-time.After(3 * time.Second):
		t.Fatal("alice was removed on the foreign, but her pipe stayed open")
	}
	select {
	case <-bobDone:
		t.Fatal("bob's pipe was closed too")
	case <-time.After(200 * time.Millisecond):
	}
	_, _ = alice, bob

	// A restart while the foreign is down: the cached list lets bob in.
	ff.mu.Lock()
	ff.down = true
	ff.mu.Unlock()
	r2 := New(seedKey)
	up2 := r2.AddUpstream("nl/1", o.open, path, nil)
	if err := r2.SyncOnce(up2); err == nil {
		t.Fatal("the sync should fail while the foreign is down")
	}
	keys := r2.Keys()
	if len(keys) != 2 || keys[1] != bobKey {
		t.Fatalf("keys after a restart from the cache: %v", keys)
	}
	if _, ok := r2.lookup(aliceKey); ok {
		t.Fatal("a removed key came back from the cache")
	}
}

func TestApplySync(t *testing.T) {
	cur := userList{aliceKey: "alice", bobKey: "bob"}
	full := applySync(cur, tunproto.SyncReply{Full: true, Users: []tunproto.RelayUser{
		{Name: "bob", Key: strings.ToUpper(bobKey)},
		{Name: "", Key: aliceKey}, {Name: "x", Key: "nothex"}, {Name: "gone", Key: seedKey, Off: true},
	}})
	if len(full) != 1 || full[bobKey] != "bob" {
		t.Fatalf("full list: %v", full)
	}
	diff := applySync(cur, tunproto.SyncReply{Users: []tunproto.RelayUser{
		{Name: "alice", Key: aliceKey, Off: true}, {Name: "carol", Key: seedKey},
	}})
	if len(diff) != 2 || diff[bobKey] != "bob" || diff[seedKey] != "carol" {
		t.Fatalf("change list: %v", diff)
	}
	if len(cur) != 2 {
		t.Fatal("applySync changed its input")
	}
}

// The relay holds a long poll on the foreign: a user added there is known on the
// relay within a moment, with no poll in between and nothing asked of it by the apps.
func TestLongPollLearnsNewUsers(t *testing.T) {
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	r := New(seedKey)
	r.timing = syncTiming{wait: 30, every: time.Hour, retry: time.Hour}
	o := &opener{sess: link(t, ff.serve)}
	r.AddUpstream("nl", o.open, "", nil)
	stop := make(chan struct{})
	defer close(stop)
	r.Run(stop)
	has := func(k string) bool { return slices.Contains(r.Keys(), k) }
	for end := time.Now().Add(5 * time.Second); !has(aliceKey); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the first sync never came")
		}
	}
	// The long poll is open once the foreign got its second request.
	for end := time.Now().Add(5 * time.Second); ff.syncs1() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no long poll")
		}
	}
	before := ff.syncs1()
	began := time.Now()
	ff.setUsers(tunproto.RelayUser{Name: "alice", Key: aliceKey}, tunproto.RelayUser{Name: "bob", Key: bobKey})
	for !has(bobKey) {
		if time.Since(began) > time.Second {
			t.Fatal("a new user was not known within a second")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The poll that was open got the answer, and one new poll follows: no rush of syncs.
	time.Sleep(200 * time.Millisecond)
	if n := ff.syncs1() - before; n > 1 {
		t.Fatalf("%d syncs for one change", n)
	}
	// A removal comes the same way.
	ff.setUsers(tunproto.RelayUser{Name: "bob", Key: bobKey})
	for end := time.Now().Add(time.Second); has(aliceKey); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a removed user still opens the relay")
		}
	}
}

func TestUsersOnlineSizeTheUDPPool(t *testing.T) {
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey}, tunproto.RelayUser{Name: "bob", Key: bobKey})
	r := New(seedKey)
	o := &opener{sess: link(t, ff.serve)}
	told := make(chan int, 16)
	up := r.AddUpstream("nl", o.open, "", func(n int) { told <- n })
	if err := r.SyncOnce(up); err != nil {
		t.Fatal(err)
	}
	g := &rig{r: r}
	_, _ = g.app(t, aliceKey)
	_, _ = g.app(t, aliceKey) // a second pipe of the same user is no new user
	bob, bobDone := g.app(t, bobKey)
	want := []int{1, 2}
	for _, w := range want {
		select {
		case n := <-told:
			if n != w {
				t.Fatalf("told %d users online, want %d", n, w)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("not told")
		}
	}
	bob.Close()
	<-bobDone
	if n := <-told; n != 1 {
		t.Fatalf("after bob left: %d", n)
	}
	// alice's second pipe tells no new count: wait until it shows.
	var st Status
	for range 300 {
		st = r.Snapshot("v-test", nil)
		if len(st.Upstreams) == 1 && len(st.Upstreams[0].PerUser) > 0 && st.Upstreams[0].PerUser[0].Pipes == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(st.Upstreams) != 1 || st.Upstreams[0].Online != 1 || st.Upstreams[0].Users != 2 || st.Upstreams[0].PerUser[0].Pipes != 2 {
		t.Fatalf("snapshot %+v", st)
	}
}
