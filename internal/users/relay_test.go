package users

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

const (
	aliKey   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	onlyKey  = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	directK  = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	relayKey = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
	devA     = "0102030405060708090a0b0c0d0e0f10"
	devB     = "1112131415161718191a1b1c1d1e1f20"
)

var testRelay = config.Relay{Name: "tehran", Key: relayKey, ID: "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1", Host: "r.example.ir", IPs: []string{"203.0.113.5"},
	SNI: "r.example.ir", Eps: map[string]int{"tls": 443}}

func relayBook(t *testing.T) *Manager {
	t.Helper()
	m := New(master, []config.User{
		newUser("ali", aliKey),
		{Name: "only", Key: onlyKey, Routes: config.RoutesRelay},
		{Name: "home", Key: directK, Routes: config.RoutesDirect},
	}, "")
	m.SetRelays([]config.Relay{testRelay})
	return m
}

func hasKey(m *Manager, k string) bool {
	for _, x := range m.Keys() {
		if x == k {
			return true
		}
	}
	return false
}

// A relay's key opens a pipe of its own kind: no owner, no user. A relay-only user's
// key opens no direct pipe at all (not in the key set: the decoy answers it).
func TestRelayKeyAndRelayOnlyUser(t *testing.T) {
	m := relayBook(t)
	if k := m.Keys(); k[0] != master {
		t.Fatalf("the master is not first: %v", k)
	}
	if !hasKey(m, relayKey) || !hasKey(m, aliKey) || !hasKey(m, directK) {
		t.Fatalf("keys %v", m.Keys())
	}
	if hasKey(m, onlyKey) {
		t.Fatal("a relay-only user's key opens a direct pipe")
	}
	if s := m.Open(onlyKey, "198.51.100.1", nil); s != nil {
		t.Fatal("a relay-only user got a direct session")
	}
	r := m.Open(relayKey, "198.51.100.2", nil)
	if r == nil || r.Relay() != "tehran" || r.Owner() || r.User() != "" {
		t.Fatalf("relay session %+v", r)
	}
	if a := r.Account(); a.Owner {
		t.Fatal("a relay's pipe was told it is the owner")
	}
	if s := m.Open(aliKey, "198.51.100.3", nil); s.Relay() != "" {
		t.Fatal("a user's pipe counts as a relay")
	}

	// The relay removed: its pipes close and its key stops working.
	var closed atomic.Bool
	r2 := m.Open(relayKey, "198.51.100.2", func() { closed.Store(true) })
	m.SetRelays(nil)
	if !closed.Load() || hasKey(m, relayKey) {
		t.Fatal("a removed relay kept its pipe or key")
	}
	if m.Relayed(r2, "ali", devA, "", idOf(m, "ali")) != nil {
		t.Fatal("a removed relay still carries users")
	}
}

// A relay may not take the master's or a user's key.
func TestRelayKeyCollision(t *testing.T) {
	m := New(master, []config.User{newUser("ali", aliKey)}, "")
	m.SetRelays([]config.Relay{{Name: "x", Key: aliKey, ID: "e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2"}, {Name: "y", Key: master, ID: "e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3e3"}})
	if len(m.Relays()) != 0 {
		t.Fatal("a relay with a taken key was used")
	}
	if s := m.Open(aliKey, "a", nil); s == nil || s.User() != "ali" {
		t.Fatal("the user lost the key to a relay")
	}
}

type trackConn struct {
	fakeConn
	closed atomic.Int32
}

func (c *trackConn) Close() error { c.closed.Add(1); return nil }

// Streams through a relay are the user's device: one session per device, shared by
// its streams, counted, limited and closed like a direct pipe.
func TestRelayedSessions(t *testing.T) {
	m := relayBook(t)
	via := m.Open(relayKey, "198.51.100.2", nil)
	if m.Relayed(via, "nobody", devA, "", rid(aliKey)) != nil {
		t.Fatal("an unknown user was carried")
	}
	if m.Relayed(via, "home", devA, "", idOf(m, "home")) != nil {
		t.Fatal("a direct-only user was carried through a relay")
	}
	if m.Relayed(m.Open(aliKey, "x", nil), "ali", devA, "", rid(aliKey)) != nil {
		t.Fatal("a user's own pipe carried another stream as a relay")
	}
	a := m.Relayed(via, "ali", devA, "5.6.7.8:1000", idOf(m, "ali"))
	if a == nil || a.User() != "ali" || a.Owner() || a.Relay() != "" {
		t.Fatalf("relayed session %+v", a)
	}
	if again := m.Relayed(via, "ali", devA, "9.9.9.9:2", idOf(m, "ali")); again != a {
		t.Fatal("two streams of one device got two sessions")
	}
	if o := m.Relayed(via, "only", devA, "", idOf(m, "only")); o == nil || o == a {
		t.Fatal("a relay-only user was not carried, or shares another user's session")
	}
	// No device id: counted by the address the relay saw, by /24.
	n1 := m.Relayed(via, "ali", "", "5.6.7.8:1", idOf(m, "ali"))
	n2 := m.Relayed(via, "ali", "zz", "5.6.7.200:2", idOf(m, "ali"))
	if n1 == nil || n1 != n2 || n1 == a {
		t.Fatal("app without a device id: not counted by its address")
	}
	if a.Account().User != "ali" || a.Account().Owner {
		t.Fatal("account of a relayed session")
	}
}

