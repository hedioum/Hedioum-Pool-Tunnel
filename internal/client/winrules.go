package client

// The decisions of the Windows client, kept apart from the system calls so that they can
// be tested on any machine.

import (
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"net/netip"
	"strings"
	"unicode/utf16"
)

// winService is the name of the Windows service. Its SID lets the firewall tell the
// service and its engine from the same program started by a user.
const winService = "HedioumClient"

// serviceSID is the SID Windows gives a service of this name: S-1-5-80 and the SHA-1 of
// the upper-case name in UTF-16, read as five little-endian numbers.
func serviceSID(name string) string {
	u := utf16.Encode([]rune(strings.ToUpper(name)))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2*i:], c)
	}
	h := sha1.Sum(b)
	sid := "S-1-5-80"
	for i := 0; i < 5; i++ {
		sid += fmt.Sprintf("-%d", binary.LittleEndian.Uint32(h[4*i:]))
	}
	return sid
}

// maySIDOwn tells people from system and service accounts: local and domain accounts,
// and Microsoft Entra accounts.
func maySIDOwn(sid string) bool {
	return strings.HasPrefix(sid, "S-1-5-21-") || strings.HasPrefix(sid, "S-1-12-1-")
}

// obeysSID is obeys for Windows. privileged: the local system or an elevated administrator.
// The first person to open the app owns the service, as on Linux.
func (h *Helper) obeysSID(sid string, privileged bool) bool {
	if privileged {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if sid != "" && sid == h.store.OwnerSID {
		return true
	}
	if h.store.OwnerSID != "" || !maySIDOwn(sid) {
		return false
	}
	h.store.OwnerSID = sid
	if err := h.store.Save(); err != nil {
		return false
	}
	return true
}

// winRoute is a row of the routing table, with the metric Windows compares: the route's
// plus its interface's.
type winRoute struct {
	Prefix  netip.Prefix
	NextHop netip.Addr
	Index   uint32 // interface
	Metric  uint32
}

// pickRoute does what Windows does for dst, leaving out the interface skip: the longest
// prefix wins, then the lowest metric. Routes of interfaces that are down are not given.
func pickRoute(routes []winRoute, dst netip.Addr, skip uint32) (winRoute, bool) {
	var best winRoute
	found := false
	for _, r := range routes {
		if r.Index == skip || !r.Prefix.Contains(dst) {
			continue
		}
		if !found || r.Prefix.Bits() > best.Prefix.Bits() || r.Prefix.Bits() == best.Prefix.Bits() && r.Metric < best.Metric {
			best, found = r, true
		}
	}
	return best, found
}

// Interface types of the IANA list, as Windows reports them.
const (
	ifTypeEthernet = 6
	ifTypePPP      = 23
	ifTypeVirtual  = 53
	ifTypeTunnel   = 131
)

// vpnAdapter recognises another VPN by its interface type or its driver. Hyper-V and
// other virtual Ethernet cards are ordinary networks.
func vpnAdapter(ifType uint32, description string) bool {
	switch ifType {
	case ifTypePPP, ifTypeTunnel, ifTypeVirtual:
		return true
	}
	d := strings.ToLower(description)
	for _, s := range []string{"wintun", "wireguard", "tap-windows", "openvpn", "anyconnect", "fortinet", "pangp", "juniper", "zerotier", "tailscale", "nordlynx", "proton", "mullvad", "outline", "v2ray", "clash", "sing-tun"} {
		if strings.Contains(d, s) {
			return true
		}
	}
	return false
}

// wfpRule is one filter of the Windows Filtering Platform. Conditions of different kinds
// must all match; values of one kind are alternatives, as in WFP itself.
type wfpRule struct {
	Name       string
	V6         bool
	Permit     bool
	Weight     uint64
	Loopback   bool           // traffic that stays on this machine
	Tunnel     bool           // traffic on our adapter
	Service    bool           // processes of our service, by program and service SID
	Protos     []uint8        // none: any
	Remote     []netip.Prefix // none: any
	RemotePort []uint16       // none: any
	LocalPort  uint16         // 0: any
}

const (
	protoTCP = 6
	protoUDP = 17
)

// lanV4 and lanV6 are the networks that stay reachable while the kill switch holds:
// printers, file servers and the router, but not its DNS.
var (
	lanV4 = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "224.0.0.0/4", "255.255.255.255/32")
	lanV6 = prefixes("fe80::/10", "fc00::/7", "ff00::/8")
)

