package client

import (
	"net/netip"
	"slices"
	"testing"
)

func TestServiceSID(t *testing.T) {
	// Known from Windows itself.
	if got := serviceSID("TrustedInstaller"); got != "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" {
		t.Error(got)
	}
	if serviceSID("hedioumclient") != serviceSID(winService) {
		t.Error("the name is not case-sensitive")
	}
}

func TestPickRoute(t *testing.T) {
	routes := []winRoute{
		{Prefix: netip.MustParsePrefix("0.0.0.0/0"), NextHop: netip.MustParseAddr("192.168.1.1"), Index: 4, Metric: 35},
		{Prefix: netip.MustParsePrefix("0.0.0.0/0"), NextHop: netip.MustParseAddr("10.0.0.1"), Index: 7, Metric: 25}, // Wi-Fi, better
		{Prefix: netip.MustParsePrefix("192.168.1.0/24"), Index: 4, Metric: 291},
		{Prefix: netip.MustParsePrefix("128.0.0.0/1"), Index: 9, Metric: 1}, // our tunnel
	}
	dst := netip.MustParseAddr("1.1.1.1")
	if r, ok := pickRoute(routes, dst, 9); !ok || r.Index != 7 {
		t.Error("lowest metric", r)
	}
	if r, _ := pickRoute(routes, netip.MustParseAddr("192.168.1.20"), 9); r.Index != 4 {
		t.Error("longest prefix", r)
	}
	if r, _ := pickRoute(routes, netip.MustParseAddr("200.1.1.1"), 0); r.Index != 9 {
		t.Error("the tunnel when not left out", r)
	}
	if _, ok := pickRoute(routes[2:], dst, 9); ok {
		t.Error("no default route is offline")
	}
}

func TestVPNAdapter(t *testing.T) {
	for _, c := range []struct {
		typ  uint32
		desc string
		vpn  bool
	}{
		{ifTypeEthernet, "Intel(R) Ethernet Connection I219-V", false},
		{ifTypeEthernet, "Microsoft Hyper-V Network Adapter", false},
		{ifTypeEthernet, "Hyper-V Virtual Ethernet Adapter", false},
		{71, "Intel(R) Wi-Fi 6 AX201 160MHz", false},
		{ifTypeEthernet, "TAP-Windows Adapter V9", true},
		{ifTypeVirtual, "WireGuard Tunnel", true},
		{ifTypePPP, "WAN Miniport (L2TP)", true},
	} {
		if vpnAdapter(c.typ, c.desc) != c.vpn {
			t.Errorf("%q: want %v", c.desc, c.vpn)
		}
	}
}

// verdict evaluates rules as WFP does within one sublayer: the matching rule of the
// highest weight decides; nothing matching means no say.
type packet struct {
	v6, loopback, tunnel, service bool
	proto                         uint8
	remote                        netip.Addr
	remotePort, localPort         uint16
}

func verdict(rules []wfpRule, p packet) (permit, decided bool) {
	var best *wfpRule
	for i, r := range rules {
		if r.V6 != p.v6 || r.Loopback && !p.loopback || r.Tunnel && !p.tunnel || r.Service && !p.service ||
			r.LocalPort != 0 && r.LocalPort != p.localPort ||
			len(r.Protos) > 0 && !slices.Contains(r.Protos, p.proto) ||
			len(r.RemotePort) > 0 && !slices.Contains(r.RemotePort, p.remotePort) {
			continue
		}
		if len(r.Remote) > 0 && !slices.ContainsFunc(r.Remote, func(x netip.Prefix) bool { return x.Contains(p.remote) }) {
			continue
		}
		if best == nil || r.Weight > best.Weight {
			best = &rules[i]
		}
	}
	return best != nil && best.Permit, best != nil
}