func TestRelayedDeviceLimitAndOneDeviceAcrossRoutes(t *testing.T) {
	m := New(master, []config.User{{Name: "one", Key: aliKey, MaxDevices: 1}}, "")
	m.SetRelays([]config.Relay{testRelay})
	via := m.Open(relayKey, "198.51.100.2", nil)
	a := m.Relayed(via, "one", devA, "", idOf(m, "one"))
	if st := a.Allow(); st != OK {
		t.Fatalf("first device: %s", st)
	}
	_, done, _ := a.Track(&trackConn{})
	b := m.Relayed(via, "one", devB, "", idOf(m, "one"))
	if st := b.Allow(); st != Devices {
		t.Fatalf("a second device behind the relay: %s", st)
	}
	if b.Account().State != Devices {
		t.Fatal("the second device is not told why")
	}
	// The same app on a direct pipe is the same device (same id).
	d := m.Open(aliKey, "192.0.2.1", nil)
	id, _ := hex.DecodeString(devA)
	d.SetDevice(id)
	if st := d.Allow(); st != OK {
		t.Fatalf("the same device on a direct pipe: %s", st)
	}
	// A device with an open stream stays in use even when it read nothing for long.
	a.active.Store(time.Now().Add(-time.Hour).UnixNano())
	if st := b.Allow(); st != Devices {
		t.Fatalf("a long stream's device stopped counting: %s", st)
	}
	done()
	d.Close()
	a.active.Store(time.Now().Add(-time.Hour).UnixNano())
	if st := b.Allow(); st != OK {
		t.Fatalf("the first device left, the second still refused: %s", st)
	}
}

// Traffic through a relay counts on the user; out of quota closes the device's open
// streams (every time, not once) and the account says why.
func TestRelayedQuotaAndClose(t *testing.T) {
	m := New(master, []config.User{{Name: "small", Key: aliKey, QuotaBytes: 10}}, "")
	m.SetRelays([]config.Relay{testRelay})
	via := m.Open(relayKey, "198.51.100.2", nil)
	s := m.Relayed(via, "small", devA, "", idOf(m, "small"))
	c1 := &trackConn{}
	conn, done, _ := s.Track(c1)
	_, _ = conn.Write(make([]byte, 6))
	_, _ = conn.Read(make([]byte, 6))
	m.Enforce()
	if c1.closed.Load() != 1 {
		t.Fatal("out of quota: the open stream stayed")
	}
	done()
	if a := s.Account(); a.State != Quota || a.Used != 12 {
		t.Fatalf("account %+v", a)
	}
	if st := s.Allow(); st != Quota {
		t.Fatalf("allow: %s", st)
	}
	// More quota, then out again: the new stream is closed too.
	m.Update([]config.User{{Name: "small", Key: aliKey, QuotaBytes: 20}})
	c2 := &trackConn{}
	conn, done, _ = s.Track(c2)
	_, _ = conn.Write(make([]byte, 10))
	m.Enforce()
	if c2.closed.Load() != 1 {
		t.Fatal("the second time out of quota closed nothing")
	}
	done()
	// The relay's own pipe counts nothing.
	_, _ = via.Conn(&fakeConn{}).Write(make([]byte, 100))
	if u := m.UsageOf("small"); u.Up+u.Down != 22 {
		t.Fatalf("usage %+v", u)
	}
}

