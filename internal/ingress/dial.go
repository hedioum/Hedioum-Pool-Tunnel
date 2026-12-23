package ingress

import (
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

// hubYamuxConfig tunes Yamux for high-latency, high-throughput WAN links.
func hubYamuxConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.EnableKeepAlive = false // we run a custom randomized heartbeat
	// A stream's write fails when the pipe's writer cannot take it for this long. On a
	// lossy line (20% retransmits) TCP backs off for many seconds at a time, and
	// yamux's 10 s cut a running upload (the app saw a reset). Pings keep their own
	// 10 s (pool.PingTimeout), so a dead pipe is found as fast as before.
	c.ConnectionWriteTimeout = 45 * time.Second
	c.MaxStreamWindowSize = 16 << 20 // 16MB: headroom for 200-300 Mbps at high RTT
	c.StreamCloseTimeout = 3 * time.Minute
	return c
}

// clientMimicFor builds the client camouflage for an endpoint's mimic type.
// Every implicit-TLS persona shares the plain TLS mimic on its own port (the
// disguise is server-side: the decoy shown to unauthorized probes); the
// ClientHello is the one a real client of that port sends.
func clientMimicFor(ep config.Endpoint, token string) mimic.ClientMimic {
	t, ok := mimic.LookupType(ep.Mimic)
	if !ok {
		return &mimic.SSHClient{Token: token} // unknown type: the legacy default
	}
	tlsClient := &mimic.TLSClient{Token: token, ServerName: ep.ServerName, Profile: t.Hello}
	switch t.Family {
	case mimic.FamilyTLS:
		return tlsClient
	case mimic.FamilySTARTTLS:
		return &mimic.StartTLSClient{Proto: ep.Mimic, TLS: tlsClient}
	default:
		return &mimic.SSHClient{Token: token}
	}
}

// errHandshake: the port opened, but what answered (or cut us off) is not our server.
var errHandshake = errors.New("mimic handshake failed")

// DialEndpoint dials one endpoint: TCP connect, mimic handshake, Yamux client.
// Shared by the pool dialer and the speedtest CLI.
func DialEndpoint(ep config.Endpoint, token string, cfg *yamux.Config) (*yamux.Session, error) {
	return dialEndpoint(ep, token, cfg, nil)
}

func dialEndpoint(ep config.Endpoint, token string, cfg *yamux.Config, seen func([]*x509.Certificate)) (*yamux.Session, error) {
	s, _, err := dialWire(ep, token, cfg, seen, connectTimeout)
	return s, err
}

// dialWire is dialEndpoint that also returns the connection below the session.
func dialWire(ep config.Endpoint, token string, cfg *yamux.Config, seen func([]*x509.Certificate), timeout time.Duration) (*yamux.Session, *pool.WireConn, error) {
	conn, err := dialPhysical(ep.Target, timeout)
	if err != nil {
		return nil, nil, err
	}
	m := clientMimicFor(ep, token)
	switch c := m.(type) {
	case *mimic.TLSClient:
		c.Seen = seen
	case *mimic.StartTLSClient:
		c.TLS.Seen = seen
	}
	secureConn, err := m.Dial(conn)
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("%s %w: %w", ep.Mimic, errHandshake, err)
	}
	// The coalescer joins each yamux header with its body on the way out; the WireConn
	// notes when the server last sent anything. One watches writes, the other reads.
	wire := pool.NewWireConn(netx.CoalesceYamux(secureConn))
	wire.Raw = conn // the health check reads its TCP counters
	session, err := yamux.Client(wire, cfg)
	if err != nil {
		secureConn.Close()
		return nil, nil, err
	}
	return session, wire, nil
}

// ProbeEndpoint dials one endpoint end-to-end (TCP + mimic handshake + yamux) and
// pings it through the tunnel to confirm the egress is actually alive, returning
// the round-trip latency. It tears the probe connection down before returning. The
// `probe` command uses it to report which mimics on a node are reachable and which
// are blocked (wrong port, censored protocol, dead egress).
func ProbeEndpoint(ep config.Endpoint, token string) (time.Duration, error) {
	sess, err := DialEndpoint(ep, token, hubYamuxConfig())
	if err != nil {
		return 0, err
	}
	defer sess.Close()
	return pool.PingWithin(sess, pool.PingTimeout) // real round-trip through the mux -> proves the pipe works
}

