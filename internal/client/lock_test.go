package client

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// pf imitates pfctl closely enough to see what would be in force.
func (f *fakeMac) pf(stdin, args string) string {
	switch {
	case args == "-s rules":
		return "scrub-anchor \"com.apple/*\" all fragment reassemble\nanchor \"com.apple/*\" all\n"
	case args == "-s info" && f.pfToken != "":
		return "Status: Enabled for 0 days\n"
	case args == "-s info":
		return "Status: Disabled\n"
	case args == "-s References":
		return "PID Name TOKEN\n1 pfctl " + f.pfToken + "\n"
	case args == "-E":
		f.pfToken = "4242"
		return "No ALTQ support in kernel\npf enabled\nToken : 4242\n"
	case args == "-X 4242":
		f.pfToken = ""
	case strings.HasSuffix(args, "-f -"):
		f.pfRules = stdin
	case strings.HasSuffix(args, "-F rules"):
		f.pfRules = ""
	case strings.HasSuffix(args, "-s rules"):
		return f.pfRules
	}
	return ""
}

func TestLock(t *testing.T) {
	f := &fakeMac{}
	l := NewLock(t.TempDir())
	l.run = f.run
	if err := l.Open(); err != nil || len(f.calls) != 0 {
		t.Fatal("opening without a lock did something", err, f.calls)
	}
	if err := l.Close(lockState{ServerID: "a", Server: "server.example", Tun: "utun7", Direct: false}); err == nil {
		t.Fatal("locked to a host name")
	}
	if err := l.Close(lockState{ServerID: "a", Server: "203.0.113.1", Tun: "utun7", Direct: false}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.pfRules, "on utun7 all") {
		t.Error("what enters the tunnel is blocked", f.pfRules)
	}
	if err := l.Close(lockState{ServerID: "a", Server: "203.0.113.1", Tun: "en0"}); err == nil {
		t.Error("opened the physical interface")
	}
	if !strings.Contains(f.pfRules, "to { 203.0.113.1 } ") || strings.Contains(f.pfRules, "group 61953") {
		t.Error(f.pfRules)
	}
	if err := l.Close(lockState{ServerID: "b", Server: "203.0.113.2", Tun: "utun7", Direct: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.pfRules, "203.0.113.1 ") || !strings.Contains(f.pfRules, "group 61953") {
		t.Error(f.pfRules)
	}
	f.pfRules, f.pfToken = "", "" // a reboot
	if s, held := l.State(); !held || s.ServerID != "b" {
		t.Error("the lock was forgotten")
	}
	if err := l.Close(lockState{ServerID: "b", Server: "203.0.113.2", Tun: "utun7", Direct: true}); err != nil || f.pfRules == "" || f.pfToken == "" {
		t.Error("not restored after a reboot", err)
	}
	f.fail = "-F rules"
	if err := l.Open(); err == nil {
		t.Error("a failed release was not reported")
	}
	if _, held := l.State(); !held {
		t.Error("a failed release was forgotten")
	}
	f.fail = ""
	if err := l.Open(); err != nil || f.pfRules != "" || f.pfToken != "" {
		t.Error("not released", err)
	}
	f.fail = "-E"
	if err := l.Close(lockState{ServerID: "a", Server: "203.0.113.1", Tun: "utun7", Direct: false}); err == nil || f.pfRules != "" {
		t.Error("a half-made lock was left behind", err)
	}
}

func TestHelperHoldsTheLock(t *testing.T) {
	h, f := newTestHelper(t)
	h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	crash := make(chan struct{})
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		emit(Event{State: StateConnected, Server: "203.0.113.1", Tun: "utun7"})
		select {
		case <-ctx.Done():
			return nil
		case <-crash:
			return errors.New("crashed")
		}
	}
	h.handle(Request{Cmd: "up"})
	if st := waitState(t, h, StateConnected); !st.Locked || st.Server != "" || st.Tun != "" || !strings.Contains(f.pfRules, "on utun7 all") {
		t.Fatalf("%+v", st)
	}
	crash <- struct{}{}
	if !h.status().Locked || f.pfRules == "" {
		t.Error("the lock opened when the engine crashed")
	}
	// The service dies and a new one starts on the same state.
	h.halt()
	h2, err := NewHelper(h.dir, h.logs, "")
	if err != nil {
		t.Fatal(err)
	}
	h2.conf, h2.lock, h2.spawn = h.conf, h.lock, h.spawn
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := Listen(t.TempDir() + "/s")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- h2.Run(ctx, ln) }()
	if st := waitState(t, h2, StateConnected); !st.Locked {
		t.Error("the restarted service dropped the lock")
	}
	s := h2.status().Settings
	s.KillSwitch = false
	h2.handle(Request{Cmd: "settings", Settings: &s})
	if st := waitState(t, h2, StateConnected); st.Locked || f.pfRules != "" {
		t.Error("switched off, but still locked")
	}
	s.KillSwitch = true
	h2.handle(Request{Cmd: "settings", Settings: &s})
	waitState(t, h2, StateConnected)
	h2.handle(Request{Cmd: "down"})
	if h2.status().Locked || f.pfRules != "" {
		t.Error("disconnecting left the network blocked")
	}
	cancel()
	<-done
	if _, err := os.Stat(h.lock.(*Lock).file); !os.IsNotExist(err) {
		t.Error("lock file left", err)
	}
}