func TestRelayedRemovedUserAndRouteChange(t *testing.T) {
	m := relayBook(t)
	via := m.Open(relayKey, "198.51.100.2", nil)
	s := m.Relayed(via, "ali", devA, "", idOf(m, "ali"))
	c := &trackConn{}
	_, done, _ := s.Track(c)
	defer done()
	var directClosed atomic.Bool
	m.Open(aliKey, "192.0.2.1", func() { directClosed.Store(true) })

	// ali becomes relay-only: the direct pipe closes, the relayed stream stays.
	m.Update([]config.User{{Name: "ali", Key: aliKey, Routes: config.RoutesRelay}})
	if !directClosed.Load() || c.closed.Load() != 0 {
		t.Fatalf("to relay-only: direct closed %v, relayed closed %d", directClosed.Load(), c.closed.Load())
	}
	if hasKey(m, aliKey) {
		t.Fatal("relay-only user's key still opens direct pipes")
	}
	// ali becomes direct-only: the relayed stream closes, the next is refused.
	m.Update([]config.User{{Name: "ali", Key: aliKey, Routes: config.RoutesDirect}})
	if c.closed.Load() != 1 {
		t.Fatal("to direct-only: the relayed stream stayed")
	}
	if m.Relayed(via, "ali", devA, "", idOf(m, "ali")) != nil {
		t.Fatal("a direct-only user is still carried")
	}
	// ali removed: gone through the relay too.
	m.Update([]config.User{{Name: "ali", Key: aliKey}})
	s = m.Relayed(via, "ali", devA, "", idOf(m, "ali"))
	c3 := &trackConn{}
	_, done3, _ := s.Track(c3)
	defer done3()
	m.Update(nil)
	if c3.closed.Load() != 1 || m.Relayed(via, "ali", devA, "", idOf(m, "ali")) != nil {
		t.Fatal("a removed user's relayed stream stayed, or the user is still carried")
	}
}

// A device that left a relay is released; one with a stream open is not.
func TestRelayedSessionReleased(t *testing.T) {
	m := relayBook(t)
	via := m.Open(relayKey, "198.51.100.2", nil)
	idle := m.Relayed(via, "ali", devA, "", idOf(m, "ali"))
	busy := m.Relayed(via, "ali", devB, "", idOf(m, "ali"))
	_, done, _ := busy.Track(&trackConn{})
	defer done()
	old := time.Now().Add(-time.Hour).UnixNano()
	idle.active.Store(old)
	busy.active.Store(old)
	m.Enforce()
	if m.Relayed(via, "ali", devA, "", idOf(m, "ali")) == idle {
		t.Fatal("an idle device behind a relay was kept")
	}
	if m.Relayed(via, "ali", devB, "", idOf(m, "ali")) != busy {
		t.Fatal("a device with an open stream was released")
	}
}

func TestRelayUsersAndGeneration(t *testing.T) {
	m := relayBook(t)
	g0, list := m.RelayUsers("tehran")
	if len(list) != 2 || list[0].Name != "ali" || list[1].Name != "only" {
		t.Fatalf("relay users %+v", list)
	}
	for _, u := range list {
		if u.Key == master || u.Key == directK || u.Key == relayKey {
			t.Fatalf("sync carries a key it must not: %+v", u)
		}
	}
	// Asked again in the same generation: the list derived before, not derived again.
	if g, again := m.RelayUsers("tehran"); g != g0 || &again[0] != &list[0] {
		t.Fatal("the same generation derived the keys again")
	}
	m.Update([]config.User{newUser("ali", aliKey), {Name: "off", Key: onlyKey, Disabled: true}})
	g1, list := m.RelayUsers("tehran")
	if g1 == g0 || len(list) != 2 {
		t.Fatalf("after a users change: gen %d→%d, %+v", g0, g1, list)
	}
	m.SetRelays(nil)
	if g2 := m.SyncGen(); g2 == g1 {
		t.Fatal("a relays change kept the generation")
	}
	if n := New(master, nil, ""); n.SyncGen() == m.SyncGen() {
		t.Fatal("two boots share a generation")
	}
}

