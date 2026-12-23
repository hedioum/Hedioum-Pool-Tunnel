package client

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// fakeAdmin is a server's user list behind adminAsk; it records the tokens asked with.
type fakeAdmin struct {
	mu     sync.Mutex
	users  []users.UserInfo
	tokens []string
	adds   int
	sets   int
	n      byte
}

func (f *fakeAdmin) ask(_ context.Context, token string, req users.AdminRequest) (users.AdminReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, token)
	switch req.Op {
	case "list":
		return users.AdminReply{Users: slices.Clone(f.users)}, nil
	case "set":
		for i := range f.users {
			if f.users[i].Name == req.Name && req.Limits.Routes != nil {
				f.users[i].Routes = *req.Limits.Routes
			}
		}
		f.sets++
		return users.AdminReply{}, nil
	case "add":
		if req.Limits.Routes == nil || *req.Limits.Routes != config.RoutesRelay {
			return users.AdminReply{}, errors.New("a personal user must be relay-only")
		}
		f.adds++
		f.n++
		u := users.UserInfo{User: config.User{Name: req.Name, Key: string(rune('a'+f.n%6)) + "1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"}}
		f.users = append(f.users, u)
		return users.AdminReply{User: &u}, nil
	}
	return users.AdminReply{}, nil
}

func (f *fakeAdmin) remove(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users = slices.DeleteFunc(f.users, func(u users.UserInfo) bool { return u.Name == name })
}

func useFakeAdmin(t *testing.T) *fakeAdmin {
	f := &fakeAdmin{}
	old := adminAsk
	adminAsk = f.ask
	t.Cleanup(func() { adminAsk = old })
	return f
}

const devSecret = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

// The owner's device makes its user once, reuses it, and makes it again when someone
// removed it; every request goes with the owner's token.
func TestEnsurePersonal(t *testing.T) {
	f := useFakeAdmin(t)
	owner := routedToken("198.51.100.4", directRoute("198.51.100.4"), relayRoute("a", "203.0.113.5"))
	name := personalName(devSecret, testKey)
	if !IsPersonal(name) || name != personalName(devSecret, testKey) || name == personalName(devSecret, "ffffffffffffffffffffffffffffffff") {
		t.Fatalf("name %q", name)
	}
	p, err := ensurePersonal(context.Background(), owner, name)
	if err != nil || p.Name != name || len(p.Key) != 32 || f.adds != 1 {
		t.Fatalf("create: %+v %v adds=%d", p, err, f.adds)
	}
	again, err := ensurePersonal(context.Background(), owner, name)
	if err != nil || *again != *p || f.adds != 1 {
		t.Fatalf("reuse: %+v %v adds=%d", again, err, f.adds)
	}
	f.remove(name)
	re, err := ensurePersonal(context.Background(), owner, name)
	if err != nil || re.Name != name || re.Key == p.Key || f.adds != 2 {
		t.Fatalf("recreate: %+v %v adds=%d", re, err, f.adds)
	}
	for _, tok := range f.tokens {
		if tok != owner {
			t.Fatal("an admin request went without the owner's token")
		}
	}
}