// endpointDialer spreads new physical pipes across a node's endpoints with random
// per-node weights (Chaos Mesh v2 — no fixed "10 SSH + 0 others" signature), and
// tracks per-endpoint reachability so a censored entry port (e.g. an ISP that drops
// outbound :22) is detected, skipped, and periodically retried. Each dial races across
// candidate ports, so the tunnel still comes up when some ports are blocked.
type endpointDialer struct {
	node    config.ForeignNode
	cfg     *yamux.Config
	weights []float64

	mu      sync.Mutex
	health  map[string]*epHealth // keyed by endpoint.Target
	cert    certState
	failRun atomic.Int32 // whole dials in a row that found no port working
	born    time.Time    // when the dialer was made (a connect, a route switch)
	pings   pingPolicy   // how its pipes are kept alive
	prefer  string       // the port the next dial tries first (redialHere); under mu
	avoid   string       // the port the next dial tries last (avoidNext); under mu
	// unreachable: for unreachableAfter, every whole dial of a relay route reached no
	// port at all (no handshake began).
	unreachable atomic.Bool
	// silentSince is when that run of whole dials began (0: none); under mu.
	silentSince time.Time
	// refusedSince is when the run of whole dials refused at the handshake by a relay
	// began (0: none); under mu. See freshRetry.
	refusedSince time.Time
}

// connectTimeout bounds one TCP connect of a pipe; relayConnectTimeout a relay's, which
// sits in the same country as the app: a relay that answers no port is found within
// about 20 s (4 ports), and auto moves on (see LocalHub.Unreachable).
const (
	connectTimeout      = 8 * time.Second
	relayConnectTimeout = 5 * time.Second
	// refusedRetryFor is how long a relay route refused at the handshake keeps the
	// short retries (pool.ErrRetrySoon): a key the relay learns a moment later works
	// within about 10 s.
	refusedRetryFor = 5 * time.Minute
	// unreachableAfter is how long a relay route's whole dials must reach no port before
	// it counts as blocked: an instant failure (the relay restarting, the phone moving
	// between networks) does not flip the route at once.
	unreachableAfter = 15 * time.Second
)

type epHealth struct {
	fails         int
	cooldownUntil time.Time
	worked        bool          // the last dial succeeded
	everWorked    bool          // a dial of this dialer succeeded on it once
	reason        string        // why the last one did not, see failureReason
	rtt           time.Duration // quickest heartbeat: a busy pipe answers late
}

const (
	dialMaxAttempts = 4                // candidate ports tried per dial (bounds a down-node stall)
	epFailThreshold = 2                // consecutive fails before an endpoint is cooled down
	epCooldownBase  = 60 * time.Second // first cooldown for a blocked endpoint (doubles per extra fail)
	epCooldownMax   = 10 * time.Minute
	// In its first freshWindow a dialer of a relay route cools a port that refused the handshake for
	// freshCooldown only: a token made a moment ago may not be known yet where it
	// lands (a relay learns a new user within a second of the foreign; the foreign
	// reads its users file twice a second), and a port blocked for real is cooled down
	// properly after the window.
	freshWindow      = 30 * time.Second
	freshCooldown    = 2 * time.Second
	freshCooldownMax = 6 * time.Second
)

// dialRank orders fallback attempts by how likely a port is to be reachable from
// a censored network (see mimic.TypeInfo.DialRank).
func dialRank(m string) int {
	if t, ok := mimic.LookupType(m); ok {
		return t.DialRank
	}
	return 3
}

func newEndpointDialer(node config.ForeignNode) *endpointDialer {
	w := make([]float64, len(node.Endpoints))
	for i := range w {
		w[i] = 0.3 + mrand.Float64() // per-node random bias
	}
	return &endpointDialer{node: node, cfg: hubYamuxConfig(), weights: w, health: map[string]*epHealth{}, born: time.Now(),
		pings: pingPolicy{wait: func() time.Duration { return pingWait() }, failures: pingFailuresToClose}}
}