func TestRoutesAndTokens(t *testing.T) {
	direct := &pairing.Route{Kind: pairing.RouteDirect, Host: "198.51.100.9", SNI: "f.example.com", Endpoints: map[string]int{"ssh": 22, "tls": 443}}
	base := pairing.Token{ExitIP: "198.51.100.9", AuthKey: aliKey, Persona: "cpanel", SNI: "f.example.com", Endpoints: map[string]int{"ssh": 22, "tls": 443}}
	all, only, home := newUser("ali", aliKey), config.User{Name: "only", Key: onlyKey, Routes: config.RoutesRelay},
		config.User{Name: "home", Key: directK, Routes: config.RoutesDirect}

	// No relays: tokens as before.
	if r := RoutesFor(all, direct, nil); r != nil {
		t.Fatalf("routes without relays: %+v", r)
	}
	if tok, err := TokenFor(base, all, direct, nil); err != nil || tok.Routes != nil || tok.ExitIP != base.ExitIP {
		t.Fatalf("token without relays: %+v %v", tok, err)
	}
	if _, err := TokenFor(base, only, direct, nil); !errors.Is(err, ErrNoRelayRoute) {
		t.Fatalf("relay-only user without relays: %v", err)
	}

	relays := []config.Relay{testRelay}
	tok, err := TokenFor(base, all, direct, relays)
	if err != nil || len(tok.Routes) != 2 || tok.Routes[0].Kind != pairing.RouteDirect || tok.Routes[1].Name != "tehran" || tok.Routes[1].ID != testRelay.ID ||
		tok.ExitIP != "198.51.100.9" || tok.Endpoints["ssh"] != 22 || tok.Persona != "cpanel" {
		t.Fatalf("all routes: %+v %v", tok, err)
	}
	none := only
	none.Relays = []string{}
	if _, err := TokenFor(base, none, direct, relays); !errors.Is(err, ErrNoRelayAssigned) {
		t.Fatalf("relay-only user with no relay assigned: %v", err)
	}
	tok, err = TokenFor(base, only, direct, relays)
	if err != nil || len(tok.Routes) != 1 || tok.Routes[0].Kind != pairing.RouteRelay || tok.ExitIP != "r.example.ir" ||
		tok.SNI != "r.example.ir" || tok.Endpoints["tls"] != 443 || tok.Endpoints["ssh"] != 0 || tok.Persona != "" {
		t.Fatalf("relay-only: %+v %v", tok, err)
	}
	enc := pairing.Encode(tok)
	if back, _, err := pairing.Decode(enc); err != nil || back.ExitIP == "198.51.100.9" {
		t.Fatalf("relay-only token names the foreign or does not decode: %v", err)
	}
	if r := RoutesFor(home, direct, relays); len(r) != 1 || r[0].Kind != pairing.RouteDirect {
		t.Fatalf("direct-only: %+v", r)
	}
	// The direct route unknown (no domain, behind NAT): only relays are named.
	if r := RoutesFor(all, &pairing.Route{Endpoints: map[string]int{"tls": 443}}, relays); len(r) != 1 || r[0].Kind != pairing.RouteRelay {
		t.Fatalf("unknown direct address: %+v", r)
	}
	// IPs only: the primary is the first address.
	ipOnly := testRelay
	ipOnly.Host = ""
	if tok, err := TokenFor(base, only, nil, []config.Relay{ipOnly}); err != nil || tok.ExitIP != "203.0.113.5" {
		t.Fatalf("relay without a host: %+v %v", tok, err)
	}
}

func TestAccountRoutes(t *testing.T) {
	m := relayBook(t)
	m.SetDirect(pairing.Route{Host: "198.51.100.9", Endpoints: map[string]int{"tls": 443}})
	via := m.Open(relayKey, "198.51.100.2", nil)
	if r := m.Relayed(via, "only", devA, "", idOf(m, "only")).Account().Routes; len(r) != 1 || r[0].Kind != pairing.RouteRelay {
		t.Fatalf("relay-only account routes: %+v", r)
	}
	if r := m.Open(aliKey, "x", nil).Account().Routes; len(r) != 2 || r[0].Host != "198.51.100.9" {
		t.Fatalf("account routes: %+v", r)
	}
	// The owner learns every route too (its app makes a user of its own for the relays);
	// the relays still never get the owner key.
	if a := m.Open(master, "x", nil).Account(); !a.Owner || len(a.Routes) != 2 || a.Routes[0].Kind != pairing.RouteDirect || a.Routes[1].Kind != pairing.RouteRelay {
		t.Fatalf("the owner's account routes: %+v", a)
	}
	if _, list := m.RelayUsers("tehran"); slices.ContainsFunc(list, func(u tunproto.RelayUser) bool { return u.Key == master }) {
		t.Fatal("a relay may learn the owner key")
	}
	if info := m.Info(config.User{Name: "only", Key: onlyKey, Routes: config.RoutesRelay}); len(info.TokenRoutes) != 1 {
		t.Fatalf("user info routes: %+v", info.TokenRoutes)
	}
}