// Settings saved by a version without the kill switch get it switched on.
func TestUpgradeTurnsTheLockOn(t *testing.T) {
	dir := t.TempDir()
	old := `{"owner_uid":501,"active":"","servers":[],"settings":{"mode":"system","bypass_iran":true,"direct":[],"block_quic":false,"auto_connect":false,"socks_port":10808,"max_pipes":12}}`
	if err := os.WriteFile(dir+"/state.json", []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir)
	if err != nil || !s.Settings.KillSwitch || !s.Settings.BypassIran || s.Settings.MaxPipes != 12 {
		t.Errorf("%+v %v", s, err)
	}
}

// An orderly stop (shutdown, update, removal) must not leave the network blocked.
func TestOrderlyStopOpensTheLock(t *testing.T) {
	h, f := newTestHelper(t)
	h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		emit(Event{State: StateConnected, Server: "203.0.113.1", Tun: "utun7"})
		<-ctx.Done()
		return nil
	}
	ln, err := Listen(t.TempDir() + "/s")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- h.Run(ctx, ln) }()
	h.handle(Request{Cmd: "up"})
	waitState(t, h, StateConnected)
	cancel()
	<-done
	if _, held := h.lock.State(); held || f.pfRules != "" {
		t.Error("still locked after an orderly stop")
	}
}

func TestReconnectsAreCounted(t *testing.T) {
	h, _ := newTestHelper(t)
	for _, s := range []string{StateConnecting, StateConnected, StateConnected, StateReconnecting, StateReconnecting, StateConnected, StateConnecting, StateConnected} {
		h.publish(Event{State: s})
	}
	if st := h.status(); st.Reconnects != 2 || st.LastDrop == 0 {
		t.Errorf("%+v", st)
	}
}

// A kill switch that cannot be put on ends the connection with a clear error: the tunnel
// never runs without it, and nothing is retried behind the user's back.
func TestKillSwitchFailsClosed(t *testing.T) {
	h, f := newTestHelper(t)
	h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	f.fail = "-E" // the firewall cannot be switched on
	runs := 0
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		runs++
		emit(Event{State: StateConnected, Server: "203.0.113.1", Tun: "utun7"})
		<-ctx.Done()
		return nil
	}
	h.handle(Request{Cmd: "up"})
	st := waitState(t, h, StateError)
	if st.Code != CodeKillSwitch || st.Locked || runs != 1 {
		t.Fatalf("%+v runs=%d", st, runs)
	}
	h.handle(Request{Cmd: "down"})
}