// attemptOrder returns the endpoints to try for one dial, best-first: a weighted-
// random primary pick among currently-reachable endpoints (for mimic diversity), then
// the remaining reachable endpoints in innocuous-port-first order, then any
// cooling-down endpoints as a last resort. Capped at dialMaxAttempts.
func (d *endpointDialer) attemptOrder() []config.Endpoint {
	eps := d.node.Endpoints
	if len(eps) <= 1 {
		return eps
	}
	now := time.Now()
	d.mu.Lock()
	var reachable, cooling []int
	for i, ep := range eps {
		if h := d.health[ep.Target]; h != nil && h.cooldownUntil.After(now) {
			cooling = append(cooling, i)
		} else {
			reachable = append(reachable, i)
		}
	}
	prefer, avoid := d.prefer, d.avoid
	d.prefer, d.avoid = "", ""
	d.mu.Unlock()
	if i := slices.IndexFunc(reachable, func(i int) bool { return eps[i].Target == avoid }); i >= 0 && len(reachable) > 1 {
		cooling = append([]int{reachable[i]}, cooling...) // still tried, after the others
		reachable = slices.Delete(reachable, i, i+1)
	}

	pool := reachable
	if len(pool) == 0 { // everything cooled down — try anyway, the block may have lifted
		pool, cooling = cooling, nil
	}

	primary := d.weightedPick(pool)
	for _, i := range pool {
		if prefer != "" && eps[i].Target == prefer {
			primary = i // a pipe replaced for a bad path comes back where it was
		}
	}
	seen := map[int]bool{primary: true}
	order := []int{primary}

	rest := append([]int(nil), pool...)
	sort.SliceStable(rest, func(a, b int) bool {
		return dialRank(eps[rest[a]].Mimic) < dialRank(eps[rest[b]].Mimic)
	})
	for _, i := range rest {
		if !seen[i] {
			order = append(order, i)
			seen[i] = true
		}
	}
	order = append(order, cooling...)
	if len(order) > dialMaxAttempts {
		order = order[:dialMaxAttempts]
	}
	out := make([]config.Endpoint, len(order))
	for i, idx := range order {
		out[i] = eps[idx]
	}
	return out
}

// weightedPick returns a weighted-random index from the candidate indices.
func (d *endpointDialer) weightedPick(cand []int) int {
	if len(cand) == 1 {
		return cand[0]
	}
	total := 0.0
	for _, i := range cand {
		total += d.weights[i]
	}
	r := mrand.Float64() * total
	for _, i := range cand {
		if r -= d.weights[i]; r <= 0 {
			return i
		}
	}
	return cand[len(cand)-1]
}

func (d *endpointDialer) recordSuccess(target string) {
	d.mu.Lock()
	h := d.healthLocked(target)
	h.fails, h.cooldownUntil = 0, time.Time{}
	h.worked, h.everWorked, h.reason = true, true, ""
	d.mu.Unlock()
}

// avoidNext makes the next dial try another port than target first (a probe of
// whether another port does better, see pool.probeBetter).
func (d *endpointDialer) avoidNext(target string) {
	d.mu.Lock()
	d.prefer, d.avoid = "", target
	d.mu.Unlock()
}

// redialHere makes target the first port of the next dial: a pipe the pool replaced
// for a bad path comes back on the same port and mimic, so the replacement tells an
// observer nothing new (see pool/health.go).
func (d *endpointDialer) redialHere(target string) {
	d.mu.Lock()
	d.prefer = target
	d.mu.Unlock()
}

// outageOver lifts the cooldown of every port that worked before, once a dial works
// again after whole dials failed: their failures were the server's outage, not a block.
// Without this every redial lands on the one port that answered first, and all the
// pipes share one mimic until the cooldowns run out (up to epCooldownMax). A port that
// was blocked meanwhile fails once more and is cooled again.
func (d *endpointDialer) outageOver(target string) {
	d.mu.Lock()
	for t, h := range d.health {
		if t != target && h.everWorked && h.fails > 0 {
			h.fails, h.cooldownUntil = 0, time.Time{}
		}
	}
	d.mu.Unlock()
}