// A device behind a relay that went quiet gives up its slot; coming back on the same
// session it must win a slot again, not keep the old one beside the new holder.
func TestRelayedQuietDeviceLosesSlot(t *testing.T) {
	m := New(master, []config.User{{Name: "one", Key: aliKey, MaxDevices: 1}}, "")
	m.SetRelays([]config.Relay{testRelay})
	via := m.Open(relayKey, "198.51.100.2", nil)
	a := m.Relayed(via, "one", devA, "", idOf(m, "one"))
	if a.Allow() != OK {
		t.Fatal("first device refused")
	}
	a.active.Store(time.Now().Add(-70 * time.Second).UnixNano()) // quiet past the window
	b := m.Relayed(via, "one", devB, "", idOf(m, "one"))
	if st := b.Allow(); st != OK {
		t.Fatalf("the slot of a quiet device was not free: %s", st)
	}
	if again := m.Relayed(via, "one", devA, "", idOf(m, "one")); again != a {
		t.Fatal("the quiet device got a new session")
	}
	if st := a.Allow(); st != Devices {
		t.Fatalf("the device that came back kept its old slot: %s", st)
	}
}

// A user removed between finding the session and tracking the stream: the stream is
// not taken.
func TestRelayedTrackAfterRemoval(t *testing.T) {
	m := relayBook(t)
	via := m.Open(relayKey, "198.51.100.2", nil)
	s := m.Relayed(via, "ali", devA, "", idOf(m, "ali"))
	m.Update(nil)
	if _, done, ok := s.Track(&trackConn{}); ok {
		done()
		t.Fatal("a stream was tracked on a removed user's session")
	}
	m.Update([]config.User{newUser("ali", aliKey)})
	if _, _, ok := s.Track(&trackConn{}); ok {
		t.Fatal("a stale session came back with the user")
	}
	if _, done, ok := m.Relayed(via, "ali", devA, "", idOf(m, "ali")).Track(&trackConn{}); !ok {
		t.Fatal("a fresh session refused its stream")
	} else {
		done()
	}
}

// A relay that says which key the app used: a key the user no longer has (reset) is
// refused before the relay's next sync, and a stream that names no key is refused.
func TestRelayedKeyID(t *testing.T) {
	m := relayBook(t)
	via := m.Open(relayKey, "198.51.100.2", nil)
	if m.Relayed(via, "ali", devA, "", rid(aliKey)) == nil {
		t.Fatal("the current key was refused")
	}
	if m.Relayed(via, "ali", devB, "", "") != nil {
		t.Fatal("a stream without a key id was accepted")
	}
	m.Update([]config.User{newUser("ali", "e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9")})
	if m.Relayed(via, "ali", devA, "", rid(aliKey)) != nil {
		t.Fatal("the old key still works through the relay after a reset")
	}
	if m.Relayed(via, "ali", devA, "", rid("e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9")) == nil {
		t.Fatal("the new key was refused")
	}
}

// idOf is the key id of user name's current key, as it reaches the test relay.
func idOf(m *Manager, name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u := m.byName[name]; u != nil {
		return rid(u.cfg.Key)
	}
	return ""
}

// rid is the key id an app's stream through the test relay names: that of the user's
// key derived for the relay.
func rid(key string) string { return tunproto.KeyID(tunproto.RelayAuthKey(key, testRelay.ID)) }

// A relay holds only keys derived for it: the sync never carries a user's own key,
// a derived key opens no direct pipe, and a stream must name the key derived for the
// relay it came through (not the user's own, not another relay's).
func TestRelayDerivedKeys(t *testing.T) {
	m := relayBook(t)
	_, list := m.RelayUsers("tehran")
	for _, u := range list {
		if u.Key == aliKey || u.Key == onlyKey || u.Key == master {
			t.Fatalf("the sync carries a key that opens the server: %+v", u)
		}
	}
	if list[0].Key != tunproto.RelayAuthKey(aliKey, testRelay.ID) {
		t.Fatalf("ali's relay key %q", list[0].Key)
	}
	if _, none := m.RelayUsers("tabriz"); len(none) != 0 {
		t.Fatalf("a relay not in use gets users: %+v", none)
	}
	tabriz := config.Relay{Name: "tabriz", Key: "c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5", ID: "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5", Host: "t.example.ir", Eps: map[string]int{"tls": 443}}
	m.SetRelays([]config.Relay{testRelay, tabriz})
	if _, other := m.RelayUsers("tabriz"); other[0].Key == list[0].Key {
		t.Fatal("two relays get the same key for a user")
	}
	m.SetRelays([]config.Relay{testRelay})
	if m.Open(list[0].Key, "x", nil) != nil || hasKey(m, list[0].Key) {
		t.Fatal("a key derived for a relay opens a direct pipe")
	}
	via := m.Open(relayKey, "198.51.100.2", nil)
	if m.Relayed(via, "ali", devA, "", tunproto.KeyID(aliKey)) != nil {
		t.Fatal("a stream named the user's own key")
	}
	if m.Relayed(via, "ali", devA, "", tunproto.KeyID(tunproto.RelayAuthKey(aliKey, "tabriz"))) != nil {
		t.Fatal("a stream named another relay's key")
	}
	if m.Relayed(via, "ali", devA, "", rid(aliKey)) == nil {
		t.Fatal("the key derived for this relay was refused")
	}
}

