//go:build !android

package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/tun"
	"golang.org/x/sys/unix"
)

// The tunnel's routes live in a table of their own, and rules send everything there that
// the engine did not mark. The hub uses other numbers (0x6864 and up) and claims every
// interface called "hedioum...", so both can run on one computer.
const (
	tunDevice  = "hdmclient0"
	pipeMark   = 0x6843
	routeTable = 0x6843
	rulePrio   = 9000 // and the three after it
)

// linuxNet changes the network settings of a Linux desktop. Routes, the TUN's address and
// its DNS server vanish with the interface; Repair removes the rules, and what the journal
// names.
type linuxNet struct {
	run     runFunc
	journal string
	resolv  string // /etc/resolv.conf
	proc    string // /proc/sys/net
}

func newLinuxNet(dir string) *linuxNet {
	return &linuxNet{run: runCommand, journal: filepath.Join(dir, "network-journal.json"), resolv: "/etc/resolv.conf", proc: "/proc/sys/net"}
}

type linuxJournal struct {
	RPFilter map[string]string `json:"rp_filter,omitempty"` // by interface
	Resolv   *savedResolv      `json:"resolv,omitempty"`
}

// savedResolv is what /etc/resolv.conf was: a link, a file, or nothing.
type savedResolv struct {
	Link string `json:"link,omitempty"`
	Text string `json:"text,omitempty"`
	None bool   `json:"none,omitempty"`
}

// Current implements System. It asks for the way around the tunnel, so the answer is the
// same before and after connecting.
func (c *linuxNet) Current() (Network, error) {
	routes, err := netlink.RouteGetWithOptions(net.IPv4(1, 1, 1, 1), &netlink.RouteGetOptions{Mark: pipeMark})
	if err != nil || len(routes) == 0 {
		return Network{}, errors.New("no network connection")
	}
	r := routes[0]
	link, err := netlink.LinkByIndex(r.LinkIndex)
	if err != nil {
		return Network{}, err
	}
	n := Network{Interface: link.Attrs().Name, DNS: c.localDNS()}
	if r.Gw != nil {
		n.Router = r.Gw.String()
	}
	if r.Src != nil {
		n.Address = r.Src.String()
	}
	switch link.Type() {
	case "tun", "tuntap", "wireguard":
		n.VPN = true
	}
	return n, nil
}

// resolvedFile lists the network's own DNS servers where systemd-resolved runs.
const resolvedFile = "/run/systemd/resolve/resolv.conf"