// Relay routes of the owner's token are offered only with this device's own user, and
// dial with its key; the direct route keeps the owner key.
func TestPersonalRelayKey(t *testing.T) {
	owner := routedToken("198.51.100.4", directRoute("198.51.100.4"))
	srv := Server{ID: "a", Token: owner, Routes: []pairing.Route{directRoute("198.51.100.4"), relayRoute("a", "203.0.113.5")}}
	if !slices.Equal(keys(srv.routes()), []string{"direct", "relay:a"}) || srv.relayKey() != "" {
		t.Fatal("a user's token lost its relays")
	}
	srv.Owner = true
	if !slices.Equal(keys(srv.routes()), []string{"direct"}) || !srv.hasRelays() {
		t.Fatalf("owner without a user of its own: %v", keys(srv.routes()))
	}
	srv.Personal = &SharedUser{Name: "owner-abcd", Key: "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"}
	if !slices.Equal(keys(srv.routes()), []string{"direct", "relay:a"}) || srv.relayKey() != srv.Personal.Key {
		t.Fatalf("owner with its own user: %v", keys(srv.routes()))
	}

	e := &engine{cfg: EngineConfig{Owner: true, RelayKey: srv.Personal.Key}, base: config.ForeignNode{AuthToken: testKey}}
	a := netip.MustParseAddr("203.0.113.5")
	if n, err := e.node(relayRoute("a", "203.0.113.5"), a); err != nil || n.AuthToken != tunproto.RelayAuthKey(srv.Personal.Key, relayID("a")) {
		t.Fatal("the relay route dials without this device's own key derived for the relay")
	}
	if n, err := e.node(directRoute("198.51.100.4"), a); err != nil || n.AuthToken != testKey {
		t.Fatal("the direct route left the owner key")
	}
	if got := keys(e.usable(srv.Routes)); !slices.Equal(got, []string{"direct", "relay:a"}) {
		t.Fatal(got)
	}
	e.cfg.RelayKey = ""
	if got := keys(e.usable(srv.Routes)); !slices.Equal(got, []string{"direct"}) {
		t.Fatalf("relays offered with the owner key: %v", got)
	}
	if _, err := e.node(relayRoute("a", "203.0.113.5"), a); err == nil {
		t.Fatal("the owner key would go to a relay")
	}
	// A user's token: relays dial with the user's key derived for each relay.
	u := &engine{base: config.ForeignNode{AuthToken: testKey}}
	if n, err := u.node(relayRoute("a", "203.0.113.5"), a); err != nil || n.AuthToken != tunproto.RelayAuthKey(testKey, relayID("a")) || n.AuthToken == testKey {
		t.Fatalf("a user's relay key %q", n.AuthToken)
	}
	// Every stream through the relay is sealed with the user's own key, for that relay.
	if n, _ := u.node(relayRoute("a", "203.0.113.5"), a); n.E2EKey != testKey || n.E2ERelayID != relayID("a") {
		t.Fatalf("inner layer %q %q", n.E2EKey, n.E2ERelayID)
	}
	if n, _ := u.node(directRoute("203.0.113.9"), a); n.E2EKey != "" {
		t.Fatal("the inner layer on the direct route")
	}
	// The key comes from the relay's id, not its name: a relay added again under its
	// name (a new id) gets another key, and a route without an id gets none.
	again := relayRoute("a", "203.0.113.5")
	again.ID = relayID("a again")
	if n, err := u.node(again, a); err != nil || n.AuthToken != tunproto.RelayAuthKey(testKey, again.ID) {
		t.Fatalf("a relay added again: %q %v", n.AuthToken, err)
	}
	again.ID = ""
	if n, err := u.node(again, a); err == nil || n.AuthToken != "" {
		t.Fatalf("a relay route without an id dialed with %q", n.AuthToken)
	}
	// The personal key never goes into the token the server is shared or managed with.
	if tk, _, _ := pairing.Decode(srv.Token); tk.AuthKey != testKey {
		t.Fatal("the stored token changed")
	}
}

// The helper makes the user after the owner's connection and drops nothing on a
// failure; the next connection reuses it or makes it again.
func TestHelperPersonal(t *testing.T) {
	f := useFakeAdmin(t)
	h, _ := newTestHelper(t)
	srv, err := h.store.Add("A", routedToken("198.51.100.4", directRoute("198.51.100.4")))
	if err != nil {
		t.Fatal(err)
	}
	h.store.learnRoutes(srv.ID, []pairing.Route{directRoute("198.51.100.4"), relayRoute("a", "203.0.113.5")})
	get := func() Server {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, s := range h.store.Servers {
			if s.ID == srv.ID {
				return s
			}
		}
		return Server{}
	}
	wait := func(ok func(Server) bool) Server {
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if s := get(); ok(s) {
				return s
			}
		}
		t.Fatalf("server: %+v", get())
		return Server{}
	}
	h.personalFor(context.Background(), srv.ID, false) // not known as the owner's yet
	time.Sleep(50 * time.Millisecond)
	if get().Personal != nil || f.adds != 0 {
		t.Fatal("a user's token made a user")
	}
	h.personalFor(context.Background(), srv.ID, true)
	s := wait(func(s Server) bool { return s.Personal != nil })
	if !s.Owner || !IsPersonal(s.Personal.Name) || s.relayKey() != s.Personal.Key {
		t.Fatalf("%+v", s)
	}
	first := *s.Personal
	f.remove(first.Name)
	h.personalFor(context.Background(), srv.ID, false) // through a relay: the account is the device's own
	s = wait(func(s Server) bool { return s.Personal != nil && s.Personal.Key != first.Key })
	if s.Personal.Name != first.Name || f.adds != 2 {
		t.Fatalf("recreate: %+v adds=%d", s.Personal, f.adds)
	}
}

