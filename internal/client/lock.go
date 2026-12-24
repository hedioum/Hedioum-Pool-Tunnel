package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Lock is the kill switch: firewall rules that let nothing but the tunnel itself leave
// the machine. The rules live in the kernel, so they hold while the engine restarts and
// even while the service is dead. A reboot clears them; the file tells the restarted
// service that they were, or still are, in force.
type Lock struct {
	run  runFunc
	file string
}

// lockState is what it takes to restore the lock and to take it back.
type lockState struct {
	ServerID string `json:"server_id"`
	Server   string `json:"server"` // the first address of the route in use (all of them before v0.14)
	// Servers is every address of the route in use, Server among them; files written
	// before v0.14 have Server alone.
	Servers []string `json:"servers,omitempty"`
	// Admin is the direct route's addresses while another route is in use, for the
	// owner's own device: managing users, Update and Restart go to the server itself
	// with the owner's key, never through a relay, and the lock lets them out (only
	// connections the app makes itself, as for the pipes).
	Admin   []string `json:"admin,omitempty"`
	Route   string   `json:"route,omitempty"`    // the key of that route
	Tun     string   `json:"tun,omitempty"`      // the engine's interface; what enters it is in the tunnel
	Direct  bool     `json:"direct,omitempty"`   // the user wants some traffic outside the tunnel
	PFToken string   `json:"pf_token,omitempty"` // our reference on the enabled firewall
}

const (
	pfctl = "/sbin/pfctl"
	// macOS evaluates every anchor below com.apple, so /etc/pf.conf stays untouched.
	pfAnchor = "com.apple/hedioum"
	// The engine runs in a group of its own, unused by macOS, so that the lock can tell
	// its direct connections from those of every other root process.
	engineGroup = 61953
	// serviceUID is the user the service (helper, launchd daemon) runs as: root.
	serviceUID = 0
)

// NewLock keeps its state in dir.
func NewLock(dir string) *Lock {
	return &Lock{run: runCommand, file: filepath.Join(dir, "lock.json")}
}

// State returns the lock in force, if any.
func (l *Lock) State() (lockState, bool) {
	var s lockState
	b, err := os.ReadFile(l.file)
	if err != nil {
		return s, false
	}
	_ = json.Unmarshal(b, &s) // damaged: still locked, with nothing known about it
	return s, true
}

// rules is the firewall ruleset. "no state" makes each packet stand for itself, so the
// tunnel's connections opened before the lock keep working.
func (s lockState) rules() string {
	var b strings.Builder
	b.WriteString(`pass out quick on lo0 all no state
pass out quick inet proto udp from any port 68 to any port 67 no state
`)
	if s.Tun != "" { // by full name: macOS does not match a bare "utun"
		fmt.Fprintf(&b, "pass out quick on %s all no state\n", s.Tun)
	}
	v4, v6 := split(s.addrs())
	if len(v4) > 0 {
		fmt.Fprintf(&b, "pass out quick inet proto tcp from any to { %s } no state\n", strings.Join(v4, " "))
	}
	if len(v6) > 0 {
		fmt.Fprintf(&b, "pass out quick inet6 proto tcp from any to { %s } no state\n", strings.Join(v6, " "))
	}
	// The direct route's addresses while another is in use: only the service's own
	// connections (the helper dials them for the owner's server changes, as root), so
	// no app of the logged-in user reaches the server outside the tunnel.
	if a4, a6 := split(s.adminOnly()); len(a4)+len(a6) > 0 {
		if len(a4) > 0 {
			fmt.Fprintf(&b, "pass out quick inet proto tcp from any to { %s } user %d no state\n", strings.Join(a4, " "), serviceUID)
		}
		if len(a6) > 0 {
			fmt.Fprintf(&b, "pass out quick inet6 proto tcp from any to { %s } user %d no state\n", strings.Join(a6, " "), serviceUID)
		}
	}
	if s.Direct { // the engine makes these connections itself
		fmt.Fprintf(&b, "pass out quick inet proto { tcp udp } all group %d no state\n", engineGroup)
	}
	// The home router usually answers DNS; asking it would tell the provider every name.
	b.WriteString(`block return out quick proto { tcp udp } from any to any port { 53 853 }
pass out quick inet from any to { 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16 224.0.0.0/4 255.255.255.255 } no state
pass out quick inet6 from any to { fe80::/10 fc00::/7 ff00::/8 } no state
block return out quick all
`)
	return b.String()
}

// addrs is every address the pipes may reach: Servers, or Server alone in an older file.
func (s lockState) addrs() []netip.Addr {
	list := s.Servers
	if len(list) == 0 {
		list = []string{s.Server}
	}
	var out []netip.Addr
	seen := map[netip.Addr]bool{}
	for _, x := range list {
		if a, err := netip.ParseAddr(x); err == nil && !seen[a.Unmap()] {
			seen[a.Unmap()] = true
			out = append(out, a.Unmap())
		}
	}
	return out
}

// allowed is every address the app's own connections may reach: addrs and Admin.
func (s lockState) allowed() []netip.Addr {
	out := s.addrs()
	seen := map[netip.Addr]bool{}
	for _, a := range out {
		seen[a] = true
	}
	for _, x := range s.Admin {
		if a, err := netip.ParseAddr(x); err == nil && !seen[a.Unmap()] {
			seen[a.Unmap()] = true
			out = append(out, a.Unmap())
		}
	}
	return out
}