// What a relay says of an app is checked, and a relay cannot make a user (or itself)
// hold an endless number of devices.
func TestRelayedBounds(t *testing.T) {
	m := relayBook(t)
	via := m.Open(relayKey, "198.51.100.2", nil)
	if s := m.Relayed(via, "ali", "", "not an address", rid(aliKey)); s == nil || s.ip != "" || s.device != "relay:tehran" {
		t.Fatalf("a bad address: %+v", s)
	}
	if s := m.Relayed(via, "ali", "zz", "[fe80::1%eth0]:5", rid(aliKey)); s == nil || s.ip != "" {
		t.Fatalf("an address with a zone: %+v", s)
	}
	if s := m.Relayed(via, "ali", "", "[::ffff:5.6.7.8]:1", rid(aliKey)); s == nil || s.ip != "5.6.7.8" {
		t.Fatalf("a mapped address: %+v", s)
	}
	n := 0
	for i := range 100 {
		dev := fmt.Sprintf("%032x", i+1)
		if m.Relayed(via, "ali", dev, "", rid(aliKey)) != nil {
			n++
		}
	}
	m.mu.Lock()
	held := len(m.byName["ali"].relayed)
	m.mu.Unlock()
	if held != maxRelayedDevices(0) || n != held-2 { // two from the addresses above
		t.Fatalf("ali holds %d device sessions behind the relay (%d new), want %d", held, n, maxRelayedDevices(0))
	}
	old := MaxRelayedPerRelay
	MaxRelayedPerRelay = held + 3
	defer func() { MaxRelayedPerRelay = old }()
	n = 0
	for i := range 10 {
		if m.Relayed(via, "only", fmt.Sprintf("%032x", 1000+i), "", rid(onlyKey)) != nil {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("the relay got %d more devices, want 3", n)
	}
	// A device that left frees its place.
	m.mu.Lock()
	for _, s := range m.byName["only"].relayed {
		m.forgetLocked(s)
		break
	}
	m.mu.Unlock()
	if m.Relayed(via, "only", fmt.Sprintf("%032x", 2000), "", rid(onlyKey)) == nil {
		t.Fatal("a freed place was not given again")
	}
	m.Update([]config.User{newUser("ali", aliKey)}) // "only" removed: its places go too
	if s := m.Relayed(via, "ali", fmt.Sprintf("%032x", 1), "", rid(aliKey)); s == nil {
		t.Fatal("ali lost a device session it holds")
	}
}

// Through a relay a user's account names the user's relays and never the direct route
// (which comes from the token); it travels sealed, so the relay learns nothing of it.
func TestRelayedAccountNamesTheUsersRelays(t *testing.T) {
	m := relayBook(t)
	other := config.Relay{Name: "tabriz", Key: "c4c4c4c4c4c4c4c4c4c4c4c4c4c4c4c4", ID: "e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4", Host: "t.example.ir", Eps: map[string]int{"tls": 443}}
	m.SetRelays([]config.Relay{testRelay, other})
	m.SetDirect(pairing.Route{Host: "198.51.100.9", Endpoints: map[string]int{"tls": 443}})
	via := m.Open(relayKey, "198.51.100.2", nil)
	r := m.Relayed(via, "ali", devA, "", rid(aliKey)).Account().Routes
	if len(r) != 2 || r[0].Kind != pairing.RouteRelay || r[1].Kind != pairing.RouteRelay || r[0].Name != "tehran" || r[0].ID != testRelay.ID || r[1].Name != "tabriz" {
		t.Fatalf("routes through a relay: %+v", r)
	}
	if r := m.Open(aliKey, "x", nil).Account().Routes; len(r) != 3 {
		t.Fatalf("routes on a direct pipe: %+v", r)
	}
}

// Changed wakes a relay's long poll on every change of users or relays.
func TestChangedWakesTheSync(t *testing.T) {
	m := relayBook(t)
	ch := m.Changed()
	select {
	case <-ch:
		t.Fatal("woke without a change")
	default:
	}
	m.Update([]config.User{newUser("ali", aliKey)})
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("a users change did not wake the sync")
	}
	ch = m.Changed()
	m.SetRelays(nil)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("a relays change did not wake the sync")
	}
}

