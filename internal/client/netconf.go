package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/tun"
)

// The TUN's addresses, from the benchmarking range so they collide with no real LAN.
// The system's DNS points at the peer address: queries to the interface's own address
// would not enter the TUN.
var (
	tunLocal = netip.MustParseAddr("198.18.0.1")
	tunPeer  = netip.MustParseAddr("198.18.0.2")
)

// tunRoutes cover everything but 0.0.0.0/8. They beat the default route without
// replacing it, and the LAN's own, more specific route still beats them, so printers
// and file servers stay reachable. The usual shortcut of 0.0.0.0/1 + 128.0.0.0/1 breaks
// sockets pinned to the physical interface: macOS finds their default route by looking
// up 0.0.0.0, which would then match the TUN.
var tunRoutes = []string{"1.0.0.0/8", "2.0.0.0/7", "4.0.0.0/6", "8.0.0.0/5", "16.0.0.0/4", "32.0.0.0/3", "64.0.0.0/2", "128.0.0.0/1"}

const (
	tunMTU = 1500
	dnsKey = "State:/Network/Service/com.hedioum.client/DNS"
)

// runFunc runs a system command with optional stdin and returns its output.
type runFunc func(stdin, name string, args ...string) (string, error)

func runCommand(stdin, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s: %w: %s", filepath.Base(name), err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
}

// Network describes the machine's current primary network.
type Network struct {
	Interface string
	Address   string
	Router    string
	DNS       []string
	VPN       bool // known to belong to another VPN, whatever its name
}

// Virtual reports that another VPN owns the primary network.
func (n Network) Virtual() bool {
	if n.VPN {
		return true
	}
	for _, p := range []string{"utun", "ppp", "ipsec", "tun", "tap"} {
		if strings.HasPrefix(n.Interface, p) {
			return true
		}
	}
	return false
}

// System is what the client needs from the operating system. NetConf is the Mac's; a
// phone, where an app may change nothing by itself, has Phone.
type System interface {
	Current() (Network, error)                     // an error means offline
	Watch(ctx context.Context, ch chan<- struct{}) // signals that Current may have changed
	Pin(p *Physical, n Network) error              // makes p dial outside the tunnel, over n
	OpenTUN(s Settings) (device.Device, error)
	EnableTunnel(iface string) error
	EnableProxy(addr string, extra []string) error
	Repair() error
	Report(b *strings.Builder) // the system's network state, for the user's report
}

// id changes when the tunnel's pipes can no longer be trusted to be alive.
func (n Network) id() string { return n.Interface + "|" + n.Address + "|" + n.Router }

// NetConf changes macOS network settings. Everything that would outlive the process
// is written to a journal first, so Repair can undo it after any kind of crash. (The
// TUN's address and routes need no journal: they vanish with the interface.)
type NetConf struct {
	run     runFunc
	journal string
}

// NewNetConf keeps its journal in dir.
func NewNetConf(dir string) *NetConf {
	return &NetConf{run: runCommand, journal: filepath.Join(dir, "network-journal.json")}
}

type journal struct {
	DNS        bool         `json:"dns,omitempty"`
	IPv6Reject bool         `json:"ipv6_reject,omitempty"`
	Proxies    []proxyState `json:"proxies,omitempty"`
}

type proxyState struct {
	Service string   `json:"service"`
	Enabled bool     `json:"enabled"`
	Host    string   `json:"host,omitempty"`
	Port    string   `json:"port,omitempty"`
	Bypass  []string `json:"bypass,omitempty"`
}

func (c *NetConf) writeJournal(j journal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeFileAtomic(c.journal, b, 0o600)
}

// writeFileAtomic replaces path so a crash leaves either the old or the new content.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Current reads the primary network. An error means the machine is offline.
func (c *NetConf) Current() (Network, error) {
	out, err := c.run("show State:/Network/Global/IPv4\nshow State:/Network/Global/DNS\nquit\n", "/usr/sbin/scutil")
	if err != nil {
		return Network{}, err
	}
	n := parseGlobal(out)
	if n.Interface == "" {
		return n, errors.New("no network connection")
	}
	if ifi, err := net.InterfaceByName(n.Interface); err == nil {
		if addrs, err := ifi.Addrs(); err == nil {
			for _, a := range addrs {
				if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() {
					n.Address = p.Addr().String()
					break
				}
			}
		}
	}
	return n, nil
}

// Pin implements System.
func (c *NetConf) Pin(p *Physical, n Network) error {
	ifi, err := net.InterfaceByName(n.Interface)
	if err != nil {
		return err
	}
	p.SetInterface(ifi.Index)
	return nil
}

// Watch implements System.
func (c *NetConf) Watch(_ context.Context, ch chan<- struct{}) { watchRoutes(ch) }

// OpenTUN implements System.
func (c *NetConf) OpenTUN(Settings) (device.Device, error) { return tun.Open("utun", tunMTU) }

// parseGlobal reads scutil's dictionary dump.
func parseGlobal(out string) (n Network) {
	inServers := false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		key, val, ok := strings.Cut(line, " : ")
		switch {
		case line == "}":
			inServers = false
		case !ok:
		case key == "ServerAddresses":
			inServers = true
		case inServers:
			if val != tunPeer.String() {
				n.DNS = append(n.DNS, val)
			}
		case key == "PrimaryInterface":
			n.Interface = val
		case key == "Router":
			n.Router = val
		}
	}
	return n
}