// A user an owner's device made for itself is never handed on.
func TestPersonalNotShared(t *testing.T) {
	f := useFakeAdmin(t)
	tok := routedToken("198.51.100.4", directRoute("198.51.100.4"))
	if _, _, err := ShareToken(context.Background(), tok, "owner-1a2b", nil); err == nil {
		t.Fatal("Share handed out a personal user")
	}
	if _, err := UserToken(context.Background(), tok, "owner-1a2b"); err == nil {
		t.Fatal("Show token handed out a personal user")
	}
	if len(f.tokens) != 0 {
		t.Fatal("the server was asked at all")
	}
	if IsPersonal("owner-1A2B") || IsPersonal("owner-1a2") || IsPersonal("share-1a2b") || !IsPersonal("owner-00ff") {
		t.Fatal("IsPersonal")
	}
}

// Routes are learned only from an Account that came over the direct route: the direct
// route itself never changes, and a relay it no longer names is dropped.
func TestRoutesLearnedOnlyFromTheServer(t *testing.T) {
	have := []pairing.Route{directRoute("198.51.100.4"), relayRoute("a", "203.0.113.5"), relayRoute("b", "203.0.113.6")}
	forged := directRoute("192.0.2.66")
	got, changed := mergeRoutes(have, []pairing.Route{forged, relayRoute("b", "203.0.113.7"), relayRoute("c", "203.0.113.8")})
	if !changed || !slices.Equal(keys(got), []string{"direct", "relay:b", "relay:c"}) || got[0].Host != "198.51.100.4" || got[1].Host != "203.0.113.7" {
		t.Fatalf("merged %+v", got)
	}
	if got, _ := mergeRoutes(have, nil); !slices.Equal(keys(got), []string{"direct"}) {
		t.Fatalf("no relays named: %v", keys(got))
	}
	only := []pairing.Route{relayRoute("a", "203.0.113.5")}
	if got, changed := mergeRoutes(only, []pairing.Route{directRoute("192.0.2.66"), relayRoute("z", "192.0.2.67")}); changed || !slices.Equal(keys(got), []string{"relay:a"}) {
		t.Fatalf("a relay-only user learned %v", keys(got))
	}

	e := &engine{routes: have, picker: newRoutePicker(have, RouteAuto, "")}
	relayed := &Account{Owner: true, Routes: []pairing.Route{forged}}
	e.learn(relayed, "relay:a", false)
	if e.cfg.Owner || e.routes[0].Host != "198.51.100.4" || len(e.routes) != 3 {
		t.Fatal("an answer through a relay was taken")
	}
	direct := &Account{Owner: true, Routes: []pairing.Route{forged, relayRoute("a", "203.0.113.5")}}
	e.learn(direct, RouteDirect, false)
	if !e.cfg.Owner || !slices.Equal(keys(e.routes), []string{"direct"}) || e.routes[0].Host != "198.51.100.4" {
		t.Fatalf("the owner's answer over the direct route: owner=%v %v", e.cfg.Owner, keys(e.routes))
	}

	// Sealed through a relay: the relays are learned, never the direct route or the owner.
	e = &engine{routes: only, picker: newRoutePicker(only, RouteAuto, "")}
	sealed := &Account{Owner: true, Routes: []pairing.Route{forged, relayRoute("a", "203.0.113.5"), relayRoute("b", "203.0.113.6")}}
	e.learn(sealed, "relay:a", true)
	if e.cfg.Owner || !slices.Equal(keys(e.routes), []string{"relay:a", "relay:b"}) {
		t.Fatalf("a sealed answer through a relay: owner=%v %v", e.cfg.Owner, keys(e.routes))
	}
	e.learn(&Account{Routes: []pairing.Route{relayRoute("c", "203.0.113.7")}}, "relay:a", false)
	if !slices.Equal(keys(e.routes), []string{"relay:a", "relay:b"}) {
		t.Fatalf("an answer not sealed was taken: %v", keys(e.routes))
	}
}