func (d *endpointDialer) recordRTT(target string, rtt time.Duration) {
	d.mu.Lock()
	if h := d.healthLocked(target); h.rtt == 0 || rtt < h.rtt {
		h.rtt = rtt
	}
	d.mu.Unlock()
}

// healthLocked returns the record of target, creating it. Caller holds d.mu.
func (d *endpointDialer) healthLocked(target string) *epHealth {
	h := d.health[target]
	if h == nil {
		h = &epHealth{}
		d.health[target] = h
	}
	return h
}

func (d *endpointDialer) recordFailure(target string, err error) {
	d.mu.Lock()
	h := d.healthLocked(target)
	h.fails++
	h.worked, h.reason = false, failureReason(err)
	if h.fails >= epFailThreshold {
		back := epCooldownBase << uint(h.fails-epFailThreshold)
		if back <= 0 || back > epCooldownMax {
			back = epCooldownMax
		}
		if h.reason == "handshake" && d.node.E2EKey != "" && time.Since(d.born) < freshWindow {
			// 2 s, 4 s, then 6 s, each ±25%: a few logins in the window, not a burst.
			back = min(freshCooldown<<uint(min(h.fails-epFailThreshold, 2)), freshCooldownMax)
			back += time.Duration(mrand.Int64N(int64(back)/2)) - back/4
		}
		h.cooldownUntil = time.Now().Add(back)
	}
	d.mu.Unlock()
}

// dial establishes one physical pipe, racing across candidate ports so a censored
// entry port does not stop the tunnel from coming up. The first port that completes
// the mimic handshake wins; failures cool the port down so it is skipped next time.
func (d *endpointDialer) dial() (*yamux.Session, string, error) {
	var lastErr error
	timeout := connectTimeout
	if d.node.E2EKey != "" {
		timeout = relayConnectTimeout
	}
	order := d.attemptOrder()
	reached, refused := false, len(order) > 0
	began := time.Now()
	for _, ep := range order {
		session, wire, err := dialWire(ep, d.node.AuthToken, d.cfg, d.certSeen(ep.ServerName), timeout)
		if err != nil {
			d.recordFailure(ep.Target, err)
			slog.Warn("pipe dial failed", "node", d.node.Alias, "mimic", ep.Mimic, "target", ep.Target, "err", err)
			lastErr = err
			why := failureReason(err)
			reached = reached || why == "handshake"
			refused = refused && why == "handshake"
			continue
		}
		d.unreachable.Store(false)
		d.mu.Lock()
		d.refusedSince, d.silentSince = time.Time{}, time.Time{}
		d.mu.Unlock()
		d.recordSuccess(ep.Target)
		if d.failRun.Swap(0) > 0 {
			d.outageOver(ep.Target)
		}
		key := d.node.AuthToken
		if d.node.DeviceKey != "" {
			key = d.node.DeviceKey
		}
		if d.node.E2EKey == "" {
			nameDevice(session, key) // through a relay the device id rides inside each stream
		}
		pool.TrackWire(session, wire)
		slog.Info("pipe established", "node", d.node.Alias, "mimic", ep.Mimic, "target", ep.Target)
		target := ep.Target
		wire.OnBad = func() { d.redialHere(target) }
		wire.OnProbe = func() { d.avoidNext(target) }
		go keepAliveWith(session, wire, func(rtt time.Duration) { d.recordRTT(target, rtt) }, d.pings)
		return session, ep.Mimic, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("node %q has no endpoints to dial", d.node.Alias)
	}
	d.failRun.Add(1)
	// Every port tried and none began a handshake: the route is unreachable (blocked),
	// not slow; auto need not wait for more dials (LocalHub.Unreachable).
	d.markSilent(!reached && len(order) >= min(len(d.node.Endpoints), dialMaxAttempts), began)
	if refused && d.node.E2EKey != "" && d.freshRetry(time.Now()) {
		lastErr = fmt.Errorf("%w: %w", pool.ErrRetrySoon, lastErr)
	}
	return nil, "", lastErr
}

// markSilent notes whether a whole dial that began at began reached no port, and marks
// a relay route unreachable once such dials went on for unreachableAfter.
func (d *endpointDialer) markSilent(silent bool, began time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !silent || d.node.E2EKey == "" {
		d.silentSince = time.Time{}
		d.unreachable.Store(false)
		return
	}
	if d.silentSince.IsZero() {
		d.silentSince = began
	}
	d.unreachable.Store(time.Since(d.silentSince) >= unreachableAfter)
}

