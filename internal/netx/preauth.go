package netx

import (
	"net"
	"sync"
	"time"
)

// PreAuth bounds the connections one listener holds before they authenticate
// (TLS handshake, tunnel auth, or a decoy dialogue) without ever refusing a new
// one. When the budget is full, a new connection evicts an old one instead, as
// sshd's MaxStartups drops at random rather than locking the port: a flood of
// held connections then only shortens its own hold time, and a hub's fresh
// handshake still gets through.
//
// The victim is the oldest connection of the source that holds the most slots
// (an IPv6 source counts per /64, the smallest block one customer gets), so one
// heavy source pays for its own load. Connections younger than MinAge are never
// evicted while others exist: a burst of new dials (one hub opens a pool of
// pipes at once) is admitted over the budget, up to a hard ceiling, rather than
// killed mid-handshake. Sources that authenticated recently are evicted last.
type PreAuth struct {
	mu      sync.Mutex
	max     int // budget: eviction starts above it
	hard    int // ceiling: the oldest connection goes even if young
	minAge  time.Duration
	n       int
	seq     uint64
	bySrc   map[string]*srcSlots
	trusted *TrustSet
	now     func() time.Time
}

type srcSlots struct {
	entries []*preAuthEntry // oldest first
}

type preAuthEntry struct {
	seq   uint64
	key   string
	conn  net.Conn
	start time.Time
	gone  bool
}

const (
	preAuthMinAge     = 3 * time.Second
	preAuthTrustTTL   = time.Hour
	preAuthMaxTrusted = 4096
)

// NewPreAuth returns a pre-auth budget of max connections for one listener. The
// hard ceiling for bursts of young connections is max + max/4. trusted (shared
// by all listeners; nil = none) lists sources that authenticated recently.
func NewPreAuth(max int, trusted *TrustSet) *PreAuth {
	if trusted == nil {
		trusted = NewTrustSet()
	}
	return &PreAuth{
		max:     max,
		hard:    max + max/4,
		minAge:  preAuthMinAge,
		bySrc:   map[string]*srcSlots{},
		trusted: trusted,
		now:     time.Now,
	}
}

// SourceKey is the accounting key for a peer address: the IPv4 address, or the
// /64 of an IPv6 address. "" (unknown, or every peer behind one proxy) is a
// single source.
func SourceKey(ip string) string {
	p := net.ParseIP(ip)
	if p == nil {
		return ip
	}
	if v4 := p.To4(); v4 != nil {
		return v4.String()
	}
	return p.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// Admit registers conn from key and returns its release func (idempotent; call
// it when the connection authenticates or ends). It may close older
// connections to make room; it never refuses conn.
func (p *PreAuth) Admit(key string, conn net.Conn) func() {
	p.mu.Lock()
	now := p.now()
	for p.n >= p.max {
		victim := p.pickVictim(now)
		if victim == nil {
			break // only young connections and below the ceiling: admit over budget
		}
		p.remove(victim)
		victim.conn.Close()
	}
	p.seq++
	e := &preAuthEntry{seq: p.seq, key: key, conn: conn, start: now}
	s := p.bySrc[key]
	if s == nil {
		s = &srcSlots{}
		p.bySrc[key] = s
	}
	s.entries = append(s.entries, e)
	p.n++
	p.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			p.mu.Lock()
			if !e.gone {
				p.remove(e)
			}
			p.mu.Unlock()
		})
	}
}

// TrustSet remembers the sources (SourceKey) that authenticated in the last
// hour. It is safe for concurrent use.
type TrustSet struct {
	mu  sync.Mutex
	m   map[string]time.Time
	now func() time.Time
}

// NewTrustSet returns an empty set.
func NewTrustSet() *TrustSet { return &TrustSet{m: map[string]time.Time{}, now: time.Now} }

// Add marks key as a source that authenticated now.
func (t *TrustSet) Add(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if _, ok := t.m[key]; !ok && len(t.m) >= preAuthMaxTrusted {
		for k, at := range t.m {
			if now.Sub(at) > preAuthTrustTTL {
				delete(t.m, k)
			}
		}
		if len(t.m) >= preAuthMaxTrusted {
			return
		}
	}
	t.m[key] = now
}

// Has reports whether key authenticated within the last hour.
func (t *TrustSet) Has(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	at, ok := t.m[key]
	return ok && t.now().Sub(at) <= preAuthTrustTTL
}

// pickVictim returns the connection to evict, or nil to admit over budget.
// Within its source the victim is always the oldest connection.
// Caller holds mu.
func (p *PreAuth) pickVictim(now time.Time) *preAuthEntry {
	// Heaviest untrusted source first, then heaviest trusted; within a source
	// the oldest connection, if it is old enough.
	var best *preAuthEntry
	bestN, bestTrusted := -1, true
	for key, s := range p.bySrc {
		e := s.entries[0]
		if now.Sub(e.start) < p.minAge {
			continue
		}
		tr := p.trusted.Has(key)
		n := len(s.entries)
		if best == nil || (bestTrusted && !tr) || (tr == bestTrusted && n > bestN) {
			best, bestN, bestTrusted = e, n, tr
		}
	}
	if best != nil {
		return best
	}
	if p.n >= p.hard {
		return p.ceilingVictim()
	}
	return nil
}

// heavySource is how many connections one source may hold before it, rather
// than the oldest stranger, pays at the ceiling: more than a hub's whole pool
// to one foreign (40 pipes) opened at once.
const heavySource = 64

// ceilingVictim picks the victim when the ceiling is reached and every
// connection is young (a fast flood). Source and trust still decide: a source
// holding more than heavySource connections loses its oldest one (a flood from
// one address pays for itself); otherwise the oldest connection of a source
// that has not authenticated recently goes (a flood from many addresses ages
// out before a hub's fresh burst); a recently authenticated source loses a
// connection only when no other source holds one. Caller holds mu.
func (p *PreAuth) ceilingVictim() *preAuthEntry {
	var heavy, oldestUntrusted, oldest *preAuthEntry
	heavyN := heavySource
	for key, s := range p.bySrc {
		e := s.entries[0]
		if oldest == nil || e.seq < oldest.seq {
			oldest = e
		}
		if p.trusted.Has(key) {
			continue
		}
		if n := len(s.entries); n > heavyN {
			heavy, heavyN = e, n
		}
		if oldestUntrusted == nil || e.seq < oldestUntrusted.seq {
			oldestUntrusted = e
		}
	}
	switch {
	case heavy != nil:
		return heavy
	case oldestUntrusted != nil:
		return oldestUntrusted
	}
	return oldest
}

// remove drops e from the table. Caller holds mu.
func (p *PreAuth) remove(e *preAuthEntry) {
	e.gone = true
	s := p.bySrc[e.key]
	for i, x := range s.entries {
		if x == e {
			s.entries = append(s.entries[:i], s.entries[i+1:]...)
			break
		}
	}
	if len(s.entries) == 0 {
		delete(p.bySrc, e.key)
	}
	p.n--
}

// InUse returns the number of connections held (for tests and logs).
func (p *PreAuth) InUse() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}
