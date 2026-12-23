//go:build linux && !android

package client

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// fakeNft holds the last ruleset, like the kernel.
type fakeNft struct {
	rules string
	fail  string
	calls []string
}

func (f *fakeNft) run(stdin, name string, args ...string) (string, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, line)
	if f.fail != "" && strings.Contains(line, f.fail) {
		return "", errors.New("refused")
	}
	switch {
	case strings.HasSuffix(line, "-f -"):
		f.rules = stdin
	case strings.Contains(line, "delete table"):
		f.rules = ""
	case strings.Contains(line, "list table") && f.rules == "":
		return "", errors.New("No such file or directory")
	}
	return f.rules, nil
}

func TestLinuxLock(t *testing.T) {
	f := &fakeNft{}
	l := newLinuxLock(t.TempDir())
	l.run = f.run
	if err := l.Open(); err != nil || len(f.calls) != 0 {
		t.Fatal("opening without a lock did something", err, f.calls)
	}
	for _, bad := range []lockState{{Server: "server.example"}, {Server: "203.0.113.1", Tun: "eth0"}, {Server: "203.0.113.1", Tun: `x" accept; #`}} {
		if l.Close(bad) == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	s := lockState{ServerID: "a", Server: "203.0.113.1", Tun: tunDevice}
	if err := l.Close(s); err != nil {
		t.Fatal(err)
	}
	if strings.Count(f.rules, `oifname "`+tunDevice+`" accept`) != 2 || !strings.Contains(f.rules, "ip daddr { 203.0.113.1 } meta l4proto tcp accept") || strings.Contains(f.rules, "nfproto ipv4") {
		t.Error(f.rules)
	}
	n := len(f.calls)
	if err := l.Close(s); err != nil || len(f.calls) != n+1 {
		t.Error("an unchanged lock was written again", err, f.calls[n:])
	}
	s.Direct = true
	if err := l.Close(s); err != nil || !strings.Contains(f.rules, "nfproto ipv4") {
		t.Error("direct traffic stays blocked", err)
	}
	f.rules = "" // a reboot
	if err := l.Close(s); err != nil || f.rules == "" {
		t.Error("not restored after a reboot", err)
	}
	f.fail = "delete table"
	if l.Open() == nil {
		t.Error("a failed release was not reported")
	}
	if _, held := l.State(); !held {
		t.Error("a failed release was forgotten")
	}
	f.fail = ""
	if err := l.Open(); err != nil || f.rules != "" {
		t.Error("not released", err)
	}
	f.fail = "-f -"
	if err := l.Close(s); err == nil {
		t.Error("a refused lock was not reported")
	}
	if _, held := l.State(); held {
		t.Error("a refused lock counts as held")
	}
}

// Walks the rules like the kernel does: "invert" turns the whole match around.
func TestLinuxRoutingRules(t *testing.T) {
	type packet struct {
		mark        uint32
		proto, port int
		lan         bool // main has a better route than its default one
	}
	for _, f := range []int{unix.AF_INET, unix.AF_INET6} {
		way := func(p packet) string {
			for _, r := range rules(f) {
				match := (r.Mark == 0 || r.Mark == p.mark) && (r.IPProto <= 0 || r.IPProto == p.proto) &&
					(r.Dport == nil || int(r.Dport.Start) <= p.port && p.port <= int(r.Dport.End))
				if !ours(*r) {
					t.Errorf("Repair would miss %v", r)
				}
				if match == r.Invert {
					continue
				}
				if r.Table == routeTable {
					return "tunnel"
				}
				if r.SuppressPrefixlen < 0 || p.lan {
					return "direct"
				}
			}
			return "direct"
		}
		for p, want := range map[packet]string{
			{proto: unix.IPPROTO_TCP, port: 443}:                           "tunnel",
			{proto: unix.IPPROTO_ICMP}:                                     "tunnel",
			{proto: unix.IPPROTO_TCP, port: 445, lan: true}:                "direct",
			{proto: unix.IPPROTO_UDP, port: 53, lan: true}:                 "tunnel",
			{proto: unix.IPPROTO_TCP, port: 53}:                            "tunnel",
			{mark: pipeMark, proto: unix.IPPROTO_TCP, port: 443}:           "direct",
			{mark: pipeMark, proto: unix.IPPROTO_UDP, port: 53, lan: true}: "direct",
			{mark: 1, proto: unix.IPPROTO_TCP, port: 443}:                  "tunnel",
		} {
			if got := way(p); got != want {
				t.Errorf("%+v goes %s", p, got)
			}
		}
	}
	foreign := *netlink.NewRule()
	foreign.Priority, foreign.Table = rulePrio, 100
	if ours(foreign) {
		t.Error("another program's rule would be removed")
	}
	if strings.HasPrefix(tunDevice, "hedioum") || routeTable >= 0x6864 {
		t.Error("collides with the hub's gateway")
	}
}

func TestLinuxDNS(t *testing.T) {
	newNet := func(t *testing.T) (*linuxNet, *fakeNft) {
		f, dir := &fakeNft{}, t.TempDir()
		return &linuxNet{run: f.run, journal: filepath.Join(dir, "j"), resolv: filepath.Join(dir, "resolv.conf")}, f
	}
	t.Run("systemd-resolved", func(t *testing.T) {
		c, f := newNet(t)
		_ = os.WriteFile(c.resolv, []byte("nameserver 127.0.0.53\noptions edns0\n"), 0o644)
		if err := c.enableDNS(tunDevice); err != nil || !strings.Contains(strings.Join(f.calls, "\n"), "resolvectl domain hdmclient0 ~.") {
			t.Error(err, f.calls)
		}
	})
	t.Run("the router's resolver", func(t *testing.T) {
		c, f := newNet(t)
		_ = os.WriteFile(c.resolv, []byte("nameserver fe80::1%eth0\nnameserver 192.168.1.1\n"), 0o644)
		if err := c.enableDNS(tunDevice); err != nil || len(f.calls) != 0 {
			t.Error(err, f.calls)
		}
		if b, _ := os.ReadFile(c.resolv); !strings.Contains(string(b), "192.168.1.1") {
			t.Error("the file was changed without need")
		}
	})
	restore := func(t *testing.T, c *linuxNet) {
		for range 2 { // the engine repeats it after a network change
			if err := c.enableDNS(tunDevice); err != nil {
				t.Fatal(err)
			}
		}
		if got := nameservers(c.resolv); len(got) != 1 || got[0] != tunPeer {
			t.Fatal(got)
		}
		if err := c.restoreResolv(*c.readJournal().Resolv); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("only IPv6", func(t *testing.T) {
		c, _ := newNet(t)
		old := "nameserver fe80::1%eth0\n"
		_ = os.WriteFile(c.resolv, []byte(old), 0o644)
		restore(t, c)
		if b, _ := os.ReadFile(c.resolv); string(b) != old {
			t.Errorf("%q", b)
		}
	})
	t.Run("a link to nothing", func(t *testing.T) {
		c, _ := newNet(t)
		_ = os.Symlink("/nowhere/resolv.conf", c.resolv)
		restore(t, c)
		if l, _ := os.Readlink(c.resolv); l != "/nowhere/resolv.conf" {
			t.Errorf("%q", l)
		}
	})
	t.Run("changed meanwhile", func(t *testing.T) {
		c, _ := newNet(t)
		_ = os.WriteFile(c.resolv, []byte("nameserver fe80::1%eth0\n"), 0o644)
		if err := c.enableDNS(tunDevice); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(c.resolv, []byte("nameserver 10.0.0.1\n"), 0o644)
		if err := c.restoreResolv(*c.readJournal().Resolv); err != nil || nameservers(c.resolv)[0].String() != "10.0.0.1" {
			t.Error("a newer file was overwritten", err)
		}
	})
}

func TestFirstPersonOwnsTheService(t *testing.T) {
	h, _ := newTestHelper(t)
	h.store.OwnerUID = 0
	if h.obeys(33) || h.obeys(65534) {
		t.Error("a system account took the service")
	}
	if !h.obeys(1000) || h.obeys(1001) || !h.obeys(1000) || !h.obeys(0) {
		t.Error("the first person should own it, and root may always")
	}
	if st, err := OpenStore(h.dir); err != nil || st.OwnerUID != 1000 {
		t.Error("the owner was not saved", err)
	}
}

func TestAnswerStepsAroundTheService(t *testing.T) {
	h, _ := newTestHelper(t)
	ask := func(req AppRequest) AppResponse {
		r, err := req.answer(func(r Request) (Response, error) { return h.handle(r), nil })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	added := ask(AppRequest{Request: Request{Cmd: "add", Name: "one", Token: testToken("203.0.113.1")}})
	shared := ask(AppRequest{Request: Request{Cmd: "share", ID: added.Status.Active}})
	if !added.OK || !IsShare(shared.Share) || shared.Text != "" || shared.Passcode == "" {
		t.Fatalf("%+v", shared)
	}
	if r := ask(AppRequest{Request: Request{Cmd: "add", Token: shared.Share}, Code: "0000-0000-0000"}); r.OK || r.Status == nil {
		t.Errorf("a wrong code was accepted: %+v", r)
	}
	if err := AppAsk(strings.NewReader("{"), &bytes.Buffer{}); err == nil {
		t.Error("a bad request was accepted")
	}
}

// The lock lets the pipes reach every address of the route in use, of both families.
func TestLinuxLockRouteAddresses(t *testing.T) {
	s := lockState{ServerID: "a", Server: "198.51.100.1", Servers: []string{"198.51.100.1", "198.51.100.2", "2001:db8::1"}, Route: "relay:a", Tun: tunDevice}
	r := s.nftRules()
	if !strings.Contains(r, "meta mark 0x6843 ip daddr { 198.51.100.1, 198.51.100.2 } meta l4proto tcp accept") ||
		!strings.Contains(r, "meta mark 0x6843 ip6 daddr { 2001:db8::1 } meta l4proto tcp accept") {
		t.Error(r)
	}
	s.Servers = []string{"198.51.100.1"}
	if r := s.nftRules(); strings.Contains(r, "0x6843 ip6") {
		t.Error(r)
	}
}

// Under a relay route the owner's device may still reach the direct route's addresses
// with its own (marked) connections: users, Update and Restart go to the server itself.
func TestLinuxLockAdminAddresses(t *testing.T) {
	s := lockState{ServerID: "a", Server: "198.51.100.1", Servers: []string{"198.51.100.1"}, Admin: []string{"203.0.113.9", "198.51.100.1"}, Route: "relay:a", Tun: tunDevice}
	if r := s.nftRules(); !strings.Contains(r, "meta mark 0x6843 ip daddr { 198.51.100.1, 203.0.113.9 } meta l4proto tcp accept") {
		t.Error(r)
	}
	if o := s; o.same(lockState{ServerID: "a", Server: "198.51.100.1", Servers: []string{"198.51.100.1"}, Route: "relay:a", Tun: tunDevice}) {
		t.Error("a lock without the admin addresses counts as the same")
	}
}