// A lock that cannot move to another route stays where it was, so the network stays
// blocked (fail closed), and the connection ends with the reason.
func TestKillSwitchMoveFailsClosed(t *testing.T) {
	h, f := newTestHelper(t)
	h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	move := make(chan struct{})
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		emit(Event{State: StateConnected, Server: "203.0.113.1", Pin: []string{"203.0.113.1"}, PinRoute: "direct", Tun: "utun7"})
		select {
		case <-ctx.Done():
			return nil
		case <-move:
		}
		emit(Event{State: StateConnecting, Server: "198.51.100.7", Pin: []string{"198.51.100.7"}, PinRoute: "relay:r1", PinAsk: true, Tun: "utun7"})
		<-ctx.Done()
		return nil
	}
	h.handle(Request{Cmd: "up"})
	if st := waitState(t, h, StateConnected); !st.Locked {
		t.Fatalf("%+v", st)
	}
	f.fail = "-f -" // the new rules are refused
	move <- struct{}{}
	st := waitState(t, h, StateError)
	if st.Code != CodeKillSwitch || !st.Locked {
		t.Fatalf("%+v", st)
	}
	if !strings.Contains(f.pfRules, "203.0.113.1") || strings.Contains(f.pfRules, "198.51.100.7") || f.pfToken == "" {
		t.Errorf("the old lock did not stay in force: %q", f.pfRules)
	}
	if s, _ := h.lock.State(); s.Route != "direct" {
		t.Errorf("the lock file names %q", s.Route)
	}
	f.fail = ""
	h.handle(Request{Cmd: "down"})
	if h.status().Locked || f.pfRules != "" {
		t.Error("disconnecting left the network blocked")
	}
}

// The admin addresses are checked like the route's and allowed besides them.
func TestLockAdminChecked(t *testing.T) {
	s := lockState{ServerID: "a", Server: "198.51.100.1", Servers: []string{"198.51.100.1"}, Admin: []string{"203.0.113.9"}}
	if err := s.checkAddrs(); err != nil {
		t.Fatal(err)
	}
	if got := addrStrings(s.allowed()); strings.Join(got, ",") != "198.51.100.1,203.0.113.9" {
		t.Fatalf("%v", got)
	}
	if got := addrStrings(s.addrs()); strings.Join(got, ",") != "198.51.100.1" {
		t.Fatalf("the route's own addresses changed: %v", got)
	}
	s.Admin = []string{"0.0.0.0"}
	if s.checkAddrs() == nil {
		t.Fatal("an unusable admin address was taken")
	}
}

// On macOS the direct route's addresses kept for the owner's server changes (Admin) are
// let out only for the service's own connections (root, as the helper runs), not for
// every app; the route in use stays as it was. An Admin address that is also the
// route's is not repeated.
func TestPFAdminRuleScoped(t *testing.T) {
	s := lockState{ServerID: "a", Server: "198.51.100.1", Servers: []string{"198.51.100.1", "2001:db8::1"},
		Admin: []string{"203.0.113.9", "198.51.100.1", "2001:db8::9"}, Tun: "utun7"}
	r := s.rules()
	for _, want := range []string{
		"pass out quick inet proto tcp from any to { 198.51.100.1 } no state\n",
		"pass out quick inet6 proto tcp from any to { 2001:db8::1 } no state\n",
		"pass out quick inet proto tcp from any to { 203.0.113.9 } user 0 no state\n",
		"pass out quick inet6 proto tcp from any to { 2001:db8::9 } user 0 no state\n",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in\n%s", want, r)
		}
	}
	if strings.Count(r, "203.0.113.9") != 1 || strings.Count(r, "198.51.100.1") != 1 {
		t.Errorf("an address in two rules:\n%s", r)
	}
	if strings.Index(r, "user 0") > strings.Index(r, "block return out quick all") {
		t.Error("the admin rule comes after the final block")
	}
	s.Admin = nil
	if strings.Contains(s.rules(), "user 0") {
		t.Error("an admin rule without admin addresses")
	}
}