// An answer that came while the pool changed route is dropped: it may have come through
// a relay and be taken for the server's own.
func TestAccountAnswerDuringASwitch(t *testing.T) {
	var w accountWatch
	var epoch atomic.Int64
	release := make(chan struct{})
	w.askWith(context.Background(), func(context.Context) (users.Account, error) {
		<-release
		return users.Account{Owner: true}, nil
	}, RouteDirect, &epoch, func(error) {})
	epoch.Add(1) // the pool moved to a relay meanwhile
	close(release)
	for w.busy.Load() {
		time.Sleep(time.Millisecond)
	}
	if a, _, _ := w.account(); a != nil {
		t.Fatal("an answer from before a switch was kept")
	}
	w.askWith(context.Background(), func(context.Context) (users.Account, error) {
		return users.Account{User: "ali"}, nil
	}, "relay:a", &epoch, func(error) {})
	for w.busy.Load() {
		time.Sleep(time.Millisecond)
	}
	if a, via, _ := w.account(); a == nil || a.User != "ali" || via != "relay:a" {
		t.Fatalf("%+v %q", a, via)
	}
}

// A user's device id is made from the user's own key on every route, not from the
// key derived for a relay.
func TestDeviceKeyOnRelays(t *testing.T) {
	u := &engine{base: config.ForeignNode{AuthToken: testKey}}
	a := netip.MustParseAddr("203.0.113.5")
	if n, _ := u.node(relayRoute("a", "203.0.113.5"), a); n.DeviceKey != testKey {
		t.Fatalf("device key %q", n.DeviceKey)
	}
	if n, _ := u.node(directRoute("198.51.100.4"), a); n.DeviceKey != "" || n.AuthToken != testKey {
		t.Fatalf("direct: %+v", n)
	}
}

// A relay-only user's token manages nothing and is shared as it is, without a dial.
func TestRelayOnlyTokenManagesNothing(t *testing.T) {
	tok := pairing.Encode(pairing.Token{ExitIP: "203.0.113.5", AuthKey: testKey, Endpoints: map[string]int{"tls": 8443}, Routes: []pairing.Route{relayRoute("a", "203.0.113.5")}})
	began := time.Now()
	if out, made, err := ShareToken(context.Background(), tok, "", nil); err != nil || out != tok || made != nil {
		t.Fatalf("share: %v %v", made, err)
	}
	if _, _, err := ManageUsers(context.Background(), tok, users.AdminRequest{Op: "list"}); ErrorCode(err) != CodeUsersNotOwner {
		t.Fatalf("manage: %v", err)
	}
	if time.Since(began) > time.Second {
		t.Fatal("a relay-only token was dialed")
	}
}

// A personal user made before it was relay-only is made relay-only when reused.
func TestPersonalReuseMakesItRelayOnly(t *testing.T) {
	f := useFakeAdmin(t)
	f.users = []users.UserInfo{{User: config.User{Name: "owner-abcd", Key: "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"}}}
	p, err := ensurePersonal(context.Background(), routedToken("198.51.100.4", directRoute("198.51.100.4")), "owner-abcd")
	if err != nil || p.Key != "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3" || f.sets != 1 || f.users[0].Routes != config.RoutesRelay || f.adds != 0 {
		t.Fatalf("%+v %v sets=%d", p, err, f.sets)
	}
	if _, err := ensurePersonal(context.Background(), routedToken("198.51.100.4", directRoute("198.51.100.4")), "owner-abcd"); err != nil || f.sets != 1 {
		t.Fatal("a relay-only personal user was set again")
	}
}

// The stored routes never replace the token's direct route (one stored before routes
// were learned only from the server itself).
func TestStoredDirectRouteIgnored(t *testing.T) {
	srv := Server{Token: routedToken("198.51.100.4", directRoute("198.51.100.4")),
		Routes: []pairing.Route{directRoute("192.0.2.66"), relayRoute("a", "203.0.113.5")}}
	rs := srv.allRoutes()
	if !slices.Equal(keys(rs), []string{"direct", "relay:a"}) || rs[0].Host != "198.51.100.4" {
		t.Fatalf("%+v", rs)
	}
}
