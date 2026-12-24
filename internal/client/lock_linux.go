//go:build !android

package client

import (
	"fmt"
	"path/filepath"
	"strings"
)

// linuxLock is the kill switch on Linux: one nftables table of our own, replaced in one
// step, next to whatever firewall the user has. It also holds back containers and virtual
// machines, whose traffic this computer forwards.
type linuxLock struct{ Lock }

const (
	nft      = "nft"
	nftTable = "hedioum_client"
)

func newLinuxLock(dir string) *linuxLock {
	return &linuxLock{Lock{run: runCommand, file: filepath.Join(dir, "lock.json")}}
}

// nftRules is the ruleset for nft. The first two lines make the replacement work whether or
// not the table exists.
func (s lockState) nftRules() string {
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {}\ndelete table inet %s\ntable inet %s {\n", nftTable, nftTable, nftTable)
	b.WriteString("\tchain out {\n\t\ttype filter hook output priority 10; policy accept;\n\t\toifname \"lo\" accept\n")
	if s.Tun != "" {
		fmt.Fprintf(&b, "\t\toifname \"%s\" accept\n", s.Tun)
	}
	v4, v6 := s.byFamily()
	if len(v4) > 0 {
		fmt.Fprintf(&b, "\t\tmeta mark %#x ip daddr { %s } meta l4proto tcp accept\n", pipeMark, strings.Join(v4, ", "))
	}
	if len(v6) > 0 {
		fmt.Fprintf(&b, "\t\tmeta mark %#x ip6 daddr { %s } meta l4proto tcp accept\n", pipeMark, strings.Join(v6, ", "))
	}
	if s.Direct { // the engine makes these connections itself
		fmt.Fprintf(&b, "\t\tmeta mark %#x meta nfproto ipv4 meta l4proto { tcp, udp } accept\n", pipeMark)
	}
	b.WriteString("\t\tudp sport 68 udp dport 67 accept\n\t\tjump rest\n\t}\n")
	b.WriteString("\tchain forward {\n\t\ttype filter hook forward priority 10; policy accept;\n")
	if s.Tun != "" {
		fmt.Fprintf(&b, "\t\toifname \"%s\" accept\n\t\tiifname \"%s\" accept\n", s.Tun, s.Tun)
	}
	// The home router usually answers DNS; asking it would tell the provider every name.
	b.WriteString(`		jump rest
	}
	chain rest {
		meta l4proto { tcp, udp } th dport { 53, 853 } reject
		ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 224.0.0.0/4, 255.255.255.255 } accept
		ip6 daddr { fe80::/10, fc00::/7, ff00::/8 } accept
		meta l4proto tcp reject with tcp reset
		reject
	}
}
`)
	return b.String()
}

// Close blocks everything but the tunnel s describes. Calling it again replaces the rules
// without a gap.
func (l *linuxLock) Close(s lockState) error {
	if err := s.checkAddrs(); err != nil {
		return err
	}
	if s.Tun != "" && s.Tun != tunDevice {
		return fmt.Errorf("unexpected interface name %q", s.Tun)
	}
	old, held := l.State()
	if held && s.same(old) && l.active() {
		return nil
	}
	// Written first: a crash from here on leaves a file that gets the rules removed.
	if err := l.save(s); err != nil {
		return err
	}
	// nft -f is one transaction: when it fails, the rules before it are still in force.
	if _, err := l.run(s.nftRules(), nft, "-f", "-"); err != nil {
		return l.failed(err, old, held, l.Open, nil)
	}
	return nil
}

func (l *linuxLock) active() bool {
	_, err := l.run("", nft, "list", "table", "inet", nftTable)
	return err == nil
}

// Open removes the lock; without one it does nothing.
func (l *linuxLock) Open() error {
	if _, held := l.State(); !held {
		return nil
	}
	if _, err := l.run("", nft, "delete", "table", "inet", nftTable); err != nil && l.active() {
		return err // keep the file, so the next attempt tries again
	}
	return removeIfExists(l.file)
}