// A relay removed and added again under its name gets a new id (and key): none of the
// keys the old one held lets anybody in, and its sync carries new ones. A relay with no
// id is left out.
func TestRelayAddedAgainUnderItsName(t *testing.T) {
	m := relayBook(t)
	_, old := m.RelayUsers("tehran")
	again := testRelay
	again.Key, again.ID = "c6c6c6c6c6c6c6c6c6c6c6c6c6c6c6c6", "e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6e6"
	m.SetRelays([]config.Relay{again})
	via := m.Open(again.Key, "198.51.100.2", nil)
	if via == nil {
		t.Fatal("the new relay's pipe was refused")
	}
	if m.Relayed(via, "ali", devA, "", rid(aliKey)) != nil {
		t.Fatal("a key the old relay held was taken")
	}
	if m.Relayed(via, "ali", devA, "", tunproto.KeyID(tunproto.RelayAuthKey(aliKey, again.ID))) == nil {
		t.Fatal("the key derived for the new id was refused")
	}
	if _, now := m.RelayUsers("tehran"); now[0].Key == old[0].Key {
		t.Fatal("the sync carries the old relay's keys")
	}
	// Only the id changed (a hand edit): the relay's open sessions end too.
	moved := again
	moved.ID = "e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7"
	gen := m.SyncGen()
	m.SetRelays([]config.Relay{moved})
	if m.SyncGen() == gen {
		t.Error("a new id did not move the generation on")
	}
	if m.Relayed(via, "ali", devA, "", tunproto.KeyID(tunproto.RelayAuthKey(aliKey, again.ID))) != nil {
		t.Fatal("a pipe of the relay before its id changed still carries streams")
	}
	noID := testRelay
	noID.ID = ""
	m.SetRelays([]config.Relay{noID})
	if len(m.Relays()) != 0 || m.Open(noID.Key, "198.51.100.2", nil) != nil {
		t.Fatal("a relay without an id was taken")
	}
	if _, list := m.RelayUsers("tehran"); len(list) != 0 {
		t.Fatalf("a relay without an id gets keys: %+v", list)
	}
}

// A user given some relays is synced to, carried by and told of those only; taking a
// relay from a user ends the user's streams through it.
func TestPerUserRelays(t *testing.T) {
	tabriz := config.Relay{Name: "tabriz", Key: "c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8", ID: "e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8", Host: "t.example.ir", Eps: map[string]int{"tls": 443}}
	ali := newUser("ali", aliKey)
	ali.Relays = []string{tabriz.ID}
	m := New(master, []config.User{ali, {Name: "only", Key: onlyKey, Routes: config.RoutesRelay}}, "")
	m.SetRelays([]config.Relay{testRelay, tabriz})
	names := func(relay string) []string {
		_, l := m.RelayUsers(relay)
		var out []string
		for _, u := range l {
			out = append(out, u.Name)
		}
		return out
	}
	if got := names("tehran"); len(got) != 1 || got[0] != "only" {
		t.Fatalf("tehran syncs %v", got)
	}
	if got := names("tabriz"); len(got) != 2 {
		t.Fatalf("tabriz syncs %v", got)
	}
	viaTehran := m.Open(relayKey, "198.51.100.2", nil)
	if m.Relayed(viaTehran, "ali", devA, "", rid(aliKey)) != nil {
		t.Fatal("a relay the user was not given carried the user")
	}
	viaTabriz := m.Open(tabriz.Key, "198.51.100.3", nil)
	tabrizID := tunproto.KeyID(tunproto.RelayAuthKey(aliKey, tabriz.ID))
	s := m.Relayed(viaTabriz, "ali", devA, "", tabrizID)
	if s == nil {
		t.Fatal("the relay the user was given refused the user")
	}
	if rs := RoutesFor(ali, nil, m.Relays()); len(rs) != 1 || rs[0].Name != "tabriz" {
		t.Fatalf("routes %+v", rs)
	}
	if info := m.Info(ali); info.AllRelays || len(info.RelayNames) != 1 || info.RelayNames[0] != "tabriz" {
		t.Fatalf("info %+v", info)
	}
	if info := m.Info(config.User{Name: "only", Key: onlyKey, Routes: config.RoutesRelay}); !info.AllRelays {
		t.Fatal("a user without a list is not on every relay")
	}
	c := &trackConn{}
	_, done, ok := s.Track(c)
	if !ok {
		t.Fatal("stream not tracked")
	}
	defer done()
	ali.Relays = []string{}
	m.Update([]config.User{ali, {Name: "only", Key: onlyKey, Routes: config.RoutesRelay}})
	if m.Relayed(viaTabriz, "ali", devA, "", tabrizID) != nil {
		t.Fatal("a user with no relays was carried")
	}
	if c.closed.Load() != 1 {
		t.Fatal("the stream through a relay taken from the user stayed open")
	}
}