// freshRetry reports whether a relay route whose every port refused the handshake gets
// the short retries: during the first refusedRetryFor of the run.
func (d *endpointDialer) freshRetry(now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refusedSince.IsZero() {
		d.refusedSince = now
	}
	return now.Sub(d.refusedSince) < refusedRetryFor
}

// pingWait is the pause between two pings: 20-45 s, drawn each time.
var pingWait = func() time.Duration { return time.Duration(mrand.IntN(26)+20) * time.Second }

// pingFailuresToClose is how many pings in a row must fail, with no byte
// arriving meanwhile, before the hub closes a pipe.
const pingFailuresToClose = 3

// relayPingWait and relayPingFailures keep a relay's pipes to its foreign: pinged
// every 10-15 s, a ping unanswered after relayPingTimeout failed, the next one 3-5 s
// later, and closed after two failed pings with nothing received, so a foreign that
// went away shows as down (no pipes) within about 35 s, and the streams of the apps
// fail at once instead of going into a dead pipe. A relay's pipes carry every user's
// traffic, so the pings hide among it.
var relayPingWait = func() time.Duration { return time.Duration(10000+mrand.IntN(5001)) * time.Millisecond }

// relayPingRetry is the wait before the ping after a failed one.
var relayPingRetry = func() time.Duration { return time.Duration(3000+mrand.IntN(2001)) * time.Millisecond }

const (
	relayPingFailures = 2
	relayPingTimeout  = 6 * time.Second
)

// pingPolicy is how often a dialer's pipes are pinged and how many failed pings in a
// row close one.
type pingPolicy struct {
	wait     func() time.Duration
	failures int
	timeout  time.Duration        // a ping unanswered by then failed (0: pool.PingTimeout)
	retry    func() time.Duration // the wait after a failed ping (nil: wait)
}

// ping is one ping of s, given up after p.timeout.
func (p pingPolicy) ping(s *yamux.Session) (time.Duration, error) {
	if p.timeout <= 0 {
		return pool.PingWithin(s, pool.PingTimeout)
	}
	return pool.PingWithin(s, p.timeout)
}

// lastReader tells when a pipe's connection last received data (pool.WireConn).
type lastReader interface{ LastRead() time.Time }

// keepAlive sends a randomized-interval Yamux ping to evade DPI periodicity
// checks, reports each answered ping's round trip to measured, and closes a pipe
// that is dead (black-holed, or dropped without a FIN) so the pool stops using it
// before the kernel gives up on it. A ping can time out on a throttled but working
// link (yamux waits 10 s), so a pipe is closed only after pingFailuresToClose
// failed pings in a row with no byte received since the first of them: any byte
// from the foreign counts as liveness. A dead pipe is then closed after about
// 1-2.5 minutes. act may be nil: then only the pings count.
func keepAlive(s *yamux.Session, act lastReader, measured func(time.Duration)) {
	keepAliveWith(s, act, measured, pingPolicy{wait: pingWait, failures: pingFailuresToClose})
}

// keepAliveWith is keepAlive with the pings of p.
func keepAliveWith(s *yamux.Session, act lastReader, measured func(time.Duration), p pingPolicy) {
	failures := 0
	var since time.Time // when the run of failed pings started
	for {
		if s.IsClosed() {
			return
		}
		if failures > 0 && p.retry != nil {
			time.Sleep(p.retry())
		} else {
			time.Sleep(p.wait())
		}
		start := time.Now()
		rtt, err := p.ping(s)
		if err == nil {
			failures = 0
			measured(rtt)
			continue
		}
		if act != nil && act.LastRead().After(start) {
			failures = 0 // slow, not dead: data arrived while we waited
			continue
		}
		if failures == 0 {
			since = start
		}
		failures++
		if act != nil && act.LastRead().After(since) {
			failures = 1 // data arrived during the run: start counting again
			since = start
		}
		if failures >= p.failures {
			_ = s.Close()
			return
		}
	}
}
