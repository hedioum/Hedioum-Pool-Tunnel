package client

import (
	"context"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// fakeAdmin is a server's user list behind adminAsk; it records the tokens asked with.
type fakeAdmin struct {
	mu     sync.Mutex
	users  []users.UserInfo
	tokens []string
	adds   int
	n      byte
}

func (f *fakeAdmin) ask(_ context.Context, token string, req users.AdminRequest) (users.AdminReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens = append(f.tokens, token)
	switch req.Op {
	case "list":
		return users.AdminReply{Users: slices.Clone(f.users)}, nil
	case "add":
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
	if n := e.node(relayRoute("a", "203.0.113.5"), a); n.AuthToken != srv.Personal.Key {
		t.Fatal("the relay route dials without this device's own key")
	}
	if n := e.node(directRoute("198.51.100.4"), a); n.AuthToken != testKey {
		t.Fatal("the direct route left the owner key")
	}
	if got := keys(e.usable(srv.Routes)); !slices.Equal(got, []string{"direct", "relay:a"}) {
		t.Fatal(got)
	}
	e.cfg.RelayKey = ""
	if got := keys(e.usable(srv.Routes)); !slices.Equal(got, []string{"direct"}) {
		t.Fatalf("relays offered with the owner key: %v", got)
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
