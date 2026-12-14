package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	M "github.com/xjasonlyu/tun2socks/v2/metadata"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

const testKey = "0123456789abcdef0123456789abcdef"

func testToken(ip string) string {
	return pairing.Encode(pairing.Token{ExitIP: ip, AuthKey: testKey, SNI: "sni.example", Endpoints: map[string]int{"ssh": 22, "tls": 443}})
}

func TestParseToken(t *testing.T) {
	tok := testToken("203.0.113.9")
	n, err := ParseToken(" " + tok[:20] + "\n" + tok[20:] + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if n.TargetIP != "203.0.113.9" || len(n.Endpoints) != 2 || n.Endpoints[0].ServerName != "" || n.Endpoints[1].ServerName != "sni.example" {
		t.Fatalf("unexpected node %+v", n)
	}
	for name, bad := range map[string]string{"empty": " ", "garbage": "%%%", "legacy": testKey, "truncated": tok[:30], "huge": strings.Repeat("a", maxTokenSize+1)} {
		if _, err := ParseToken(bad); err == nil {
			t.Errorf("%s token accepted", name)
		} else if strings.Contains(err.Error(), bad) && bad != " " {
			t.Errorf("%s: the error repeats the token", name)
		}
	}
}

func TestIPSetBoundaries(t *testing.T) {
	s := NewIPSet([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/24"), netip.MustParsePrefix("10.0.1.0/24"), netip.MustParsePrefix("255.255.255.0/24"), netip.MustParsePrefix("2001:db8::/32")})
	for a, want := range map[string]bool{"9.255.255.255": false, "10.0.0.0": true, "10.0.1.255": true, "10.0.2.0": false, "255.255.255.255": true, "::ffff:10.0.0.1": true, "2001:db8::1": false} {
		if got := s.Contains(netip.MustParseAddr(a)); got != want {
			t.Errorf("%s: got %v", a, got)
		}
	}
	if len(s.ranges) != 2 {
		t.Errorf("adjacent ranges not merged: %v", s.ranges)
	}
	if (*IPSet)(nil).Contains(netip.MustParseAddr("1.1.1.1")) {
		t.Error("nil set matched")
	}
}

func TestIranList(t *testing.T) {
	iran := EmbeddedIran()
	if !iran.Contains(netip.MustParseAddr("2.144.0.1")) || iran.Contains(netip.MustParseAddr("1.1.1.1")) {
		t.Error("embedded list is wrong")
	}
	for name, text := range map[string]string{"empty": "", "short": "2.144.0.0/14\n", "html": "<html>", "everything": "0.0.0.0/0\n"} {
		if _, err := ParseIranList(text); err == nil {
			t.Errorf("%s list accepted", name)
		}
	}
}

func TestDirectEntries(t *testing.T) {
	for in, want := range map[string]string{"*.Example.com": "example.com", ".bank.ir.": "bank.ir", "1.2.3.4": "1.2.3.4/32", "10.1.2.3/8": "10.0.0.0/8"} {
		p, d, err := ParseDirectEntry(in)
		got := d
		if d == "" {
			got = p.String()
		}
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "a b", "http://x.com/", "::1", "2001:db8::/32", "x;reboot", "a..b"} {
		if _, _, err := ParseDirectEntry(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// --- DNS ---

func query(name string, typ dnsmessage.Type, id uint16) []byte {
	b, _ := (&dnsmessage.Message{Header: dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET}}}).Pack()
	return b
}

// fakeDNS serves every A query with ip and counts the queries.
func fakeDNS(ip string, n *int, mu *sync.Mutex) dialFunc {
	return func(_ context.Context, network, _ string) (net.Conn, error) {
		if ip == "" {
			return nil, errors.New("down")
		}
		here, there := net.Pipe()
		go func() {
			defer there.Close()
			var q []byte
			if network == "udp" {
				buf := make([]byte, 1500)
				k, _ := there.Read(buf)
				q = buf[:k]
			} else {
				q, _ = readFramed(there)
			}
			mu.Lock()
			*n++
			mu.Unlock()
			var m dnsmessage.Message
			if m.Unpack(q) != nil {
				return
			}
			m.Response = true
			m.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
				Body: &dnsmessage.AResource{A: netip.MustParseAddr(ip).As4()}}}
			out, _ := m.Pack()
			if network == "udp" {
				_, _ = there.Write(out)
			} else {
				_ = writeFramed(there, out)
			}
		}()
		return here, nil
	}
}

func TestResolverRouting(t *testing.T) {
	const iranIP, foreignIP, forged = "2.144.0.7", "93.184.216.34", "10.10.34.36"
	cases := []struct {
		name, local, want string
		bypass            bool
		direct            []string
	}{
		{"example.com.", iranIP, foreignIP, true, nil},
		{"site.ir.", iranIP, iranIP, true, nil},
		{"site.ir.", iranIP, foreignIP, false, nil},
		{"blocked.ir.", forged, foreignIP, true, nil},
		{"offline.ir.", "", foreignIP, true, nil},
		{"www.mybank.com.", "198.51.100.4", "198.51.100.4", false, []string{"mybank.com"}},
		{"notmybank.com.", "198.51.100.4", foreignIP, false, []string{"mybank.com"}},
	}
	for _, c := range cases {
		rules, err := NewRules(c.bypass, EmbeddedIran(), c.direct)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		var mu sync.Mutex
		r := NewResolver(rules, fakeDNS(foreignIP, &n, &mu), fakeDNS(c.local, &n, &mu))
		r.SetLocalDNS([]string{"192.0.2.53"})
		msg, err := r.Resolve(context.Background(), query(c.name, dnsmessage.TypeA, 7))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := answers(msg)
		if len(got) != 1 || got[0].String() != c.want {
			t.Errorf("%s (bypass=%v): got %v, want %s", c.name, c.bypass, got, c.want)
		}
		if direct := rules.DirectIP(netip.MustParseAddr(c.want)); direct != (c.want != foreignIP) {
			t.Errorf("%s: %s direct=%v", c.name, c.want, direct)
		}
	}
}

func TestResolverAAAACacheAndFailure(t *testing.T) {
	rules, _ := NewRules(false, nil, nil)
	var n int
	var mu sync.Mutex
	r := NewResolver(rules, fakeDNS("192.0.2.1", &n, &mu), fakeDNS("", &n, &mu))
	msg, err := r.Resolve(context.Background(), query("a.com.", dnsmessage.TypeAAAA, 9))
	var m dnsmessage.Message
	if err != nil || m.Unpack(msg) != nil || m.ID != 9 || len(m.Answers) != 0 || m.RCode != dnsmessage.RCodeSuccess || n != 0 {
		t.Fatalf("AAAA: %+v %v queries=%d", m, err, n)
	}
	for id := uint16(1); id <= 3; id++ {
		msg, _ := r.Resolve(context.Background(), query("a.com.", dnsmessage.TypeA, id))
		if m.Unpack(msg) != nil || m.ID != id {
			t.Fatalf("id %d came back as %d", id, m.ID)
		}
	}
	if n != 1 {
		t.Errorf("cache missed: %d upstream queries", n)
	}
	down := NewResolver(rules, fakeDNS("", &n, &mu), fakeDNS("", &n, &mu))
	msg, _ = down.Resolve(context.Background(), query("a.com.", dnsmessage.TypeA, 1))
	if m.Unpack(msg) != nil || m.RCode != dnsmessage.RCodeServerFailure {
		t.Errorf("want SERVFAIL, got %v", m.RCode)
	}
	if _, err := r.Resolve(context.Background(), []byte{1, 2, 3}); err == nil {
		t.Error("garbage accepted")
	}
}

func TestSplitProxyInterceptsDNS(t *testing.T) {
	rules, _ := NewRules(false, nil, nil)
	var n int
	var mu sync.Mutex
	s := &splitProxy{rules: rules, dns: NewResolver(rules, fakeDNS("192.0.2.1", &n, &mu), nil), physical: &Physical{}, blockQUIC: true}
	md := &M.Metadata{Network: M.UDP, DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53}
	pc, err := s.DialUDP(md)
	if err != nil {
		t.Fatal(err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _ = pc.WriteTo(query("a.com.", dnsmessage.TypeA, 5), md.UDPAddr())
	buf := make([]byte, 1500)
	k, from, err := pc.ReadFrom(buf)
	if err != nil || from.String() != "8.8.8.8:53" { // the caller drops replies from elsewhere
		t.Fatalf("from %v: %v", from, err)
	}
	if a, _ := answers(buf[:k]); len(a) != 1 {
		t.Fatal("no answer")
	}
	_ = pc.SetReadDeadline(time.Now())
	var ne net.Error
	if _, _, err := pc.ReadFrom(buf); !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("want a timeout, got %v", err)
	}
	pc.Close()

	c, err := s.DialContext(context.Background(), &M.Metadata{Network: M.TCP, DstIP: netip.MustParseAddr("8.8.8.8"), DstPort: 53})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = writeFramed(c, query("a.com.", dnsmessage.TypeA, 6))
	if m, err := readFramed(c); err != nil || len(m) < 12 {
		t.Fatalf("DNS over TCP: %v", err)
	}
	for _, d := range []string{"[2606:4700::1]:443", "1.1.1.1:443", "198.18.0.2:80"} {
		ap := netip.MustParseAddrPort(d)
		if _, err := s.DialUDP(&M.Metadata{Network: M.UDP, DstIP: ap.Addr(), DstPort: ap.Port()}); !errors.Is(err, errBlocked) {
			t.Errorf("%s not blocked: %v", d, err)
		}
	}
}

// --- network settings ---

// fakeMac records commands and answers like macOS.
type fakeMac struct {
	pfRules, pfToken string
	calls            []string
	fail             string // a command containing this fails
	iface            string
}

func (f *fakeMac) run(stdin, name string, args ...string) (string, error) {
	line := filepath.Base(name) + " " + strings.Join(args, " ")
	if stdin != "" {
		line += " < " + strings.ReplaceAll(strings.TrimSpace(stdin), "\n", "; ")
	}
	f.calls = append(f.calls, line)
	switch {
	case f.fail != "" && strings.Contains(line, f.fail):
		return "", errors.New("refused")
	case name == pfctl:
		return f.pf(stdin, strings.Join(args, " ")), nil
	case strings.Contains(line, "get 1.1.1.1"):
		return "  interface: " + f.iface + "\n", nil
	case strings.Contains(line, "-listallnetworkservices"):
		return "An asterisk (*) denotes that a network service is disabled.\nWi-Fi\n*Old\nUSB 10/100 LAN\n", nil
	case strings.Contains(line, "-getsocksfirewallproxy Wi-Fi"):
		return "Enabled: Yes\nServer: 10.0.0.5\nPort: 1080\nAuthenticated Proxy Enabled: 0\n", nil
	case strings.Contains(line, "-getsocksfirewallproxy"):
		return "Enabled: No\nServer: \nPort: 0\nAuthenticated Proxy Enabled: 0\n", nil
	case strings.Contains(line, "-getproxybypassdomains Wi-Fi"):
		return "*.local\n169.254/16\n", nil
	case strings.Contains(line, "-getproxybypassdomains"):
		return "There aren't any bypass domains set on USB 10/100 LAN.\n", nil
	}
	return "", nil
}

func (f *fakeMac) has(s string) bool {
	for _, c := range f.calls {
		if strings.Contains(c, s) {
			return true
		}
	}
	return false
}

func TestTunnelSettingsAndRepair(t *testing.T) {
	dir := t.TempDir()
	f := &fakeMac{iface: "utun9"}
	c := &NetConf{run: f.run, journal: filepath.Join(dir, "j")}
	if err := c.Repair(); err != nil || len(f.calls) != 0 {
		t.Fatalf("repair with nothing to do: %v %v", err, f.calls)
	}
	for range 2 { // called again after a network change
		if err := c.EnableTunnel("utun9"); err != nil {
			t.Fatal(err)
		}
	}
	if f.has("default") || f.has(" 0.0.0.0/") || !f.has("1.0.0.0/8") || !f.has("128.0.0.0/1") || !f.has("2000::/3 ::1 -reject") || !f.has("set "+dnsKey) {
		t.Errorf("wrong commands: %q", f.calls)
	}
	f.calls = nil
	f.fail = "remove"
	if c.Repair() == nil {
		t.Fatal("failure not reported")
	}
	f.fail = "" // the journal survived the failure, so the next try still works
	if err := c.Repair(); err != nil || !f.has("remove "+dnsKey) || !f.has("delete -inet6") {
		t.Fatalf("%v %q", err, f.calls)
	}
	if _, err := os.Stat(c.journal); !os.IsNotExist(err) {
		t.Error("journal left behind")
	}
	_ = os.WriteFile(c.journal, []byte(`{"dns":tr`), 0o600)
	f.calls = nil
	if err := c.Repair(); err != nil || !f.has("remove "+dnsKey) {
		t.Errorf("half-written journal: %v %q", err, f.calls)
	}
}

func TestTunnelRoutesCoverEverything(t *testing.T) {
	var ps []netip.Prefix
	for _, r := range tunRoutes {
		ps = append(ps, netip.MustParsePrefix(r))
	}
	set := NewIPSet(ps)
	if len(set.ranges) != 1 || set.Size() != 1<<32-1<<24 || set.Contains(netip.MustParseAddr("0.0.0.0")) {
		t.Errorf("gap or overlap with 0.0.0.0/8: %v", set.ranges)
	}
}

func TestTunnelRoutesMustTakeEffect(t *testing.T) {
	f := &fakeMac{iface: "en0"}
	c := &NetConf{run: f.run, journal: filepath.Join(t.TempDir(), "j")}
	if c.EnableTunnel("utun9") == nil {
		t.Error("routes that do not apply were accepted")
	}
	if f.has("set " + dnsKey) {
		t.Error("DNS changed although the routes failed")
	}
}

func TestProxySettingsRestored(t *testing.T) {
	f := &fakeMac{}
	c := &NetConf{run: f.run, journal: filepath.Join(t.TempDir(), "j")}
	if err := c.EnableProxy("127.0.0.1:10808", []string{"*.ir"}); err != nil {
		t.Fatal(err)
	}
	if !f.has("-setsocksfirewallproxy USB 10/100 LAN 127.0.0.1 10808") || f.has("Old") || !f.has("-setproxybypassdomains Wi-Fi *.local 169.254/16 *.ir") {
		t.Errorf("wrong commands: %q", f.calls)
	}
	f.calls = nil
	if err := c.Repair(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"-setsocksfirewallproxy Wi-Fi 10.0.0.5 1080", "-setsocksfirewallproxystate Wi-Fi on", "-setproxybypassdomains Wi-Fi *.local 169.254/16",
		"-setsocksfirewallproxystate USB 10/100 LAN off", "-setproxybypassdomains USB 10/100 LAN Empty",
	} {
		if !f.has(want) {
			t.Errorf("missing %q in %q", want, f.calls)
		}
	}
}

func TestParseGlobal(t *testing.T) {
	n := parseGlobal(`<dictionary> {
  PrimaryInterface : en0
  PrimaryService : 8044F2DB
  Router : 192.168.1.1
}
<dictionary> {
  DomainName : lan
  ServerAddresses : <array> {
    0 : 192.168.1.1
    1 : 198.18.0.2
    2 : fe80::1
  }
}
`)
	if n.Interface != "en0" || n.Router != "192.168.1.1" || !reflect.DeepEqual(n.DNS, []string{"192.168.1.1", "fe80::1"}) || n.Virtual() {
		t.Errorf("%+v", n)
	}
	if !(Network{Interface: "utun3"}).Virtual() || parseGlobal("  No such key\n").Interface != "" {
		t.Error("virtual or offline misdetected")
	}
}

func TestWakeClock(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := wakeClock{t0}
	if w.slept(t0.Add(time.Second)) || !w.slept(t0.Add(time.Hour)) || w.slept(t0.Add(time.Hour+time.Second)) || w.slept(t0) {
		t.Error("wrong wake detection")
	}
}

// --- store and helper ---

func TestStore(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.Add("", testToken("203.0.113.1"))
	b, _ := s.Add("second", testToken("203.0.113.2"))
	again, _ := s.Add("renamed", testToken("203.0.113.1"))
	if a.Name != "203.0.113.1" || again.ID != a.ID || len(s.Servers) != 2 || s.Active != a.ID {
		t.Fatalf("%+v", s)
	}
	if !s.Use(b.ID) || s.Use("nope") || !s.Remove(b.ID) || s.Active != a.ID {
		t.Fatal("use/remove")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "state.json")); fi.Mode().Perm() != 0o600 {
		t.Errorf("state is readable by others: %v", fi.Mode())
	}
	if r, err := OpenStore(dir); err != nil || len(r.Servers) != 1 || r.Servers[0].Name != "renamed" {
		t.Fatalf("%+v %v", r, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte("{"), 0o600)
	if _, err := OpenStore(dir); err == nil {
		t.Error("damaged state accepted")
	}
}

func newTestHelper(t *testing.T) (*Helper, *fakeMac) {
	dir := t.TempDir()
	h, err := NewHelper(dir, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMac{}
	h.conf = &NetConf{run: f.run, journal: filepath.Join(dir, "network-journal.json")}
	h.lock = &Lock{run: f.run, file: filepath.Join(dir, "lock.json")}
	h.store.OwnerUID = os.Getuid()
	retryDelays = []time.Duration{time.Millisecond}
	return h, f
}

func waitState(t *testing.T, h *Helper, want string) Status {
	t.Helper()
	for range 300 {
		if st := h.status(); st.State == want {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("state is %q, want %q", h.status().State, want)
	return Status{}
}

func TestHelperLifecycle(t *testing.T) {
	h, _ := newTestHelper(t)
	var mu sync.Mutex
	runs, live := 0, 0
	h.spawn = func(ctx context.Context, cfg EngineConfig, emit func(Event)) error {
		mu.Lock()
		runs++
		live++
		if live > 1 {
			t.Error("two engines at once")
		}
		n := runs
		mu.Unlock()
		defer func() { mu.Lock(); live--; mu.Unlock() }()
		emit(Event{State: StateConnecting})
		if n == 1 {
			return coded(CodeUnreachable, errors.New("no answer"))
		}
		emit(Event{State: StateConnected, ExitIP: "203.0.113.1"})
		<-ctx.Done()
		return nil
	}
	if r := h.handle(Request{Cmd: "up"}); r.OK {
		t.Fatal("connected without a server")
	}
	r := h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	if !r.OK {
		t.Fatal(r.Error)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), testKey) || strings.Contains(string(b), testToken("203.0.113.1")) {
		t.Error("the answer leaks the token")
	}
	h.handle(Request{Cmd: "up"})
	h.handle(Request{Cmd: "up"}) // a double click
	if st := waitState(t, h, StateConnected); st.Since == 0 || st.Error != "" {
		t.Errorf("%+v", st)
	}
	s := h.status().Settings
	s.AutoConnect = true
	h.handle(Request{Cmd: "settings", Settings: &s})
	if mu.Lock(); runs != 2 {
		t.Errorf("auto-connect restarted the connection (%d runs)", runs)
	}
	mu.Unlock()
	s.Mode = ModeProxy
	h.handle(Request{Cmd: "settings", Settings: &s})
	waitState(t, h, StateConnected)
	if mu.Lock(); runs != 3 {
		t.Errorf("mode change did not restart (%d runs)", runs)
	}
	mu.Unlock()
	s.SocksPort = 80
	if h.handle(Request{Cmd: "settings", Settings: &s}).OK {
		t.Error("invalid settings accepted")
	}
	h.handle(Request{Cmd: "down"})
	if st := h.status(); st.State != StateDisconnected || st.Since != 0 {
		t.Errorf("%+v", st)
	}
	if h.handle(Request{Cmd: "rm -rf"}).OK {
		t.Error("unknown command accepted")
	}
}

func TestHelperStopsOnFatalErrorAndRepairsAfterCrash(t *testing.T) {
	h, f := newTestHelper(t)
	h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	h.spawn = func(context.Context, EngineConfig, func(Event)) error {
		_ = h.conf.(*NetConf).writeJournal(journal{DNS: true}) // what a killed engine leaves
		return coded(CodeOtherVPN, errors.New("another VPN"))
	}
	h.handle(Request{Cmd: "up"})
	if st := waitState(t, h, StateError); st.Code != CodeOtherVPN {
		t.Errorf("%+v", st)
	}
	if !f.has("remove " + dnsKey) {
		t.Error("network not repaired after the engine died")
	}
	h.spawn = func(ctx context.Context, _ EngineConfig, emit func(Event)) error {
		emit(Event{State: StateConnected})
		<-ctx.Done()
		return nil
	}
	h.handle(Request{Cmd: "up"}) // the user closed the other VPN and tries again
	waitState(t, h, StateConnected)
	h.handle(Request{Cmd: "down"})
}

func TestHelperSocket(t *testing.T) {
	h, _ := newTestHelper(t)
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- h.Run(ctx, ln) }()
	if r, err := Call(sock, Request{Cmd: "status"}); err != nil || !r.OK || r.Status.Version != Version {
		t.Fatalf("%+v %v", r, err)
	}
	c, _ := net.Dial("unix", sock)
	fmt.Fprint(c, "{bad")
	_ = c.(*net.UnixConn).CloseWrite()
	var r Response
	if err := json.NewDecoder(c).Decode(&r); err != nil || r.OK {
		t.Errorf("%+v %v", r, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if os.Getuid() == 0 {
		return // root is always allowed
	}
	h.store.OwnerUID = os.Getuid() + 1
	ln, err = net.Listen("unix", sock+"2")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { c, _ := ln.Accept(); h.serve(c) }()
	if r, _ := Call(sock+"2", Request{Cmd: "status"}); r.OK || r.Status != nil {
		t.Error("another user was served")
	}
}

func TestRedact(t *testing.T) {
	h, _ := newTestHelper(t)
	tok := testToken("203.0.113.77")
	h.handle(Request{Cmd: "add", Name: "my secret vps", Token: tok})
	_ = os.WriteFile(filepath.Join(h.logs, "client.log"), []byte("target=203.0.113.77:443 key="+testKey+" "+tok), 0o600)
	d := h.diagnostics()
	for _, s := range []string{"203.0.113.77", testKey, tok, "sni.example", "my secret vps"} {
		if strings.Contains(d, s) {
			t.Errorf("the report contains %q", s)
		}
	}
	if !strings.Contains(d, "target=<hidden>:443") {
		t.Error("log missing from the report")
	}
}

func TestLogRotation(t *testing.T) {
	dir := t.TempDir()
	l, err := OpenLog(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.size = logLimit + 1
	_, _ = l.Write([]byte("new\n"))
	if b, _ := os.ReadFile(filepath.Join(dir, "client.log")); string(b) != "new\n" {
		t.Errorf("%q", b)
	}
}

func TestLoginItem(t *testing.T) {
	home := t.TempDir()
	if SetLoginItem(home, "/private/var/folders/x/AppTranslocation/y/Hedioum.app", true) == nil || SetLoginItem(home, "/tmp/x", true) == nil {
		t.Error("bad bundle accepted")
	}
	if err := SetLoginItem(home, "/Applications/Hedioum.app", true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := SetLoginItem(home, "", false); err != nil {
			t.Fatal(err)
		}
	}
}