func (c *linuxNet) localDNS() (out []string) {
	for _, f := range []string{resolvedFile, c.resolv} {
		for _, a := range nameservers(f) {
			if a.Is4() && !a.IsLoopback() && a != tunPeer {
				out = append(out, a.String())
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func nameservers(file string) (out []netip.Addr) {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		if w := strings.Fields(sc.Text()); len(w) > 1 && w[0] == "nameserver" {
			if a, err := netip.ParseAddr(w[1]); err == nil {
				out = append(out, a)
			}
		}
	}
	return out
}

// Pin implements System. The engine's sockets carry the mark, which keeps them out of the
// tunnel's table; the index only says that they need it.
func (c *linuxNet) Pin(p *Physical, n Network) error {
	ifi, err := net.InterfaceByName(n.Interface)
	if err != nil {
		return err
	}
	p.SetInterface(ifi.Index)
	return nil
}

// Watch implements System. It also puts our rules back when a network manager that
// restarts has removed them as foreign.
func (c *linuxNet) Watch(ctx context.Context, ch chan<- struct{}) {
	addrs, routes := make(chan netlink.AddrUpdate, 64), make(chan netlink.RouteUpdate, 64)
	if err := netlink.AddrSubscribe(addrs, ctx.Done()); err != nil {
		slog.Warn("cannot watch addresses", "err", err)
		addrs = nil
	}
	if err := netlink.RouteSubscribe(routes, ctx.Done()); err != nil {
		slog.Warn("cannot watch routes", "err", err)
		routes = nil
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if _, err := net.InterfaceByName(tunDevice); err == nil {
				if err := c.addRules(); err != nil {
					slog.Warn("cannot restore the routing rules", "err", err)
				}
			}
			continue
		case _, ok := <-addrs:
			if !ok {
				addrs = nil
				continue
			}
		case _, ok := <-routes:
			if !ok {
				routes = nil
				continue
			}
		}
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// OpenTUN implements System.
func (c *linuxNet) OpenTUN(Settings) (device.Device, error) { return tun.Open(tunDevice, tunMTU) }

func families() []int {
	if _, err := os.Stat("/proc/net/if_inet6"); err != nil {
		return []int{unix.AF_INET}
	}
	return []int{unix.AF_INET, unix.AF_INET6}
}

// rules, in order: the engine's own traffic takes the normal way; every other DNS query
// enters the tunnel, even one for the home router; what the normal table knows better than
// its default route stays direct, such as the LAN; the rest enters the tunnel. "Invert"
// turns around all of a rule's conditions together, so it goes with no other one.
func rules(family int) []*netlink.Rule {
	var out []*netlink.Rule
	add := func(prio int, set func(*netlink.Rule)) {
		r := netlink.NewRule()
		r.Family, r.Priority, r.Table = family, rulePrio+prio, routeTable
		set(r)
		out = append(out, r)
	}
	add(0, func(r *netlink.Rule) { r.Mark, r.Table = pipeMark, unix.RT_TABLE_MAIN })
	for _, proto := range []int{unix.IPPROTO_UDP, unix.IPPROTO_TCP} {
		add(1, func(r *netlink.Rule) { r.IPProto, r.Dport = proto, netlink.NewRulePortRange(53, 53) })
	}
	add(2, func(r *netlink.Rule) { r.Table, r.SuppressPrefixlen = unix.RT_TABLE_MAIN, 0 })
	add(3, func(r *netlink.Rule) { r.Mark, r.Invert = pipeMark, true })
	return out
}

// ours leaves another program's rule alone, even at one of our priorities.
func ours(r netlink.Rule) bool {
	return r.Priority >= rulePrio && r.Priority <= rulePrio+3 &&
		(r.Table == routeTable || r.Mark == pipeMark || r.Table == unix.RT_TABLE_MAIN && r.SuppressPrefixlen == 0)
}

func (c *linuxNet) addRules() error {
	for _, f := range families() {
		have, err := netlink.RuleList(f)
		if err != nil {
			return err
		}
		n := 0
		for _, r := range have {
			if ours(r) {
				n++
			}
		}
		if want := rules(f); n != len(want) {
			for _, r := range want {
				if err := netlink.RuleAdd(r); err != nil && !errors.Is(err, unix.EEXIST) {
					return fmt.Errorf("routing rule: %w", err)
				}
			}
		}
	}
	return nil
}

// EnableTunnel implements System. The engine calls it again after a network change.
func (c *linuxNet) EnableTunnel(iface string) error {
	link, err := netlink.LinkByName(iface)
	if err != nil {
		return err
	}
	host := net.CIDRMask(32, 32)
	addr := &netlink.Addr{IPNet: &net.IPNet{IP: tunLocal.AsSlice(), Mask: host}, Peer: &net.IPNet{IP: tunPeer.AsSlice(), Mask: host}}
	if err := netlink.AddrReplace(link, addr); err != nil {
		return fmt.Errorf("address: %w", err)
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return err
	}
	if err := c.loosenRPFilter(); err != nil {
		return err
	}
	// The tunnel carries no IPv6. Refusing it outright makes applications fall back to
	// IPv4 at once, and nothing leaks around the tunnel.
	for _, f := range families() {
		r := &netlink.Route{Table: routeTable, Family: f, Dst: &net.IPNet{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(0, 32)}, LinkIndex: link.Attrs().Index, Scope: netlink.SCOPE_LINK}
		if f == unix.AF_INET6 {
			r = &netlink.Route{Table: routeTable, Family: f, Dst: &net.IPNet{IP: net.IPv6zero, Mask: net.CIDRMask(0, 128)}, Type: unix.RTN_UNREACHABLE}
		}
		if err := netlink.RouteReplace(r); err != nil {
			return fmt.Errorf("tunnel route: %w", err)
		}
	}
	if err := c.addRules(); err != nil {
		return err
	}
	got, err := netlink.RouteGet(net.IPv4(1, 1, 1, 1))
	if err != nil || len(got) == 0 || got[0].LinkIndex != link.Attrs().Index {
		return errors.New("the system refused the tunnel routes")
	}
	return c.enableDNS(iface)
}

// loosenRPFilter keeps the kernel from dropping the answers to the engine's own packets:
// in strict mode it wants them to arrive where unmarked packets leave, in the tunnel.
func (c *linuxNet) loosenRPFilter() error {
	n, err := c.Current()
	if err != nil {
		return err
	}
	conf := func(name string) string { return filepath.Join(c.proc, "ipv4/conf", name, "rp_filter") }
	_ = os.WriteFile(conf(tunDevice), []byte("2"), 0o644)
	old, err := os.ReadFile(conf(n.Interface))
	if err != nil || strings.TrimSpace(string(old)) == "2" {
		return nil
	}
	if all, _ := os.ReadFile(conf("all")); strings.TrimSpace(string(old))+strings.TrimSpace(string(all)) == "00" {
		return nil
	}
	j := c.readJournal()
	if j.RPFilter == nil {
		j.RPFilter = map[string]string{}
	}
	if _, known := j.RPFilter[n.Interface]; !known {
		j.RPFilter[n.Interface] = strings.TrimSpace(string(old))
	}
	if err := c.writeJournal(j); err != nil {
		return err
	}
	return os.WriteFile(conf(n.Interface), []byte("2"), 0o644)
}

// enableDNS points the system at the tunnel's resolver. A routing rule already
// sends every plain query into the tunnel; only systemd-resolved, which ties its queries
// to an interface, has to be told. Its settings vanish with the interface.
func (c *linuxNet) enableDNS(iface string) error {
	link, _ := os.Readlink(c.resolv)
	servers := nameservers(c.resolv)
	stub := strings.Contains(link, "systemd/resolve")
	for _, a := range servers {
		stub = stub || a == netip.MustParseAddr("127.0.0.53")
	}
	if stub {
		for _, args := range [][]string{{"dns", iface, tunPeer.String()}, {"domain", iface, "~."}, {"default-route", iface, "true"}} {
			if _, err := c.run("", "resolvectl", args...); err != nil {
				return fmt.Errorf("DNS: %w", err)
			}
		}
		for _, args := range [][]string{{"dnsovertls", iface, "no"}, {"dnssec", iface, "no"}, {"llmnr", iface, "no"}, {"mdns", iface, "no"}, {"flush-caches"}} {
			_, _ = c.run("", "resolvectl", args...)
		}
		return nil
	}
	for _, a := range servers {
		if a.Is4() {
			return nil // the routing rule takes care of it
		}
	}
	// Only IPv6 resolvers, or none: the tunnel cannot take those queries in.
	j := c.readJournal()
	if j.Resolv == nil {
		old := &savedResolv{Link: link}
		if link == "" {
			b, err := os.ReadFile(c.resolv)
			old.Text, old.None = string(b), errors.Is(err, os.ErrNotExist)
		}
		j.Resolv = old
		if err := c.writeJournal(j); err != nil {
			return err
		}
	}
	return writeFileAtomic(c.resolv, []byte("# Hedioum is connected; the previous file comes back afterwards.\nnameserver "+tunPeer.String()+"\n"), 0o644)
}

// EnableProxy implements System. Every Linux desktop keeps its proxy setting elsewhere;
// the user points applications at the port.
func (c *linuxNet) EnableProxy(string, []string) error { return nil }

func (c *linuxNet) readJournal() (j linuxJournal) {
	if b, err := os.ReadFile(c.journal); err == nil {
		_ = json.Unmarshal(b, &j)
	}
	return j
}

func (c *linuxNet) writeJournal(j linuxJournal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeFileAtomic(c.journal, b, 0o600)
}

// Repair undoes everything a previous run left behind. It is safe to call at any time.
func (c *linuxNet) Repair() error {
	var errs []error
	for _, f := range families() {
		have, err := netlink.RuleList(f)
		errs = append(errs, err)
		for _, r := range have {
			if ours(r) {
				if err := netlink.RuleDel(&r); err != nil && !errors.Is(err, unix.ENOENT) {
					errs = append(errs, fmt.Errorf("routing rule: %w", err))
				}
			}
		}
		routes, _ := netlink.RouteListFiltered(f, &netlink.Route{Table: routeTable}, netlink.RT_FILTER_TABLE)
		for _, r := range routes {
			_ = netlink.RouteDel(&r) // harmless without the rules
		}
	}
	j := c.readJournal()
	for name, v := range j.RPFilter {
		p := filepath.Join(c.proc, "ipv4/conf", name, "rp_filter")
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if j.Resolv != nil {
		errs = append(errs, c.restoreResolv(*j.Resolv))
	}
	if err := errors.Join(errs...); err != nil {
		return err // keep the journal, so the next start tries again
	}
	return removeIfExists(c.journal)
}

func (c *linuxNet) restoreResolv(old savedResolv) error {
	if now := nameservers(c.resolv); len(now) != 1 || now[0] != tunPeer {
		return nil // the network manager has written a newer one
	}
	switch {
	case old.None:
		return removeIfExists(c.resolv)
	case old.Link != "":
		tmp := c.resolv + ".hedioum"
		_ = os.Remove(tmp)
		return errors.Join(os.Symlink(old.Link, tmp), os.Rename(tmp, c.resolv))
	}
	return writeFileAtomic(c.resolv, []byte(old.Text), 0o644)
}

// Report implements System.
func (c *linuxNet) Report(b *strings.Builder) {
	systemReport(b)
	if j, err := os.ReadFile(c.journal); err == nil {
		fmt.Fprintf(b, "\n== network journal ==\n%s\n", j)
	}
}