// checkAddrs refuses a lock that would let the pipes reach nothing, or something that is
// not one plain address (rules are made of them). Loopback and private addresses are
// what the token names in tests and labs, so they pass.
func (s lockState) checkAddrs() error {
	list := s.Servers
	if len(list) == 0 {
		list = []string{s.Server}
	}
	if len(list) > maxRouteAddrs || len(s.Admin) > maxRouteAddrs {
		return fmt.Errorf("too many server addresses for the lock: %d", len(list)+len(s.Admin))
	}
	for _, x := range append(append([]string(nil), list...), s.Admin...) {
		a, err := netip.ParseAddr(x)
		if a = a.Unmap(); err != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() {
			return fmt.Errorf("no usable server address for the lock: %q", x)
		}
	}
	return nil
}

// v4 and v6 are the addresses of each family, as rule text.
func (s lockState) byFamily() (v4, v6 []string) { return split(s.allowed()) }

// split sorts addresses by family, as strings.
func split(list []netip.Addr) (v4, v6 []string) {
	for _, a := range list {
		if a.Is4() {
			v4 = append(v4, a.String())
		} else {
			v6 = append(v6, a.String())
		}
	}
	return v4, v6
}

// adminOnly is the Admin addresses that are not also the route's in use.
func (s lockState) adminOnly() []netip.Addr {
	route := map[netip.Addr]bool{}
	for _, a := range s.addrs() {
		route[a] = true
	}
	var out []netip.Addr
	for _, a := range s.allowed() {
		if !route[a] {
			out = append(out, a)
		}
	}
	return out
}

// same reports whether o is the lock s describes.
func (s lockState) same(o lockState) bool {
	return s.ServerID == o.ServerID && s.Tun == o.Tun && s.Direct == o.Direct && s.PFToken == o.PFToken &&
		s.Route == o.Route && fmt.Sprint(s.allowed()) == fmt.Sprint(o.allowed())
}

var tunName = regexp.MustCompile(`^utun[0-9]{1,4}$`)

// Close blocks everything but the tunnel s describes. Calling it again replaces the rules
// without a gap.
func (l *Lock) Close(s lockState) error {
	if err := s.checkAddrs(); err != nil {
		return err
	}
	if s.Tun != "" && !tunName.MatchString(s.Tun) {
		return fmt.Errorf("unexpected interface name %q", s.Tun)
	}
	old, held := l.State()
	s.PFToken = old.PFToken
	if held && s.same(old) && l.active() {
		return nil
	}
	main, err := l.run("", pfctl, "-s", "rules")
	if err != nil {
		return err
	}
	if !strings.Contains(main, `anchor "com.apple/*"`) {
		return errors.New("this Mac's firewall has a custom configuration without Apple's anchor")
	}
	// Written first: a crash from here on leaves a file that gets the rules removed.
	if err := l.save(s); err != nil {
		return err
	}
	undo := func(err error) error {
		return l.failed(err, old, held, l.Open, func() error {
			_, err := l.run(old.rules(), pfctl, "-a", pfAnchor, "-f", "-")
			return err
		})
	}
	if _, err := l.run(s.rules(), pfctl, "-a", pfAnchor, "-f", "-"); err != nil {
		return undo(err)
	}
	if refs, err := l.run("", pfctl, "-s", "References"); s.PFToken == "" || err != nil || !strings.Contains(refs, s.PFToken) {
		out, err := l.run("", pfctl, "-E")
		if err != nil {
			return undo(err)
		}
		s.PFToken = pfToken(out)
		if err := l.save(s); err != nil {
			return undo(err)
		}
	}
	if !l.active() {
		return undo(errors.New("the firewall did not take the rules"))
	}
	return nil
}

// failed ends a Close that went wrong after it wrote the new state. With no lock before,
// the half-made rules go, as before the call. With a lock before, that lock stays (restore
// puts its rules back where the change was not one atomic step): a failed move never
// opens the network, so the kill switch fails closed. open is the platform's Open.
func (l *Lock) failed(err error, old lockState, held bool, open, restore func() error) error {
	if !held {
		return errors.Join(err, open())
	}
	if restore != nil {
		err = errors.Join(err, restore())
	}
	return errors.Join(err, l.save(old))
}

func (l *Lock) save(s lockState) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeFileAtomic(l.file, b, 0o600)
}

// active reports whether the firewall is on and holds our rules.
func (l *Lock) active() bool {
	info, err := l.run("", pfctl, "-s", "info")
	if err != nil || !strings.Contains(info, "Status: Enabled") {
		return false
	}
	rules, err := l.run("", pfctl, "-a", pfAnchor, "-s", "rules")
	return err == nil && strings.Contains(rules, "block return out quick all")
}

func pfToken(out string) string {
	for line := range strings.Lines(out) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == "Token" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Open removes the lock; without one it does nothing.
func (l *Lock) Open() error {
	s, held := l.State()
	if !held {
		return nil
	}
	if _, err := l.run("", pfctl, "-a", pfAnchor, "-F", "rules"); err != nil {
		return err // keep the file, so the next attempt tries again
	}
	if s.PFToken != "" {
		_, _ = l.run("", pfctl, "-X", s.PFToken) // unknown after a reboot
	}
	return removeIfExists(l.file)
}
