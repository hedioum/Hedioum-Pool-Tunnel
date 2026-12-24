package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

func relayRoute(name, host string, ips ...string) pairing.Route {
	return pairing.Route{Kind: pairing.RouteRelay, Name: name, ID: relayID(name), Host: host, IPs: ips, SNI: "relay.example", Endpoints: map[string]int{"tls": 8443}}
}

// relayID is the id the test relay called name has.
func relayID(name string) string {
	h := sha256.Sum256([]byte(name))
	return hex.EncodeToString(h[:16])
}

func directRoute(host string) pairing.Route {
	return pairing.Route{Kind: pairing.RouteDirect, Host: host, SNI: "sni.example", Endpoints: map[string]int{"ssh": 22, "tls": 443}}
}

func routedToken(primary string, rs ...pairing.Route) string {
	return pairing.Encode(pairing.Token{ExitIP: primary, AuthKey: testKey, SNI: "sni.example", Endpoints: map[string]int{"ssh": 22, "tls": 443}, Routes: rs})
}

func keys(rs []pairing.Route) []string {
	var out []string
	for _, r := range rs {
		out = append(out, routeKey(r))
	}
	return out
}

func TestTokenRoutes(t *testing.T) {
	// A token from before v0.14: one direct route of its primary address and ports.
	rs, err := TokenRoutes(testToken("203.0.113.9"))
	if err != nil || len(rs) != 1 || rs[0].Kind != pairing.RouteDirect || rs[0].Host != "203.0.113.9" || rs[0].SNI != "sni.example" || rs[0].Endpoints["tls"] != 443 {
		t.Fatalf("%+v %v", rs, err)
	}
	// With routes: those, without the broken ones and later duplicates.
	tok := routedToken("198.51.100.7",
		relayRoute("tehran", "198.51.100.7"), directRoute("203.0.113.9"),
		pairing.Route{Kind: pairing.RouteRelay, Name: "noports", Host: "198.51.100.8"},
		pairing.Route{Kind: "teleport", Host: "x", Endpoints: map[string]int{"tls": 1}},
		pairing.Route{Kind: pairing.RouteRelay, Host: "198.51.100.9", Endpoints: map[string]int{"tls": 1}}, // no name
		relayRoute("tehran", "198.51.100.10"))
	rs, err = TokenRoutes(tok)
	if err != nil || !slices.Equal(keys(rs), []string{"relay:tehran", "direct"}) || rs[0].Host != "198.51.100.7" {
		t.Fatalf("%v %+v %v", keys(rs), rs, err)
	}
	// The primary stays what older apps use.
	if n, err := ParseToken(tok); err != nil || n.TargetIP != "198.51.100.7" {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err := TokenRoutes("nonsense"); err == nil {
		t.Error("accepted a bad token")
	}
}

func TestRouteSetting(t *testing.T) {
	for in, want := range map[string]string{"": "auto", " auto ": "auto", "direct": "direct", "relay:tehran": "relay:tehran"} {
		if got, err := NormalizeRoute(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"relay:", "relay", "fastest", "relay:a b"} {
		if _, err := NormalizeRoute(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A state file from before v0.14 has no routes; it decodes, and the apps get the token's.
func TestOldStoreGetsRoutes(t *testing.T) {
	dir := t.TempDir()
	old := fmt.Sprintf(`{"owner_uid":%d,"active":"a1","servers":[{"id":"a1","name":"home","token":%q}],"settings":{"mode":"system","direct":[],"socks_port":10808,"max_pipes":20,"kill_switch":true}}`, os.Getuid(), testToken("203.0.113.9"))
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := NewHelper(dir, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	st := h.status()
	if len(st.Servers) != 1 || st.Servers[0].Route != RouteAuto || len(st.Servers[0].Routes) != 1 || st.Servers[0].Routes[0].Host != "203.0.113.9" {
		t.Fatalf("%+v", st.Servers)
	}
	// The JSON the apps read.
	b, _ := json.Marshal(st.Servers[0])
	for _, want := range []string{`"route":"auto"`, `"routes":[{"kind":"direct","host":"203.0.113.9","sni":"sni.example","eps":{"ssh":22,"tls":443}}]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
	// The route chosen survives a save and a reload; an unknown one is refused.
	if r := h.handle(Request{Cmd: "route", ID: "a1", Route: "relay:tehran"}); r.OK {
		t.Error("chose a relay the server does not offer")
	}
	if r := h.handle(Request{Cmd: "route", ID: "a1", Route: "direct"}); !r.OK {
		t.Fatal(r.Error)
	}
	if r := h.handle(Request{Cmd: "route", ID: "zz", Route: "direct"}); r.OK {
		t.Error("changed an unknown server")
	}
	s, err := OpenStore(dir)
	if err != nil || s.Servers[0].Route != RouteDirect {
		t.Fatalf("%+v %v", s.Servers, err)
	}
	if r := h.handle(Request{Cmd: "route", ID: "a1", Route: "auto"}); !r.OK || r.Status.Servers[0].Route != RouteAuto {
		t.Fatalf("%+v", r)
	}
}

func TestRouteOrderAndPicker(t *testing.T) {
	rs := []pairing.Route{directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1"), relayRoute("b", "198.51.100.2")}
	if got := keys(routeOrder(rs, RouteAuto, "relay:b")); !slices.Equal(got, []string{"relay:b", "direct", "relay:a"}) {
		t.Errorf("sticky: %v", got)
	}
	if got := keys(routeOrder(rs, "relay:a", "relay:b")); !slices.Equal(got, []string{"relay:a"}) {
		t.Errorf("pinned: %v", got)
	}
	if got := routeOrder(rs, "relay:gone", ""); len(got) != 0 {
		t.Errorf("pinned to a missing route: %v", got)
	}

	// First connection: measured, the quickest first, the failed last.
	p := newRoutePicker(rs, "", "")
	if p.measured {
		t.Fatal("nothing measured yet")
	}
	p.ranked([]time.Duration{90 * time.Millisecond, 0, 40 * time.Millisecond})
	if got := keys(p.order); !slices.Equal(got, []string{"relay:b", "direct", "relay:a"}) {
		t.Errorf("ranked: %v", got)
	}
	// Failures move on, round the list.
	for _, want := range []string{"direct", "relay:a", "relay:b"} {
		if !p.next() {
			t.Fatal("no next route")
		}
		if r, _ := p.current(); routeKey(r) != want {
			t.Errorf("next is %s, want %s", routeKey(r), want)
		}
	}
	// A route that worked before needs no measuring, and a pinned one never moves.
	if p := newRoutePicker(rs, "", "direct"); !p.measured {
		t.Error("measured again with a last good route")
	}
	if p := newRoutePicker(rs, "relay:a", ""); !p.measured || p.next() {
		t.Error("a pinned route changed")
	}
	if p := newRoutePicker(rs[:1], "", ""); !p.measured || p.next() {
		t.Error("one route only, yet measuring or switching")
	}
	// Learned routes keep the one in use first.
	p = newRoutePicker(rs, "", "relay:a")
	p.update([]pairing.Route{directRoute("203.0.113.9"), relayRoute("c", "198.51.100.3"), relayRoute("a", "198.51.100.11")})
	if r, _ := p.current(); routeKey(r) != "relay:a" || r.Host != "198.51.100.11" || !slices.Equal(keys(p.order), []string{"relay:a", "direct", "relay:c"}) {
		t.Errorf("updated: %v", keys(p.order))
	}
}

func TestSwitchDue(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		fails  int
		noPipe time.Time
		want   bool
	}{
		{0, time.Time{}, false}, {2, time.Time{}, false}, {3, time.Time{}, true},
		{0, now.Add(-59 * time.Second), false}, {0, now.Add(-60 * time.Second), true},
	} {
		if got := switchDue(c.fails, c.noPipe, now); got != c.want {
			t.Errorf("%d fails, no pipe since %v: %v", c.fails, now.Sub(c.noPipe), got)
		}
	}
}

func fakeLookup(answers map[string][]string) lookupFunc {
	return func(_ context.Context, network, host string) ([]netip.Addr, error) {
		var out []netip.Addr
		for _, s := range answers[network+" "+host] {
			out = append(out, netip.MustParseAddr(s))
		}
		if len(out) == 0 {
			return nil, errors.New("no such host")
		}
		return out, nil
	}
}

func TestRouteAddrs(t *testing.T) {
	lookup := fakeLookup(map[string][]string{
		"ip4 relay.example": {"198.51.100.1", "198.51.100.2"},
		"ip6 relay.example": {"2001:db8::1"},
	})
	r := relayRoute("a", "relay.example", "198.51.100.3", "198.51.100.1", "bogus")
	got, answers := routeAddrs(context.Background(), lookup, r, []string{"192.0.2.99"})
	if want := "[198.51.100.1 198.51.100.2 2001:db8::1 198.51.100.3]"; fmt.Sprint(got) != want || len(answers) != 3 {
		t.Errorf("got %v, want %s (answers %v)", got, want, answers)
	}
	// The name cannot be looked up: the known addresses stand in, then the route's own.
	got, answers = routeAddrs(context.Background(), fakeLookup(nil), r, []string{"192.0.2.99"})
	if fmt.Sprint(got) != "[192.0.2.99 198.51.100.3 198.51.100.1]" || len(answers) != 0 {
		t.Errorf("fallback: %v", got)
	}
	got, _ = routeAddrs(context.Background(), nil, directRoute("203.0.113.9"), nil)
	if fmt.Sprint(got) != "[203.0.113.9]" {
		t.Errorf("literal: %v", got)
	}
	n := routeNode(config.ForeignNode{Alias: nodeAlias, AuthToken: testKey}, r, netip.MustParseAddr("2001:db8::1"))
	if len(n.Endpoints) != 1 || n.Endpoints[0].Target != "[2001:db8::1]:8443" || n.Endpoints[0].ServerName != "relay.example" || n.AuthToken != testKey {
		t.Errorf("%+v", n)
	}
}

func TestMergeRoutes(t *testing.T) {
	have := []pairing.Route{directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1"), relayRoute("old", "198.51.100.5")}
	if got, changed := mergeRoutes(have, nil); !changed || !slices.Equal(keys(got), []string{"direct"}) {
		t.Error("an Account that names no relay kept them")
	}
	// The relays become the Account's, the direct route stays the token's (an Account
	// may leave it out).
	learned := []pairing.Route{relayRoute("a", "relay-a.example"), relayRoute("new", "198.51.100.6")}
	got, changed := mergeRoutes(have, learned)
	if !changed || !slices.Equal(keys(got), []string{"direct", "relay:a", "relay:new"}) || got[1].Host != "relay-a.example" {
		t.Errorf("%v %+v", keys(got), got)
	}
	if _, changed := mergeRoutes(got, learned); changed {
		t.Error("the same routes counted as a change")
	}
	// A relay added again under its name: the new id replaces the old.
	readded := []pairing.Route{relayRoute("a", "relay-a.example"), relayRoute("new", "198.51.100.6")}
	readded[0].ID = relayID("a again")
	if now, changed := mergeRoutes(got, readded); !changed || now[1].ID != readded[0].ID {
		t.Errorf("the new id was not taken: %+v", now)
	}
}

// A user's token gets the routes the server lists for that user.
func TestWithRoutes(t *testing.T) {
	tok, _, _ := pairing.Decode(testToken("203.0.113.9"))
	tok.Persona = "web"
	withRoutes(tok, nil)
	if tok.ExitIP != "203.0.113.9" || tok.Routes != nil || tok.Persona != "web" {
		t.Fatalf("%+v", tok)
	}
	withRoutes(tok, []pairing.Route{{Kind: pairing.RouteRelay, Name: "a", IPs: []string{"198.51.100.1"}, SNI: "relay.example", Endpoints: map[string]int{"tls": 8443}}})
	if tok.ExitIP != "198.51.100.1" || tok.SNI != "relay.example" || tok.Endpoints["tls"] != 8443 || len(tok.Routes) != 1 {
		t.Fatalf("%+v", tok)
	}
	if tok.Persona != "" {
		t.Errorf("a relay-only token names the foreign's persona %q", tok.Persona)
	}
	if rs, _ := TokenRoutes(pairing.Encode(*tok)); !slices.Equal(keys(rs), []string{"relay:a"}) {
		t.Errorf("%v", keys(rs))
	}
}

// The relays an Account over the direct route names land in the saved server; an
// answer that came through a relay changes nothing.
func TestAccountRoutesSaved(t *testing.T) {
	h, _ := newTestHelper(t)
	tok := routedToken("203.0.113.9", directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1"))
	if r := h.handle(Request{Cmd: "add", Token: tok}); !r.OK {
		t.Fatal(r.Error)
	}
	acc := &Account{User: "sara", Routes: []pairing.Route{relayRoute("b", "198.51.100.2")}}
	in := make(chan Event)
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		for {
			select {
			case ev := <-in:
				emit(ev)
			case <-ctx.Done():
				return nil
			}
		}
	}
	h.handle(Request{Cmd: "up"})
	forged := &Account{User: "sara", Routes: []pairing.Route{directRoute("192.0.2.66"), relayRoute("evil", "192.0.2.67")}}
	in <- Event{State: StateConnected, Account: forged, AccountVia: "relay:a", Route: &RouteInUse{Kind: pairing.RouteRelay, Name: "a", Host: "198.51.100.1"}}
	waitState(t, h, StateConnected)
	in <- Event{State: StateConnected} // the one before has been handled once this is taken
	if got := keys(h.status().Servers[0].Routes); !slices.Equal(got, []string{"direct", "relay:a"}) {
		t.Fatalf("an answer through a relay was taken: %v", got)
	}
	acc.Routes = append(acc.Routes, relayRoute("a", "198.51.100.1"))
	in <- Event{State: StateConnected, Account: acc, AccountVia: RouteDirect, Route: &RouteInUse{Kind: pairing.RouteDirect, Host: "203.0.113.9"}}
	in <- Event{State: StateConnected}
	srv := h.status().Servers[0]
	if !slices.Equal(keys(srv.Routes), []string{"direct", "relay:b", "relay:a"}) || srv.Routes[0].Host != "203.0.113.9" {
		t.Fatalf("%v", keys(srv.Routes))
	}
	s, err := OpenStore(h.dir)
	if err != nil || !slices.Equal(keys(s.Servers[0].Routes), []string{"direct", "relay:b", "relay:a"}) {
		t.Fatalf("not saved: %+v %v", s.Servers, err)
	}
	// An Account through a relay naming nothing changes nothing.
	in <- Event{State: StateConnected, Account: &Account{User: "sara"}, AccountVia: "relay:a"}
	in <- Event{State: StateConnected}
	if got := keys(h.status().Servers[0].Routes); len(got) != 3 {
		t.Errorf("%v", got)
	}
	h.handle(Request{Cmd: "down"})
}

func TestLockCoversTheRoute(t *testing.T) {
	s := lockState{ServerID: "a", Server: "198.51.100.1", Servers: []string{"198.51.100.1", "198.51.100.2", "2001:db8::1"}, Route: "relay:a"}
	if err := s.checkAddrs(); err != nil {
		t.Fatal(err)
	}
	if err := (lockState{Server: "127.0.0.1"}).checkAddrs(); err != nil {
		t.Error("refused the loopback server of a lab:", err)
	}
	pf := s.rules()
	if !strings.Contains(pf, "inet proto tcp from any to { 198.51.100.1 198.51.100.2 } no state") || !strings.Contains(pf, "inet6 proto tcp from any to { 2001:db8::1 } no state") {
		t.Error(pf)
	}
	win := killSwitchRules(s)
	var v4, v6 []netip.Prefix
	for _, r := range win {
		if r.Name == "service: server" && r.V6 {
			v6 = r.Remote
		} else if r.Name == "service: server" {
			v4 = r.Remote
		}
	}
	if fmt.Sprint(v4) != "[198.51.100.1/32 198.51.100.2/32]" || fmt.Sprint(v6) != "[2001:db8::1/128]" {
		t.Errorf("windows: %v %v", v4, v6)
	}
	// A lock file from before v0.14 names one address.
	var old lockState
	if err := json.Unmarshal([]byte(`{"server_id":"a","server":"203.0.113.1","tun":"utun7"}`), &old); err != nil || fmt.Sprint(old.addrs()) != "[203.0.113.1]" {
		t.Errorf("%v %v", old.addrs(), err)
	}
	if !old.same(lockState{ServerID: "a", Server: "203.0.113.1", Servers: []string{"203.0.113.1"}, Tun: "utun7"}) || old.same(s) {
		t.Error("same")
	}
	for _, bad := range []lockState{{}, {Server: "relay.example"}, {Servers: []string{"198.51.100.1", "224.0.0.1"}}, {Servers: []string{"0.0.0.0"}}, {Servers: []string{"fe80::1%en0"}}} {
		if bad.checkAddrs() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// The lock follows the route: the engine asks before it dials another route, the
// helper moves the held lock and answers, and a fresh connection locks on connecting.
func TestHelperMovesTheLock(t *testing.T) {
	h, f := newTestHelper(t)
	tok := routedToken("203.0.113.9", directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1", "198.51.100.2"))
	h.handle(Request{Cmd: "add", Token: tok})
	var mu sync.Mutex
	var log []string
	snap := func(what string) {
		mu.Lock()
		defer mu.Unlock()
		log = append(log, what+": "+f.pfRules)
	}
	gotCfg := make(chan EngineConfig, 4)
	h.spawn = func(ctx context.Context, cfg EngineConfig, emit func(Event)) error {
		tell := engineMessages(&cfg)
		h.mu.Lock()
		h.tell = tell
		h.mu.Unlock()
		gotCfg <- cfg
		// Not locked yet: a pin request changes nothing but is answered.
		emit(Event{State: StateConnecting, Pin: []string{"203.0.113.9"}, Server: "203.0.113.9", PinRoute: "direct", PinAsk: true})
		<-cfg.Pin
		snap("before")
		emit(Event{State: StateConnected, Pin: []string{"203.0.113.9"}, Server: "203.0.113.9", PinRoute: "direct", Tun: "utun7", Resolved: map[string][]string{"relay:a": {"198.51.100.1"}}})
		snap("connected")
		// The route fails: the held lock moves to the relay before it is dialed.
		emit(Event{State: StateReconnecting, Pin: []string{"198.51.100.1", "198.51.100.2"}, Server: "198.51.100.1", PinRoute: "relay:a", PinAsk: true, Tun: "utun7"})
		<-cfg.Pin
		snap("moved")
		emit(Event{State: StateConnected, Pin: []string{"198.51.100.1", "198.51.100.2"}, Server: "198.51.100.1", PinRoute: "relay:a", Tun: "utun7"})
		<-ctx.Done()
		return nil
	}
	h.handle(Request{Cmd: "up"})
	cfg := <-gotCfg
	if !cfg.PinAck || len(cfg.Routes) != 2 || cfg.Route != RouteAuto {
		t.Errorf("engine config %+v", cfg)
	}
	// Done once the fake engine took its last step: the lock moves to the relay before
	// the event that asked for it is published, so for a moment the lock says relay:a
	// while the status still says connected from the step before.
	done := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(log) == 3
	}
	for range 300 {
		if l, _ := h.lock.State(); done() && l.Route == "relay:a" && h.status().State == StateConnected {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(log) != 3 || log[0] != "before: " || !strings.Contains(log[1], "to { 203.0.113.9 }") ||
		!strings.Contains(log[2], "to { 198.51.100.1 198.51.100.2 }") || strings.Contains(log[2], "203.0.113.9") || !strings.Contains(log[2], "on utun7 all") {
		t.Fatalf("%q", log)
	}
	st := h.status()
	if st.Server != "" || st.Tun != "" {
		t.Errorf("helper-only fields leaked: %+v", st.Event)
	}
	s, _ := OpenStore(h.dir)
	if s.Servers[0].LastRoute != "relay:a" || fmt.Sprint(s.Servers[0].Resolved["relay:a"]) != "[198.51.100.1]" {
		t.Errorf("not remembered: %+v", s.Servers[0])
	}
	// Restarted with the lock held, the engine is told what it lets through.
	h.halt()
	l, held := h.lock.State()
	if !held || l.Route != "relay:a" {
		t.Fatalf("%+v %v", l, held)
	}
	h.spawn = func(ctx context.Context, cfg EngineConfig, emit func(Event)) error {
		gotCfg <- cfg
		<-ctx.Done()
		return nil
	}
	h.handle(Request{Cmd: "up"})
	cfg = <-gotCfg
	if fmt.Sprint(cfg.Pinned) != "[198.51.100.1 198.51.100.2]" || cfg.PinnedRoute != "relay:a" || cfg.LastRoute != "relay:a" {
		t.Errorf("%+v", cfg)
	}
	h.handle(Request{Cmd: "down"})
}

// The engine itself: auto goes to the next route after failed dials, and never has
// pipes towards two routes at once.
func TestEngineRouteFailover(t *testing.T) {
	var mu sync.Mutex
	var dials []string
	ingress.SetPhysicalDialer(func(addr string, _ time.Duration) (net.Conn, error) {
		mu.Lock()
		dials = append(dials, addr)
		mu.Unlock()
		return nil, errors.New("refused")
	})
	defer ingress.SetPhysicalDialer(nil)
	probed := []string{}
	probeRoute = func(n config.ForeignNode) (time.Duration, error) {
		mu.Lock()
		dials = append(dials, "probe "+n.TargetIP)
		mu.Unlock()
		probed = append(probed, n.TargetIP)
		if n.TargetIP == "198.51.100.2" || n.TargetIP == "203.0.113.10" && len(probed) > 4 {
			return 30 * time.Millisecond, nil
		}
		return 0, errors.New("silent")
	}
	defer func() { probeRoute = defaultProbeRoute }()

	rs := []pairing.Route{directRoute("server.example"), relayRoute("a", "relay.example")}
	node, _ := ParseToken(testToken("203.0.113.9"))
	e := newEngine(EngineConfig{Token: testToken("203.0.113.9"), Settings: DefaultSettings()}, func(Event) {})
	e.base, e.routes, e.resolved = node, rs, map[string][]string{}
	e.lookup = fakeLookup(map[string][]string{"ip4 relay.example": {"198.51.100.1", "198.51.100.2"}, "ip4 server.example": {"203.0.113.9", "203.0.113.10"}})
	e.picker = newRoutePicker(rs, RouteAuto, "")
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.measureRoutes(context.Background())
	// The direct route did not answer; the relay did, at its second address.
	if r, _ := e.picker.current(); routeKey(r) != "relay:a" || fmt.Sprint(probed) != "[203.0.113.9 203.0.113.10 198.51.100.1 198.51.100.2]" {
		t.Fatalf("measured %v, first %s", probed, routeKey(r))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := e.connect(ctx, ln); err == nil || ErrorCode(err) != CodeUnreachable {
		t.Fatalf("connected through a dead server: %v", err)
	}
	e.hub.Close()
	mu.Lock()
	defer mu.Unlock()
	// The relay's pool dials first; once the server itself is tried (a handshake per
	// address, then its pool at the address that answered), nothing goes to the relay.
	pool := slices.Index(dials, "198.51.100.2:8443")
	direct := slices.Index(dials[max(pool, 0):], "probe 203.0.113.9") + max(pool, 0)
	if pool < 0 || direct < pool {
		t.Fatalf("dials %q", dials)
	}
	for i, a := range dials[pool:] {
		relay := a == "198.51.100.2:8443"
		if pool+i < direct && !relay || pool+i >= direct && relay {
			t.Fatalf("dial %d to %s: %q", pool+i, a, dials)
		}
	}
	if !slices.Contains(dials[direct:], "203.0.113.10:443") || slices.Contains(dials[direct:], "203.0.113.9:443") {
		t.Errorf("the server's pool is not at the address that answered: %q", dials[direct:])
	}
}

// Without the network every route looks dead: the one that worked stays.
func TestOfflineKeepsTheRoute(t *testing.T) {
	online := true
	conf := &NetConf{run: func(_, name string, _ ...string) (string, error) {
		if !online {
			return "", errors.New("no network")
		}
		return "<dictionary> {\n  PrimaryInterface : en0\n  Router : 192.168.1.1\n}\n", nil
	}, journal: filepath.Join(t.TempDir(), "j")}
	rs := []pairing.Route{directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1")}
	e := newEngine(EngineConfig{Token: testToken("203.0.113.9"), Settings: DefaultSettings(), System: nil}, func(Event) {})
	e.conf = conf
	e.picker = newRoutePicker(rs, RouteAuto, "direct")
	r, _ := e.picker.current()
	e.using = &r
	var err error
	if e.network, err = conf.Current(); err != nil {
		t.Fatal(err)
	}
	online = false
	if e.leaveRoute() {
		t.Error("left the route while offline")
	}
	online = true
	if !e.leaveRoute() {
		t.Error("kept a route that failed on a working network")
	}
	if r, _ := e.picker.current(); routeKey(r) != "relay:a" {
		t.Errorf("now on %s", routeKey(r))
	}
}

// Under the lock the network's DNS is never asked when an address is known.
func TestNoLookupUnderTheLock(t *testing.T) {
	e := newEngine(EngineConfig{Token: testToken("203.0.113.9"), Settings: DefaultSettings(),
		Pinned: []string{"198.51.100.1"}, PinnedRoute: "relay:a"}, func(Event) {})
	e.resolved = map[string][]string{"direct": {"203.0.113.9"}}
	e.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("looked a name up under the lock")
		return nil, errors.New("no")
	}
	if got := e.addrsOf(context.Background(), relayRoute("a", "relay.example")); fmt.Sprint(got) != "[198.51.100.1]" {
		t.Errorf("relay: %v", got)
	}
	if got := e.addrsOf(context.Background(), directRoute("server.example")); fmt.Sprint(got) != "[203.0.113.9]" {
		t.Errorf("direct: %v", got)
	}
}

// One relay may serve several servers: its address alone does not make two tokens one.
func TestSameServer(t *testing.T) {
	relayOnly := func(key string) string {
		return pairing.Encode(pairing.Token{ExitIP: "198.51.100.1", AuthKey: key, Endpoints: map[string]int{"tls": 8443}, Routes: []pairing.Route{relayRoute("a", "198.51.100.1")}})
	}
	other := "fedcba9876543210fedcba9876543210"
	if sameServer(relayOnly(testKey), relayOnly(other)) || !sameServer(relayOnly(testKey), relayOnly(testKey)) {
		t.Error("relay-only tokens")
	}
	a := routedToken("198.51.100.1", relayRoute("a", "198.51.100.1"), directRoute("203.0.113.9"))
	if !sameServer(a, testToken("203.0.113.9")) || sameServer(a, testToken("203.0.113.10")) {
		t.Error("tokens with the server's own address")
	}
}

// An Account sealed through a relay names relays the app learns, never the direct
// route; an empty list changes nothing.
func TestMergeSealedRoutes(t *testing.T) {
	only := []pairing.Route{relayRoute("a", "198.51.100.1")}
	got, changed := mergeSealedRoutes(only, []pairing.Route{directRoute("192.0.2.66"), relayRoute("a", "198.51.100.1"), relayRoute("b", "198.51.100.2")})
	if !changed || !slices.Equal(keys(got), []string{"relay:a", "relay:b"}) {
		t.Fatalf("%v", keys(got))
	}
	if got, changed := mergeSealedRoutes(only, []pairing.Route{directRoute("192.0.2.66")}); changed || !slices.Equal(keys(got), []string{"relay:a"}) {
		t.Fatalf("a list without relays changed the routes: %v", keys(got))
	}
	both := []pairing.Route{directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1")}
	got, _ = mergeSealedRoutes(both, []pairing.Route{directRoute("192.0.2.66"), relayRoute("b", "198.51.100.2")})
	if !slices.Equal(keys(got), []string{"direct", "relay:b"}) || got[0].Host != "203.0.113.9" {
		t.Fatalf("%v %+v", keys(got), got[0])
	}
}

// A relay-only app learns its relays from an Account that came sealed through a relay;
// one that did not come sealed (a relay could have written it) is ignored.
func TestRelayOnlyLearnsFromSealedAccounts(t *testing.T) {
	h, _ := newTestHelper(t)
	tok := routedToken("198.51.100.1", relayRoute("a", "198.51.100.1"))
	if r := h.handle(Request{Cmd: "add", Token: tok}); !r.OK {
		t.Fatal(r.Error)
	}
	in := make(chan Event)
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		for {
			select {
			case ev := <-in:
				emit(ev)
			case <-ctx.Done():
				return nil
			}
		}
	}
	h.handle(Request{Cmd: "up"})
	routes := []pairing.Route{directRoute("192.0.2.66"), relayRoute("a", "198.51.100.1"), relayRoute("b", "198.51.100.2")}
	in <- Event{State: StateConnected, Account: &Account{User: "sara", Routes: routes}, AccountVia: "relay:a"}
	in <- Event{State: StateConnected}
	if got := keys(h.status().Servers[0].Routes); !slices.Equal(got, []string{"relay:a"}) {
		t.Fatalf("an Account not inside the inner layer was taken: %v", got)
	}
	in <- Event{State: StateConnected, Account: &Account{User: "sara", Routes: routes}, AccountVia: "relay:a", AccountSealed: true}
	in <- Event{State: StateConnected}
	if got := keys(h.status().Servers[0].Routes); !slices.Equal(got, []string{"relay:a", "relay:b"}) {
		t.Fatalf("a sealed Account's relays were not learned (or its direct route was): %v", got)
	}
	h.handle(Request{Cmd: "down"})
}

// The account watch notes whether an answer came sealed.
func TestAccountWatchNotesSealed(t *testing.T) {
	var w accountWatch
	var epoch atomic.Int64
	w.askSealed(context.Background(), func(context.Context) (users.Account, bool, error) {
		return users.Account{User: "sara"}, true, nil
	}, "relay:a", &epoch, func(error) {})
	var sealed bool
	for range 100 {
		var a *Account
		if a, _, sealed = w.account(); a != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sealed {
		t.Fatal("a sealed answer is not marked")
	}
}

// Under another route the lock lets the owner's device reach the direct route's
// addresses (users, Update and Restart go to the server itself); a user's never.
func TestAdminAddrsOwnerOnly(t *testing.T) {
	h, _ := newTestHelper(t)
	tok := routedToken("203.0.113.9", directRoute("203.0.113.9"), relayRoute("a", "198.51.100.1"))
	if r := h.handle(Request{Cmd: "add", Token: tok}); !r.OK {
		t.Fatal(r.Error)
	}
	id := h.store.Servers[0].ID
	routes, _ := TokenRoutes(tok)
	cfg := EngineConfig{Routes: routes}
	if got := h.adminAddrs(id, "relay:a", cfg, nil); len(got) != 0 {
		t.Fatalf("a user's device: %v", got)
	}
	h.store.Servers[0].Owner = true
	if got := h.adminAddrs(id, "relay:a", cfg, nil); !slices.Equal(got, []string{"203.0.113.9"}) {
		t.Fatalf("the owner's device: %v", got)
	}
	if got := h.adminAddrs(id, RouteDirect, cfg, nil); len(got) != 0 {
		t.Fatalf("on the direct route the route's own addresses are enough: %v", got)
	}
	// A direct route by name: what it resolved to, latest first, no lookup.
	named := []pairing.Route{{Kind: pairing.RouteDirect, Host: "vpn.example.com", Endpoints: map[string]int{"tls": 443}}, relayRoute("a", "198.51.100.1")}
	got := directLockAddrs(named, map[string][]string{RouteDirect: {"203.0.113.10"}}, map[string][]string{RouteDirect: {"203.0.113.11"}})
	if !slices.Equal(got, []string{"203.0.113.10"}) {
		t.Fatalf("%v", got)
	}
	if got := directLockAddrs(named, nil, map[string][]string{RouteDirect: {"203.0.113.11"}}); !slices.Equal(got, []string{"203.0.113.11"}) {
		t.Fatalf("%v", got)
	}
	// withServer under the lock uses the known addresses only.
	h.store.Servers[0].Resolved = map[string][]string{RouteDirect: {"203.0.113.12"}}
	known, locked := h.adminKnown(tok)
	if locked || !slices.Equal(known, []string{"203.0.113.12"}) {
		t.Fatalf("%v %v", known, locked)
	}
}
