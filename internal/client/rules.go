package client

import (
	"bufio"
	_ "embed"
	"encoding/binary"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed data/iran-ipv4.txt
var embeddedIran string

// IPSet answers "is this IPv4 address in the set" over sorted, merged ranges.
type IPSet struct{ ranges [][2]uint32 }

func ip4(a netip.Addr) (uint32, bool) {
	a = a.Unmap()
	if !a.Is4() {
		return 0, false
	}
	b := a.As4()
	return binary.BigEndian.Uint32(b[:]), true
}

// NewIPSet builds a set from prefixes; IPv6 prefixes are ignored.
func NewIPSet(prefixes []netip.Prefix) *IPSet {
	var r [][2]uint32
	for _, p := range prefixes {
		lo, ok := ip4(p.Masked().Addr())
		if !ok {
			continue
		}
		r = append(r, [2]uint32{lo, lo | uint32(uint64(1)<<(32-p.Bits())-1)})
	}
	sort.Slice(r, func(a, b int) bool { return r[a][0] < r[b][0] })
	var out [][2]uint32
	for _, x := range r {
		if n := len(out); n > 0 && uint64(x[0]) <= uint64(out[n-1][1])+1 {
			out[n-1][1] = max(out[n-1][1], x[1])
			continue
		}
		out = append(out, x)
	}
	return &IPSet{out}
}

// Contains reports whether a is in the set.
func (s *IPSet) Contains(a netip.Addr) bool {
	v, ok := ip4(a)
	if !ok || s == nil {
		return false
	}
	i := sort.Search(len(s.ranges), func(i int) bool { return s.ranges[i][1] >= v })
	return i < len(s.ranges) && s.ranges[i][0] <= v
}

// Size is the number of addresses covered.
func (s *IPSet) Size() (n uint64) {
	for _, r := range s.ranges {
		n += uint64(r[1]) - uint64(r[0]) + 1
	}
	return n
}

// ParseIranList reads one CIDR per line and rejects anything that does not look like
// the real Iranian address space: a truncated or hostile list would silently send
// foreign traffic outside the tunnel, or Iranian traffic through it.
func ParseIranList(text string) (*IPSet, error) {
	var ps []netip.Prefix
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		p, err := netip.ParsePrefix(line)
		if err != nil {
			return nil, fmt.Errorf("bad range %q", line)
		}
		if p.Addr().Is4() && p.Bits() < 10 {
			return nil, fmt.Errorf("implausibly large range %q", line)
		}
		ps = append(ps, p)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	set := NewIPSet(ps)
	if n := set.Size(); n < 6<<20 || n > 16<<20 {
		return nil, fmt.Errorf("implausible list: %d addresses", n)
	}
	return set, nil
}

// EmbeddedIran returns the list shipped with the program.
func EmbeddedIran() *IPSet {
	set, err := ParseIranList(embeddedIran)
	if err != nil {
		panic("embedded Iran list: " + err.Error())
	}
	return set
}

// Rules decides which destinations skip the tunnel.
type Rules struct {
	iran    *IPSet // nil when Iran-direct is off
	nets    *IPSet
	domains []string // lower-case, no dots at the ends; each covers its subdomains

	mu      sync.Mutex
	learned map[netip.Addr]time.Time // answers for a user's direct domains
}

// ParseDirectEntry classifies one user exception as an address range or a domain.
func ParseDirectEntry(s string) (netip.Prefix, string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if p, err := netip.ParsePrefix(s); err == nil {
		if !p.Addr().Is4() {
			return netip.Prefix{}, "", fmt.Errorf("%q: only IPv4 is supported", s)
		}
		return p.Masked(), "", nil
	}
	if a, err := netip.ParseAddr(s); err == nil {
		if !a.Is4() {
			return netip.Prefix{}, "", fmt.Errorf("%q: only IPv4 is supported", s)
		}
		return netip.PrefixFrom(a, 32), "", nil
	}
	d := strings.Trim(strings.TrimPrefix(s, "*."), ".")
	if d == "" || len(d) > 253 || strings.Contains(d, "..") {
		return netip.Prefix{}, "", fmt.Errorf("%q is not an address or a domain", s)
	}
	for _, c := range d {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
			return netip.Prefix{}, "", fmt.Errorf("%q is not an address or a domain", s)
		}
	}
	return netip.Prefix{}, d, nil
}

// NewRules builds the rule set. iran is used only when bypassIran is set.
func NewRules(bypassIran bool, iran *IPSet, direct []string) (*Rules, error) {
	r := &Rules{learned: map[netip.Addr]time.Time{}}
	if bypassIran {
		r.iran = iran
	}
	var nets []netip.Prefix
	for _, e := range direct {
		p, d, err := ParseDirectEntry(e)
		if err != nil {
			return nil, err
		}
		if d != "" {
			r.domains = append(r.domains, d)
		} else {
			nets = append(nets, p)
		}
	}
	r.nets = NewIPSet(nets)
	return r, nil
}

// DirectIP reports whether traffic to a goes out of the physical interface.
func (r *Rules) DirectIP(a netip.Addr) bool {
	a = a.Unmap()
	if r.nets.Contains(a) || r.iran.Contains(a) {
		return true
	}
	if len(r.domains) == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return time.Now().Before(r.learned[a])
}

// directDomain reports a user exception covering name.
func (r *Rules) directDomain(name string) bool {
	for _, d := range r.domains {
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return false
}

// iranDomain reports a .ir name while Iran-direct is on.
func (r *Rules) iranDomain(name string) bool {
	return r.iran != nil && strings.HasSuffix(name, ".ir")
}

// learnTTL outlives the DNS TTL on purpose: applications keep using an address well
// after its record expires.
const learnTTL = 6 * time.Hour

func (r *Rules) learn(addrs []netip.Addr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if len(r.learned) > 8192 {
		for a, t := range r.learned {
			if now.After(t) {
				delete(r.learned, a)
			}
		}
	}
	for _, a := range addrs {
		r.learned[a.Unmap()] = now.Add(learnTTL)
	}
}