// route runs /sbin/route, whose exit status does not reliably report failure.
func (c *NetConf) route(args ...string) error {
	out, err := c.run("", "/sbin/route", append([]string{"-n"}, args...)...)
	if strings.Contains(out, "File exists") {
		return nil
	}
	if err == nil && (strings.Contains(out, "writing to routing socket") || strings.Contains(out, "bad address")) {
		err = fmt.Errorf("route %s: %s", strings.Join(args, " "), strings.TrimSpace(out))
	}
	return err
}

// EnableTunnel configures the opened TUN interface and sends the system through it.
// It is idempotent: the engine calls it again after a network change.
func (c *NetConf) EnableTunnel(iface string) error {
	if err := c.writeJournal(journal{DNS: true, IPv6Reject: true}); err != nil {
		return err
	}
	if _, err := c.run("", "/sbin/ifconfig", iface, "inet", tunLocal.String(), tunPeer.String(),
		"netmask", "255.255.255.255", "mtu", strconv.Itoa(tunMTU), "up"); err != nil {
		return err
	}
	for _, net := range tunRoutes {
		if err := c.route("add", "-net", net, "-interface", iface); err != nil {
			return err
		}
	}
	out, err := c.run("", "/sbin/route", "-n", "get", "1.1.1.1")
	if err != nil || !strings.Contains(out, "interface: "+iface) {
		return errors.New("the system refused the tunnel routes")
	}
	// The tunnel carries no IPv6. Refusing it outright (rather than dropping it) makes
	// applications fall back to IPv4 at once, and nothing leaks around the tunnel.
	if err := c.route("add", "-inet6", "2000::/3", "::1", "-reject"); err != nil {
		return err
	}
	script := "d.init\nd.add ServerAddresses * " + tunPeer.String() +
		"\nd.add SupplementalMatchDomains * \"\"\nset " + dnsKey + "\nquit\n"
	if _, err := c.run(script, "/usr/sbin/scutil"); err != nil {
		return err
	}
	c.flushDNS()
	return nil
}

func (c *NetConf) flushDNS() {
	_, _ = c.run("", "/usr/bin/dscacheutil", "-flushcache")
	_, _ = c.run("", "/usr/bin/killall", "-HUP", "mDNSResponder")
}

const networksetup = "/usr/sbin/networksetup"

// EnableProxy points every network service's SOCKS setting at addr. extra entries are
// added to each service's proxy bypass list.
func (c *NetConf) EnableProxy(addr string, extra []string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	out, err := c.run("", networksetup, "-listallnetworkservices")
	if err != nil {
		return err
	}
	var j journal
	for i, svc := range strings.Split(strings.TrimSpace(out), "\n") {
		if i == 0 || svc == "" || svc[0] == '*' { // header line; '*' marks a disabled service
			continue
		}
		p := proxyState{Service: svc}
		cur, err := c.run("", networksetup, "-getsocksfirewallproxy", svc)
		if err != nil {
			continue
		}
		p.Enabled, p.Host, p.Port = parseProxy(cur)
		if by, err := c.run("", networksetup, "-getproxybypassdomains", svc); err == nil && !strings.Contains(by, "There aren't any") {
			p.Bypass = strings.Fields(by)
		}
		j.Proxies = append(j.Proxies, p)
	}
	if len(j.Proxies) == 0 {
		return errors.New("no network service to configure")
	}
	if err := c.writeJournal(j); err != nil {
		return err
	}
	for _, p := range j.Proxies {
		if _, err := c.run("", networksetup, "-setsocksfirewallproxy", p.Service, host, port); err != nil {
			return err
		}
		if _, err := c.run("", networksetup, "-setsocksfirewallproxystate", p.Service, "on"); err != nil {
			return err
		}
		if len(extra) > 0 {
			args := append([]string{"-setproxybypassdomains", p.Service}, p.Bypass...)
			if _, err := c.run("", networksetup, append(args, extra...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseProxy(out string) (enabled bool, host, port string) {
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, ":")
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Enabled":
			enabled = v == "Yes"
		case "Server":
			host = v
		case "Port":
			port = v
		}
	}
	return enabled, host, port
}

// Repair undoes everything a previous run left behind. It is safe to call at any time
// and as often as wanted, including when there is nothing to undo.
func (c *NetConf) Repair() error {
	var j journal
	b, err := os.ReadFile(c.journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &j)
	}
	if err != nil { // unreadable: undo what can be undone blindly
		j = journal{DNS: true, IPv6Reject: true}
	}
	var errs []error
	if j.DNS {
		_, err := c.run("remove "+dnsKey+"\nquit\n", "/usr/sbin/scutil")
		errs = append(errs, err)
	}
	if j.IPv6Reject {
		_, _ = c.run("", "/sbin/route", "-n", "delete", "-inet6", "2000::/3", "::1", "-reject") // absent after a reboot
	}
	for _, p := range j.Proxies {
		// With no previous server this clears ours, so a disabled leftover does not sit
		// in the user's settings. That part is cosmetic; switching the proxy off is not.
		_, err := c.run("", networksetup, "-setsocksfirewallproxy", p.Service, p.Host, p.Port)
		if p.Host != "" {
			errs = append(errs, err)
		}
		state := "off"
		if p.Enabled {
			state = "on"
		}
		_, err = c.run("", networksetup, "-setsocksfirewallproxystate", p.Service, state)
		errs = append(errs, err)
		bypass := p.Bypass
		if len(bypass) == 0 {
			bypass = []string{"Empty"} // networksetup's word for "clear the list"
		}
		_, err = c.run("", networksetup, append([]string{"-setproxybypassdomains", p.Service}, bypass...)...)
		errs = append(errs, err)
	}
	c.flushDNS()
	if err := errors.Join(errs...); err != nil {
		return err // keep the journal, so the next start tries again
	}
	return os.Remove(c.journal)
}