// Book: relays are given by name and kept as ids; all, none and unknown names.
func TestBookRelays(t *testing.T) {
	tabriz := config.Relay{Name: "tabriz", Key: "c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8", ID: "e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8"}
	b := &Book{Master: master, Relays: []config.Relay{testRelay, tabriz}}
	some := []string{"TABRIZ"}
	u, err := b.Add("ali", Limits{Relays: &some})
	if err != nil || len(u.Relays) != 1 || u.Relays[0] != tabriz.ID {
		t.Fatalf("%+v %v", u, err)
	}
	if u, err := b.Add("bob", Limits{}); err != nil || u.Relays != nil {
		t.Fatalf("a new user is not on every relay: %+v %v", u, err)
	}
	none := []string{}
	if u, err := b.Set("ali", Limits{Relays: &none}); err != nil || u.Relays == nil || len(u.Relays) != 0 {
		t.Fatalf("none: %+v %v", u, err)
	}
	if u, err := b.Set("ali", Limits{AllRelays: true}); err != nil || u.Relays != nil {
		t.Fatalf("all: %+v %v", u, err)
	}
	bad := []string{"mashhad"}
	if _, err := b.Set("ali", Limits{Relays: &bad}); err == nil {
		t.Fatal("an unknown relay was taken")
	}
	if _, err := b.Set("ali", Limits{Relays: &some, AllRelays: true}); err == nil {
		t.Fatal("some and all at once")
	}
	if u := b.Users[0]; u.Relays != nil {
		t.Fatalf("a refused change was kept: %+v", u)
	}
	if names, all := RelayNames(config.User{Relays: []string{tabriz.ID, "dead"}}, b.Relays); all || len(names) != 1 {
		t.Fatalf("names %v %v", names, all)
	}
}

// A device whose streams span two relays: taking one relay from the user closes the
// streams through it, also when the device's session came in through the other one,
// and the streams through the relay still allowed stay open.
func TestUnassignedRelayClosesItsStreams(t *testing.T) {
	tabriz := config.Relay{Name: "tabriz", Key: "c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8c8", ID: "e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8e8", Host: "t.example.ir", Eps: map[string]int{"tls": 443}}
	ali := newUser("ali", aliKey)
	m := New(master, []config.User{ali}, "")
	m.SetRelays([]config.Relay{testRelay, tabriz})
	viaTehran := m.Open(relayKey, "198.51.100.2", nil)
	viaTabriz := m.Open(tabriz.Key, "198.51.100.3", nil)
	tabrizID := tunproto.KeyID(tunproto.RelayAuthKey(aliKey, tabriz.ID))

	s := m.Relayed(viaTehran, "ali", devA, "", rid(aliKey)) // the session comes in through tehran
	if s == nil {
		t.Fatal("refused")
	}
	if m.Relayed(viaTabriz, "ali", devA, "", tabrizID) != s {
		t.Fatal("one device, two sessions")
	}
	throughTabriz := &trackConn{}
	_, done1, ok := s.TrackVia(throughTabriz, viaTabriz)
	if !ok {
		t.Fatal("not tracked")
	}
	defer done1()
	if m.Relayed(viaTehran, "ali", devA, "", rid(aliKey)) != s { // its last stream: tehran again
		t.Fatal("one device, two sessions")
	}
	throughTehran := &trackConn{}
	_, done2, _ := s.TrackVia(throughTehran, viaTehran)
	defer done2()

	ali.Relays = []string{testRelay.ID} // tabriz taken away
	m.Update([]config.User{ali})
	if throughTabriz.closed.Load() != 1 {
		t.Fatal("the stream through the relay taken from the user stayed open")
	}
	if throughTehran.closed.Load() != 0 {
		t.Fatal("a stream through a relay still allowed was closed")
	}
	if _, _, ok := s.TrackVia(&trackConn{}, viaTabriz); ok {
		t.Fatal("a new stream through the relay taken away was tracked")
	}
}