func TestKillSwitchRules(t *testing.T) {
	a := netip.MustParseAddr
	web := packet{proto: protoTCP, remote: a("1.1.1.1"), remotePort: 443}
	server := packet{proto: protoTCP, remote: a("203.0.113.1"), remotePort: 443}
	routerDNS := packet{proto: protoUDP, remote: a("192.168.1.1"), remotePort: 53}
	cases := []struct {
		name   string
		p      packet
		direct bool
		permit bool
	}{
		{"web outside the tunnel", web, false, false},
		{"web in the tunnel", packet{tunnel: true, proto: protoTCP, remote: a("1.1.1.1"), remotePort: 443}, false, true},
		{"DNS in the tunnel", packet{tunnel: true, proto: protoUDP, remote: a("198.18.0.2"), remotePort: 53}, false, true},
		{"loopback", packet{loopback: true, proto: protoTCP, remote: a("127.0.0.1"), remotePort: 18443}, false, true},
		{"the service to the server", packet{service: true, proto: protoTCP, remote: a("203.0.113.1"), remotePort: 443}, false, true},
		{"anyone else to the server", server, false, false},
		{"the service elsewhere", packet{service: true, proto: protoTCP, remote: a("1.1.1.1"), remotePort: 443}, false, false},
		{"the service elsewhere, with exceptions", packet{service: true, proto: protoUDP, remote: a("5.1.1.1"), remotePort: 443}, true, true},
		{"the router's DNS", routerDNS, false, false},
		{"the router's DNS over TLS", packet{proto: protoTCP, remote: a("192.168.1.1"), remotePort: 853}, false, false},
		{"the printer", packet{proto: protoTCP, remote: a("192.168.1.30"), remotePort: 631}, false, true},
		{"DHCP", packet{proto: protoUDP, remote: a("255.255.255.255"), remotePort: 67, localPort: 68}, false, true},
		{"IPv6 web", packet{v6: true, proto: protoTCP, remote: a("2606:4700::1111"), remotePort: 443}, false, false},
		{"IPv6 neighbours", packet{v6: true, proto: 58, remote: a("ff02::1")}, false, true},
		{"IPv6 DNS of the router", packet{v6: true, proto: protoUDP, remote: a("fe80::1"), remotePort: 53}, false, false},
	}
	for _, c := range cases {
		rules := killSwitchRules(lockState{Server: "203.0.113.1", Direct: c.direct})
		if permit, decided := verdict(rules, c.p); permit != c.permit || !decided {
			t.Errorf("%s: permit %v, decided %v", c.name, permit, decided)
		}
	}
}

func TestEngineRules(t *testing.T) {
	a := netip.MustParseAddr
	rules := engineRules()
	for _, c := range []struct {
		name            string
		p               packet
		permit, decided bool
	}{
		{"IPv4 web is left to the routes", packet{proto: protoTCP, remote: a("1.1.1.1"), remotePort: 443}, false, false},
		{"the router's DNS", packet{proto: protoUDP, remote: a("192.168.1.1"), remotePort: 53}, false, true},
		{"a public resolver is left to the routes, which lead into the tunnel", packet{proto: protoUDP, remote: a("8.8.8.8"), remotePort: 53}, false, true},
		{"the tunnel's DNS", packet{tunnel: true, proto: protoUDP, remote: a("198.18.0.2"), remotePort: 53}, true, true},
		{"the engine asks the router for names kept direct", packet{service: true, proto: protoUDP, remote: a("192.168.1.1"), remotePort: 53}, true, true},
		{"IPv6 web", packet{v6: true, proto: protoTCP, remote: a("2606:4700::1111"), remotePort: 443}, false, true},
		{"IPv6 on the LAN", packet{v6: true, proto: protoTCP, remote: a("fd00::5"), remotePort: 445}, true, true},
	} {
		if permit, decided := verdict(rules, c.p); permit != c.permit || decided != c.decided {
			t.Errorf("%s: permit %v, decided %v", c.name, permit, decided)
		}
	}
}

func TestFirstPersonOwnsTheWindowsService(t *testing.T) {
	h, err := NewHelper(t.TempDir(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	const first, second = "S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002"
	if h.obeysSID("S-1-5-20", false) || h.obeysSID("", false) {
		t.Error("a service account took the service")
	}
	if !h.obeysSID(first, false) || !h.obeysSID(first, false) || h.obeysSID(second, false) {
		t.Error("the first person must own it, and only they")
	}
	if !h.obeysSID(second, true) {
		t.Error("an administrator is refused")
	}
	st, _ := OpenStore(h.dir)
	if st.OwnerSID != first {
		t.Error("the owner is not saved")
	}
}
