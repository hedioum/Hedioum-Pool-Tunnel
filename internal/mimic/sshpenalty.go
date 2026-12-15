package mimic

import (
	"net"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
)

// SSHPenalty does for the SSH mimic what sshd's PerSourcePenalties (OpenSSH
// 9.8+) does for direct clients. Every stranger the mimic hands to sshd reaches
// it from 127.0.0.1, which must be exempt from sshd's own penalties (or sshd
// would soon refuse every forwarded connection), so the mimic keeps the score
// per real source instead, with sshd's default weights: 1 s for a connection
// that did not try to log in, 5 s for one that did, enforced once a source has
// 15 s, for at most 10 minutes, decaying as time passes. A penalized source
// gets what sshd sends it ("Not allowed at this time", then a close) before
// any banner. Sources that authenticated as a hub recently are never penalized.
//
// The mimic cannot see inside sshd's encryption, so it judges a connection by
// size and length: under 3 KB from the client (a banner grab, a scanner's
// KEXINIT) scores as "no login attempt"; more than that (a full key exchange,
// then authentication) as a failed login when the connection ended within a
// minute, as a guesser's does after its tries; a longer one is most likely an
// admin's session and scores nothing. Limits: a guesser whose key exchange is
// smaller than OpenSSH's (about 3 KB with ML-KEM) scores 1 s per connection, not
// 5 s; a burst of short successful logins (an scp loop) scores like guesses.
// Sources on loopback (a local forwarder without the PROXY protocol, where every
// peer shares one address) are never scored.
type SSHPenalty struct {
	Trusted func(key string) bool // nil: none

	mu  sync.Mutex
	src map[string]*sshPenaltySrc
	now func() time.Time
}

type sshPenaltySrc struct {
	score time.Duration // accrued penalty at last
	last  time.Time
	until time.Time // refused until then
}

const (
	sshPenaltyNoAuth   = 1 * time.Second
	sshPenaltyAuthFail = 5 * time.Second
	sshPenaltyMin      = 15 * time.Second
	sshPenaltyMax      = 600 * time.Second
	sshAuthAttemptSize = 3000             // client bytes after which a login was tried
	sshAdminSession    = 60 * time.Second // a longer session is not scored
	sshPenaltySources  = 65536
)

// sshPenaltyRefusal is what sshd sends a penalized source before closing.
const sshPenaltyRefusal = "Not allowed at this time\r\n"

// NewSSHPenalty returns an empty penalty table.
func NewSSHPenalty(trusted func(key string) bool) *SSHPenalty {
	return &SSHPenalty{Trusted: trusted, src: map[string]*sshPenaltySrc{}, now: time.Now}
}

// penaltyKey returns the source key for addr, or "" for a source that is not
// scored (loopback: a local forwarder shares it with every peer).
func penaltyKey(addr net.Addr) string {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		host = addr.String()
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsLoopback() {
		return ""
	}
	return netx.SourceKey(host)
}

// Refused reports whether a new connection from addr must be refused now.
func (p *SSHPenalty) Refused(addr net.Addr) bool {
	if p == nil || addr == nil {
		return false
	}
	key := penaltyKey(addr)
	if key == "" || (p.Trusted != nil && p.Trusted(key)) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.src[key]
	return s != nil && p.now().Before(s.until)
}

// Record scores a connection from addr that sshd served, by the bytes the
// client sent to sshd and how long the connection lasted.
func (p *SSHPenalty) Record(addr net.Addr, clientBytes int64, lasted time.Duration) {
	if p == nil || addr == nil {
		return
	}
	key := penaltyKey(addr)
	if key == "" || (p.Trusted != nil && p.Trusted(key)) {
		return
	}
	add := sshPenaltyNoAuth
	if clientBytes > sshAuthAttemptSize {
		if lasted >= sshAdminSession {
			return // most likely a real login
		}
		add = sshPenaltyAuthFail
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	s := p.src[key]
	if s == nil {
		if len(p.src) >= sshPenaltySources {
			p.expire(now)
		}
		s = &sshPenaltySrc{last: now}
		p.src[key] = s
	}
	// The score decays by the time passed, as sshd's does.
	if s.score -= now.Sub(s.last); s.score < 0 {
		s.score = 0
	}
	s.last = now
	if s.score += add; s.score > sshPenaltyMax {
		s.score = sshPenaltyMax
	}
	if s.score >= sshPenaltyMin {
		s.until = now.Add(s.score)
	}
}

// expire drops sources whose score has decayed and that are not refused.
// Caller holds mu.
func (p *SSHPenalty) expire(now time.Time) {
	for k, s := range p.src {
		if now.Sub(s.last) >= s.score && !now.Before(s.until) {
			delete(p.src, k)
		}
	}
	if len(p.src) >= sshPenaltySources {
		p.src = map[string]*sshPenaltySrc{} // bounded: forget all rather than grow
	}
}