func prefixes(s ...string) (out []netip.Prefix) {
	for _, p := range s {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

// loopAndTunnel lets through what never leaves the machine and what enters the tunnel.
func loopAndTunnel() []wfpRule {
	var out []wfpRule
	for _, v6 := range []bool{false, true} {
		out = append(out,
			wfpRule{Name: "loopback", V6: v6, Permit: true, Weight: 15, Loopback: true},
			wfpRule{Name: "tunnel", V6: v6, Permit: true, Weight: 14, Tunnel: true})
	}
	return out
}

// noDNS refuses every resolver outside the tunnel: the home router's would tell the
// provider every name.
func noDNS(weight uint64) []wfpRule {
	var out []wfpRule
	for _, v6 := range []bool{false, true} {
		out = append(out, wfpRule{Name: "no DNS around the tunnel", V6: v6, Weight: weight, Protos: []uint8{protoTCP, protoUDP}, RemotePort: []uint16{53, 853}})
	}
	return out
}

// killSwitchRules lets nothing but the tunnel out, like the Linux and Mac rule sets.
func killSwitchRules(s lockState) []wfpRule {
	out := loopAndTunnel()
	if s.Direct { // the engine makes these connections itself
		out = append(out, wfpRule{Name: "service: direct", Permit: true, Weight: 13, Service: true, Protos: []uint8{protoTCP, protoUDP}})
	} else {
		var v4, v6 []netip.Prefix
		for _, a := range s.allowed() {
			if a.Is4() {
				v4 = append(v4, netip.PrefixFrom(a, 32))
			} else {
				v6 = append(v6, netip.PrefixFrom(a, 128))
			}
		}
		if len(v4) > 0 {
			out = append(out, wfpRule{Name: "service: server", Permit: true, Weight: 13, Service: true, Protos: []uint8{protoTCP}, Remote: v4})
		}
		if len(v6) > 0 {
			out = append(out, wfpRule{Name: "service: server", V6: true, Permit: true, Weight: 13, Service: true, Protos: []uint8{protoTCP}, Remote: v6})
		}
	}
	out = append(out,
		wfpRule{Name: "DHCP", Permit: true, Weight: 12, Protos: []uint8{protoUDP}, LocalPort: 68, RemotePort: []uint16{67}},
		wfpRule{Name: "DHCPv6", V6: true, Permit: true, Weight: 12, Protos: []uint8{protoUDP}, LocalPort: 546, RemotePort: []uint16{547}})
	out = append(out, noDNS(11)...)
	out = append(out,
		wfpRule{Name: "local network", Permit: true, Weight: 10, Remote: lanV4},
		wfpRule{Name: "local network", V6: true, Permit: true, Weight: 10, Remote: lanV6},
		wfpRule{Name: "everything else", Weight: 0},
		wfpRule{Name: "everything else", V6: true, Weight: 0})
	return out
}

// engineRules hold while the tunnel is up, with or without the kill switch: no resolver
// but the tunnel's, and no IPv6, which the tunnel does not carry. Refused at once,
// programs fall back to IPv4 without waiting.
func engineRules() []wfpRule {
	out := loopAndTunnel()
	for _, v6 := range []bool{false, true} {
		out = append(out, wfpRule{Name: "service", V6: v6, Permit: true, Weight: 13, Service: true})
	}
	out = append(out, noDNS(11)...)
	return append(out,
		wfpRule{Name: "local network", V6: true, Permit: true, Weight: 10, Remote: lanV6},
		wfpRule{Name: "no IPv6", V6: true, Weight: 0})
}
