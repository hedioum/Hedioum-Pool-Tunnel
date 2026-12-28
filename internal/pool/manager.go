package pool

import (
	"errors"
	"log/slog"
	"math"
	"math/rand"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

const (
	// DefaultMinConns is a hub's warm pool when its configuration names none. Kept
	// small: every pipe is one more long flow to the same server.
	DefaultMinConns = 6
	healthCheckFreq = 10 * time.Second

	// Draining grace: a pipe whose streams still move data (a download, a call, a chat
	// socket that sends now and then) is never force-closed before the hard ceiling —
	// new traffic already uses fresh pipes, so the retiring pipe just finishes its
	// existing streams. Only an empty pipe, or one on which no byte moved for this
	// long, closes early; the hard ceiling is a final backstop against a stream that
	// lingers forever (which would otherwise leak file descriptors).
	drainSoftGrace   = 90 * time.Second
	drainHardCeiling = 30 * time.Minute
	// maxTotalFactor caps total sessions (active + draining) at this multiple of
	// maxConnections, so draining pipes can never grow unbounded. Kept tight (2×) so
	// the connection count to one egress IP stays modest (traffic-analysis stealth).
	// At the cap, a fresh active pipe evicts the oldest drainer rather than starving.
	maxTotalFactor = 2
)

// shouldCloseDraining decides whether a draining pipe may be closed now. It never
// cuts an actively-transferring stream before the hard ceiling: a clean pipe (no
// streams) closes immediately, an idle one after a short grace, and any pipe at the
// hard ceiling. This is what lets a user's in-flight download/call finish on its
// (retiring) pipe while all new traffic seamlessly moves to fresh pipes.
func shouldCloseDraining(streams int, drainedFor time.Duration, idle bool) bool {
	if streams == 0 {
		return true
	}
	if idle && drainedFor > drainSoftGrace {
		return true
	}
	return drainedFor > drainHardCeiling
}

// DialFunc creates a new authenticated physical connection and reports which mimic
// type it used, so the pool can apply the protocol-aware retirement policy.
type DialFunc func() (*yamux.Session, string, error)

// PoolStats holds real-time telemetry data for the interactive dashboard.
type PoolStats struct {
	ActiveConns   int
	DrainingConns int
	TotalMbps     float64 // over the last health check, in the units of the per-pipe cap
}

// NodePool manages an auto-scaling pool of Yamux sessions to a single foreign server.
type NodePool struct {
	Alias          string
	label          string // "tcp" or "udp" — which sub-pool, for observability in logs
	TargetIP       string
	minConnections int
	maxConnections int
	baseLimitMbps  int
	jitterMbps     int
	dialer         DialFunc
	lifecycle      LifecyclePolicy
	sessions       []*YamuxSession
	mu             sync.RWMutex
	currentMbps    atomic.Uint64 // math.Float64bits of the pool's total, for the dashboard
	shutdown       chan struct{}
	gate           *dialGate    // shared with the server's other sub-pool (gate.go)
	adaptive       bool         // see adaptive.go
	dialing        atomic.Int32 // dials in flight
	lost           func()       // adaptive mode: a pipe stopped answering
	watch          *stallLog    // adaptive TCP pool: logs streams that stand still (stall.go)
	answers        *Answers     // a client's pools: whether streams hear back (answers.go)
	evaluated      time.Time    // the last health check; only that check touches it
	capAdaptive    bool         // relay upstream: per-pipe caps follow the load (capstep.go)
	healthWatch    bool         // bad pipes are retired (health.go): a relay's and an app's pools
	lossWatch      bool         // flagged pipes are replaced (health.go): every pool
	flagReplaced   []time.Time  // flagged pipes replaced in the last hour
	onDemandAt     []time.Time  // on-demand fresh dials in the last minute (ondemand.go)
	onDemandNext   time.Time    // the next may not start before this
	growNext       time.Time    // growOnLoad adds no pipe before this (watchCaps only)
	fresh          *freshDial   // the on-demand dial under way, if any (ondemand.go)
	dialTook       atomic.Int64 // the recent dial and handshake, smoothed, in ns
	retired        []time.Time  // when health.go replaced a pipe, the last hour; under mu
}

// sizes returns the pool's minimum and maximum active pipes (SetUDPSize changes
// them while the pool runs).
func (np *NodePool) sizes() (minConns, maxConns int) {
	np.mu.RLock()
	defer np.mu.RUnlock()
	return np.minConnections, np.maxConnections
}

// UDP sub-pool sizing. UDP rides a SEPARATE set of (still SSH-masked TCP)
// physical connections so a bulk TCP download cannot head-of-line-block a
// real-time UDP call. Kept small and hidden from user config.
const (
	udpMinConns = 2
	udpMaxConns = 6
)

// nodePools holds the two isolated sub-pools for one foreign node. Both dial the
// same egress over the identical masked TCP transport; they differ only in which
// logical streams (TCP CONNECT vs UDP ASSOCIATE) ride them.
type nodePools struct {
	tcp *NodePool
	udp *NodePool
	// answers, on a client's node only, follows whether its streams hear back.
	answers *Answers
}

// HubManager oversees all active foreign node pools in the Iran Hub.
type HubManager struct {
	pools map[string]*nodePools
	mu    sync.RWMutex
	// wrap, if set, is put on every stream the manager hands out (the inner layer of
	// an app on a relay route).
	wrap func(net.Conn) net.Conn
}

// SetStreamWrap puts wrap on every stream handed out from now on (nil: none).
func (hm *HubManager) SetStreamWrap(wrap func(net.Conn) net.Conn) {
	hm.mu.Lock()
	hm.wrap = wrap
	hm.mu.Unlock()
}

func (hm *HubManager) wrapped(s net.Conn, err error) (net.Conn, error) {
	if err != nil {
		return nil, err
	}
	hm.mu.RLock()
	w := hm.wrap
	hm.mu.RUnlock()
	if w != nil {
		return w(s), nil
	}
	return s, nil
}

// NewHubManager initializes the global pool manager for the Iran relay node.
func NewHubManager() *HubManager {
	return &HubManager{
		pools: make(map[string]*nodePools),
	}
}

// newNodePool builds and starts a monitored connection pool.
func newNodePool(cfg config.ForeignNode, label string, minConns, maxConns int, dialer DialFunc, lifecycle LifecyclePolicy, gate *dialGate, lost func(), answers ...*Answers) *NodePool {
	pool := &NodePool{
		Alias:          cfg.Alias,
		label:          label,
		TargetIP:       cfg.TargetIP,
		minConnections: minConns,
		maxConnections: maxConns,
		baseLimitMbps:  cfg.BandwidthLimitMbps,
		jitterMbps:     cfg.BandwidthJitterMbps,
		dialer:         dialer,
		lifecycle:      lifecycle,
		lossWatch:      dialer != nil,
		sessions:       make([]*YamuxSession, 0, maxConns),
		shutdown:       make(chan struct{}),
		gate:           gate,
		adaptive:       lost != nil,
		lost:           lost,
	}
	if pool.adaptive && label == "tcp" {
		pool.watch = newStallLog(cfg.Alias, label)
	}
	if len(answers) > 0 {
		pool.answers = answers[0]
	}
	if cfg.AdaptiveMbps && !pool.adaptive && cfg.BandwidthLimitMbps >= 0 {
		// Every pipe starts at the first step of the ladder, whatever the node says.
		pool.capAdaptive = true
		pool.baseLimitMbps, pool.jitterMbps = CapLadder[0].Base, CapLadder[0].Jitter
		go pool.watchCaps()
	}
	go pool.monitorAndScale() // dedicated watchdog for this pool
	return pool
}

// RegisterNode provisions the isolated TCP and UDP sub-pools for a foreign server.
func (hm *HubManager) RegisterNode(cfg config.ForeignNode, dialer DialFunc) {
	hm.mu.Lock()
	defer hm.mu.Unlock()

	minConns := cfg.MinConnections
	if minConns < 1 {
		minConns = DefaultMinConns
	}
	maxConns := cfg.MaxConnections
	if maxConns < minConns {
		maxConns = minConns + 5 // Ensure max is always reasonably higher than min
	}

	// Per-server lifecycle personality, seeded from this node's secret auth token:
	// each server churns with different aggregate statistics, unguessable from outside.
	lifecycle := NewLifecyclePolicy(cfg.AuthToken)
	gate := newDialGate(hubDialSlots, hubDialMaxWait)

	hm.pools[cfg.Alias] = &nodePools{
		tcp: newNodePool(cfg, "tcp", minConns, maxConns, dialer, lifecycle, gate, nil),
		udp: newNodePool(cfg, "udp", udpMinConns, udpMaxConns, dialer, lifecycle, gate, nil),
	}
}

// RegisterNodeSized is RegisterNode with an explicit UDP sub-pool size and adaptive
// pools (see adaptive.go), for a client with a single user.
func (hm *HubManager) RegisterNodeSized(cfg config.ForeignNode, dialer DialFunc, udpMin, udpMax int) {
	lifecycle := NewLifecyclePolicy(cfg.AuthToken)
	// The sub-pools share one server: an idle pipe of the other one would go on
	// counting as a connection long after the server is gone.
	lost := func() { hm.check(cfg.Alias, stallSuspect) }
	gate := newDialGate(userDialSlots, userDialMaxWait)
	hm.mu.Lock()
	defer hm.mu.Unlock()
	answers := &Answers{}
	hm.pools[cfg.Alias] = &nodePools{
		tcp:     newNodePool(cfg, "tcp", cfg.MinConnections, cfg.MaxConnections, dialer, lifecycle, gate, lost, answers),
		udp:     newNodePool(cfg, "udp", udpMin, udpMax, dialer, lifecycle, gate, lost, answers),
		answers: answers,
	}
	hm.pools[cfg.Alias].watchHealth()
}

// Relay upstream pool sizes (RegisterRelayNode).
const (
	// RelayUDPMax is the most pipes a relay's UDP sub-pool grows to.
	RelayUDPMax = 8
	// relayUsersPerUDPPipe is how many users online add one UDP pipe.
	relayUsersPerUDPPipe = 4
)

// A relay's TCP sub-pool to its foreign (adaptive cap). It keeps RelayTCPIdle pipes when
// idle (or the node's minimum if smaller): a pipe that carries little in its first
// seconds may be marked by a dropper on the path (health.go), so a large idle pool
// would age into marked pipes. It grows under load (growOnLoad) up to RelayTCPMax, or
// the node's maximum if larger.
var RelayTCPIdle = 4

// RelayTCPMax is the most pipes a relay's adaptive TCP sub-pool grows to.
const RelayTCPMax = 24

// RelayUDPPipes is the size of a relay's UDP sub-pool for so many users online:
// one pipe, and one more for every four users, at most RelayUDPMax.
func RelayUDPPipes(users int) int {
	return min(1+max(users, 0)/relayUsersPerUDPPipe, RelayUDPMax)
}

// RegisterRelayNode provisions the sub-pools of a relay's upstream foreign: the hub's
// TCP sub-pool (the per-pipe cap adapts to the load when cfg.AdaptiveMbps), and a UDP
// sub-pool sized by SetUDPSize as users come and go (one pipe to start).
func (hm *HubManager) RegisterRelayNode(cfg config.ForeignNode, dialer DialFunc) {
	minConns := cfg.MinConnections
	if minConns < 1 {
		minConns = DefaultMinConns
	}
	maxConns := cfg.MaxConnections
	if maxConns < minConns {
		maxConns = minConns + 5
	}
	if cfg.AdaptiveMbps {
		minConns, maxConns = min(minConns, RelayTCPIdle), max(maxConns, RelayTCPMax)
	}
	lifecycle := NewLifecyclePolicy(cfg.AuthToken)
	gate := newDialGate(hubDialSlots, hubDialMaxWait)
	udpCfg := cfg
	udpCfg.AdaptiveMbps = false // a call needs no more than the hub's cap
	hm.mu.Lock()
	defer hm.mu.Unlock()
	hm.pools[cfg.Alias] = &nodePools{
		tcp: newNodePool(cfg, "tcp", minConns, maxConns, dialer, lifecycle, gate, nil),
		udp: newNodePool(udpCfg, "udp", RelayUDPPipes(0), RelayUDPMax, dialer, lifecycle, gate, nil),
	}
	hm.pools[cfg.Alias].watchHealth()
}

// watchHealth lets both sub-pools retire bad pipes (health.go).
func (p *nodePools) watchHealth() {
	for _, np := range []*NodePool{p.tcp, p.udp} {
		np.mu.Lock()
		np.healthWatch = true
		np.mu.Unlock()
	}
}

// TCPSizes is the minimum and maximum of a node's TCP sub-pool in force (0, 0: none).
func (hm *HubManager) TCPSizes(nodeAlias string) (minConns, maxConns int) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return 0, 0
	}
	return np.tcp.sizes()
}

// SetUDPSize changes the minimum and maximum of a node's UDP sub-pool. The watchdog
// dials up to the new minimum and lets idle pipes above it drain.
func (hm *HubManager) SetUDPSize(nodeAlias string, minConns, maxConns int) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return
	}
	maxConns = max(maxConns, minConns)
	np.udp.mu.Lock()
	np.udp.minConnections, np.udp.maxConnections = minConns, maxConns
	np.udp.mu.Unlock()
}

// Close stops every pool and closes its connections. The manager is not reusable.
func (hm *HubManager) Close() {
	hm.mu.Lock()
	defer hm.mu.Unlock()
	for alias, np := range hm.pools {
		np.tcp.stop()
		np.udp.stop()
		delete(hm.pools, alias)
	}
}

// stop closes the live connections at once and ends the watchdog. A dial already in
// flight is closed when it completes (see dialOne).
func (np *NodePool) stop() {
	close(np.shutdown)
	np.cleanup()
}

func (np *NodePool) stopped() bool {
	select {
	case <-np.shutdown:
		return true
	default:
		return false
	}
}

// GetStreamTCP returns a least-loaded stream on the node's TCP sub-pool.
func (hm *HubManager) GetStreamTCP(nodeAlias string) (net.Conn, error) {
	return hm.GetStreamTCPFor(nodeAlias, "")
}

// GetStreamUDP returns a least-loaded stream on the node's dedicated UDP sub-pool.
func (hm *HubManager) GetStreamUDP(nodeAlias string) (net.Conn, error) {
	return hm.GetStreamUDPFor(nodeAlias, "")
}

// GetStreamTCPFor is GetStreamTCP for a stream of tag (a relay's user): it prefers
// the pipes that carry the fewest open streams of that tag (see pickFor).
func (hm *HubManager) GetStreamTCPFor(nodeAlias, tag string) (net.Conn, error) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return nil, err
	}
	return hm.wrapped(np.tcp.getStreamFor(tag))
}

// GetStreamControl is GetStreamTCP for a small control stream (a relay's key sync, an
// app's account, version or device question): it never dials a fresh pipe for itself
// (onDemand), so an idle pool does not churn on them.
func (hm *HubManager) GetStreamControl(nodeAlias string) (net.Conn, error) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return nil, err
	}
	return hm.wrapped(np.tcp.getStream("", true))
}

// GetStreamUDPFor is GetStreamUDP for a stream of tag. While the UDP sub-pool has no
// pipe (its first dial failed, or it lost them all) the stream rides a TCP pipe and
// the UDP sub-pool dials at once: a call or a DNS question does not wait for the
// watchdog's next round.
func (hm *HubManager) GetStreamUDPFor(nodeAlias, tag string) (net.Conn, error) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return nil, err
	}
	s, err := np.udp.getStreamFor(tag)
	if err == nil || np.tcp == nil {
		return hm.wrapped(s, err)
	}
	np.udp.kick()
	return hm.wrapped(np.tcp.getStreamFor(tag))
}

func (hm *HubManager) lookup(nodeAlias string) (*nodePools, error) {
	hm.mu.RLock()
	np, exists := hm.pools[nodeAlias]
	hm.mu.RUnlock()
	if !exists {
		return nil, errors.New("foreign node pool not found")
	}
	return np, nil
}

// openTries bounds how many pipes one new stream tries.
const openTries = 3

// getStreamLeastLoaded routes the new logical stream to the active physical connection
// that suits it best (see pick). The stream is opened outside the lock: a pipe whose
// send buffer is full blocks there, and must not hold up streams on the other pipes. A
// pipe that cannot open it (closed meanwhile, or at yamux's stream limit) is skipped and
// the next best tried.
func (np *NodePool) getStreamLeastLoaded() (net.Conn, error) { return np.getStreamFor("") }

// getStreamFor is getStreamLeastLoaded for a stream that counts under tag.
func (np *NodePool) getStreamFor(tag string) (net.Conn, error) { return np.getStream(tag, false) }

// getStream is getStreamFor; a control stream never asks for a fresh pipe.
func (np *NodePool) getStream(tag string, control bool) (net.Conn, error) {
	var tried []*YamuxSession
	if fresh := np.onDemand(tag, control); fresh != nil {
		fresh.asked()
		began := time.Now()
		s, err := fresh.openStreamTagged(tag)
		np.streamOpened(fresh, began)
		if err == nil {
			if np.capAdaptive {
				fresh.recentOpens.Add(1)
			}
			return s, nil
		}
		tried = append(tried, fresh)
	}
	for {
		np.mu.RLock()
		best := np.pickFor(tried, tag)
		np.mu.RUnlock()
		if best == nil {
			return nil, errors.New("no active connections available in the pool")
		}
		best.asked()
		began := time.Now()
		s, err := best.openStreamTagged(tag)
		np.streamOpened(best, began)
		if err == nil {
			if np.capAdaptive {
				best.recentOpens.Add(1)
			}
			return s, nil
		}
		if tried = append(tried, best); len(tried) >= openTries {
			return nil, err
		}
	}
}

// monitorAndScale is the core watchdog evaluating bandwidth, Chaos evasion, and scale dynamics.
func (np *NodePool) monitorAndScale() {
	ticker := time.NewTicker(healthCheckFreq)
	defer ticker.Stop()

	// Initial warmup based on dynamic MinConnections. Neither waits here: the dials run
	// on their own, so the watchdog keeps its rhythm whatever the server does.
	if np.adaptive {
		go np.watchAdaptive()
	} else {
		minConns, _ := np.sizes()
		np.spawnDials(minConns)
	}

	for {
		select {
		case <-np.shutdown:
			np.cleanup()
			return
		case <-ticker.C:
			np.evaluateHealthAndScale()
		}
	}
}

// evaluateHealthAndScale calculates throughput, shifts DPI evasion caps, and executes Scale-Up/Down logic.
func (np *NodePool) evaluateHealthAndScale() {
	np.mu.Lock()
	var retainedSessions []*YamuxSession

	dynamicIdleLimit := time.Duration(rand.Intn(61)+60) * time.Second
	now := time.Now()
	interval := healthCheckFreq.Seconds()
	if !np.evaluated.IsZero() {
		interval = max(now.Sub(np.evaluated).Seconds(), 0.001)
	}
	np.evaluated = now
	needsScaleUp := false
	activeCount := 0
	totalPoolMbps := 0.0

	// 1. Analyze all sessions. A pipe whose path went bad drains first (health.go).
	np.retireBad(now)
	for _, s := range np.sessions {
		if s.IsClosed() {
			slog.Info("purged dead physical connection", "node", np.Alias, "pool", np.label)
			continue
		}

		// The pipe's rate over the last check, in bytes and without rounding: a pipe
		// carrying 900 kbit/s is not idle. mbps is in the cap's units (bytesPerCapMbps).
		bps := float64(s.GetAndResetBytes()) / interval
		mbps := bps / bytesPerCapMbps
		totalPoolMbps += mbps
		if !np.adaptive {
			s.setLoad(bps * 8 / 1e6) // what pick weighs; adaptive pools measure it every second
		}
		// Whether the pipe is idle. A draining pipe closes only once no byte moved on it
		// for the grace: a call, a slow video or a socket an app keeps open between two
		// messages is not idle (see quietFor). An active one is scaled down when it moved
		// almost nothing and got no new stream for a while; an adaptive pool waits for
		// silence there too.
		quiet := s.quietFor(now)
		drainIdle := quiet > drainSoftGrace
		scaleDownIdle := mbps < 1 && s.IdleTime() > dynamicIdleLimit
		if np.adaptive {
			scaleDownIdle = quiet > dynamicIdleLimit
		}

		// Randomize speed limits to evade pattern matching (and update Token Bucket)
		s.UpdateChaosLimit()
		cap := s.CurrentCap()

		if s.IsActive() {
			activeCount++

			// Protocol-aware retirement (the dominant stealth property): a pipe past
			// its randomized lifetime / transfer budget is drained UNCONDITIONALLY —
			// even at the minimum pool size — so the pool churns to a fresh pipe with
			// a new random mimic. The min-connection guarantee below immediately
			// replaces it. SSH rotates on a long (hours) schedule; every other mimic
			// churns fast (minutes / a few GB). Independent random per-connection
			// timers keep retirements staggered, never all at once.
			if s.ShouldRetire() {
				s.SetDraining()
				activeCount--
				slog.Info("retired: lifecycle budget reached", "node", np.Alias, "pool", np.label,
					"mimic", s.mimicType, "age", s.Age().Round(time.Second), "mb", s.CumulativeBytes()/(1024*1024))
			} else {
				// Scale-Up trigger: If this connection is pushing beyond 80% of its Chaos Cap
				if nearCap(mbps, cap) {
					needsScaleUp = true
				}

				// Scale-Down logic: Drop excess connections that are barely moving traffic
				if np.dialer != nil && activeCount > np.minConnections && scaleDownIdle {
					s.SetDraining() // Shift to Draining (Wait for logical streams to drop to zero)
					activeCount--
					slog.Info("scaled down: connection draining (idle/low load)", "node", np.Alias, "pool", np.label)
				}
			}
		} else if s.IsDraining() {
			// Close a draining pipe only when it is safe: empty, idle-past-grace, or at
			// the hard ceiling. An active transfer keeps flowing on its pipe until it
			// finishes — we never cut a live download/call to satisfy retirement.
			streams := s.ActiveStreams()
			drainedFor := s.DrainingFor()
			if shouldCloseDraining(streams, drainedFor, drainIdle) {
				s.Close()
				slog.Info("draining complete: connection closed", "node", np.Alias, "pool", np.label,
					"streams", streams, "drained_for", drainedFor.Round(time.Second))
				continue // Remove from memory
			}
		}

		retainedSessions = append(retainedSessions, s)
	}

	np.sessions = retainedSessions
	np.currentMbps.Store(math.Float64bits(totalPoolMbps))
	np.mu.Unlock()

	// 2. Execute Scale-Up if triggered by heavy load
	if np.adaptive || np.dialer == nil {
		return // the adaptive watchdog or the reverse peer supplies pipes
	}

	// 3. Guarantee baseline availability based on ACTIVE connections only. Draining
	// pipes are "on their way out" and never block replenishment — this is what keeps
	// the pool from starving when retiring pipes are slow to drain (issue #23). Dials
	// still under way count: a slow handshake must not make every tick add more.
	np.mu.RLock()
	currentActive := np.activeCountLocked()
	minConns := np.minConnections
	np.mu.RUnlock()
	dialing := int(np.dialing.Load())

	// Watchdog: a node with zero active pipes is a starved pool — surface it and
	// re-warm (the dials below do the actual healing, paced by the gate).
	if currentActive == 0 {
		slog.Warn("watchdog: pool has no active connections — re-warming", "node", np.Alias, "pool", np.label)
	}
	switch {
	case currentActive+dialing < minConns:
		np.spawnDials(minConns - currentActive - dialing)
	case needsScaleUp && dialing == 0:
		np.executeScaleUp(currentActive)
	}
}

// openCount counts the active pipes that are not closed yet (the watchdog purges closed
// ones at its next round).
func (np *NodePool) openCount() int {
	np.mu.RLock()
	defer np.mu.RUnlock()
	n := 0
	for _, s := range np.sessions {
		if s.IsActive() && !s.IsClosed() {
			n++
		}
	}
	return n
}

// activeCountLocked counts Active (non-draining, non-closed) sessions. Caller holds np.mu.
func (np *NodePool) activeCountLocked() int {
	n := 0
	for _, s := range np.sessions {
		if s.IsActive() {
			n++
		}
	}
	return n
}

// evictOldestDrainingLocked force-closes and removes a draining pipe to free a slot for
// a fresh active pipe at the total-session cap: the one that cuts least, which is one
// without streams, else the one quiet longest, else the one draining longest. A pipe
// whose streams still move data (an upload, a download) is not cut for a slot while
// the pool has its minimum of active pipes: the new one waits. Returns false if there is no
// draining pipe to evict. Caller holds np.mu.
func (np *NodePool) evictOldestDrainingLocked() bool {
	idx, quiet, oldest := np.evictableLocked()
	if idx == -1 {
		return false
	}
	np.sessions[idx].Close()
	slog.Info("evicted a draining connection to free a slot", "node", np.Alias, "pool", np.label,
		"drained_for", oldest.Round(time.Second), "quiet_for", quiet.Round(time.Second))
	np.sessions = append(np.sessions[:idx], np.sessions[idx+1:]...)
	return true
}

// evictBusyAfter is how long a draining pipe's streams must have moved nothing before
// it may be cut for a slot while the pool has its minimum of active pipes.
const evictBusyAfter = 10 * time.Second

// evictableLocked is the draining pipe evictOldestDrainingLocked would cut (-1: none),
// how long it was quiet and how long it drained. Caller holds np.mu.
func (np *NodePool) evictableLocked() (int, time.Duration, time.Duration) {
	idx := -1
	var bestEmpty bool
	var bestQuiet, oldest time.Duration
	now := time.Now()
	for i, s := range np.sessions {
		if !s.IsDraining() {
			continue
		}
		empty, quiet, d := s.ActiveStreams() == 0, s.quietFor(now), s.DrainingFor()
		better := idx == -1 || empty && !bestEmpty ||
			empty == bestEmpty && (quiet > bestQuiet || quiet == bestQuiet && d > oldest)
		if better {
			idx, bestEmpty, bestQuiet, oldest = i, empty, quiet, d
		}
	}
	if idx != -1 && !bestEmpty && bestQuiet < evictBusyAfter && np.activeCountLocked() >= np.minConnections {
		return -1, 0, 0
	}
	return idx, bestQuiet, oldest
}

// fullLocked reports whether a new pipe would find no slot: the pool is at its total
// cap and no draining pipe may be cut. The dial then waits, instead of dialing a
// pipe only to close it. Caller holds np.mu.
func (np *NodePool) fullLocked() bool {
	if len(np.sessions) < maxTotalFactor*np.maxConnections {
		return false
	}
	idx, _, _ := np.evictableLocked()
	return idx == -1
}

// executeScaleUp dials a fresh physical connection under load. Draining is terminal:
// a pipe that started draining is never brought back — reviving a lifecycle-retired
// pipe would just re-retire it (churn for nothing), and always dialing fresh keeps
// the mimic mix rotating, which is the point. Gated on the ACTIVE count so draining
// pipes never block scale-up.
func (np *NodePool) executeScaleUp(activeConns int) {
	if _, maxConns := np.sizes(); activeConns < maxConns {
		np.spawnDials(1)
	} else {
		slog.Warn("max active connections reached", "node", np.Alias, "pool", np.label, "max", maxConns)
	}
}

// spawnDials starts n dials, each at its own random moment 0.3-2.5 s after the one
// before (the first at once), so a warm-up is no burst of connections in a fixed
// rhythm. The gate decides how many run at once and holds them back after failures.
func (np *NodePool) spawnDials(n int) {
	if np.dialer == nil {
		return
	}
	np.dialing.Add(int32(n))
	var at time.Duration
	for i := range n {
		if i > 0 {
			at += warmupGap()
		}
		go func(after time.Duration) {
			defer np.dialing.Add(-1)
			if sleepUnless(np.shutdown, after) {
				np.gatedDial()
			}
		}(at)
	}
}

// kick dials one pipe now when the pool has no open one and none is being dialed.
func (np *NodePool) kick() {
	if np.dialer == nil {
		return
	}
	if np.openCount() == 0 && np.dialing.CompareAndSwap(0, 1) {
		go func() {
			defer np.dialing.Add(-1)
			np.gatedDial()
		}()
	}
}

func warmupGap() time.Duration {
	return 300*time.Millisecond + time.Duration(rand.Int63n(int64(2200*time.Millisecond)))
}

// gatedDial dials one pipe when the gate lets it.
func (np *NodePool) gatedDial() {
	if np.gate.acquire(np.shutdown) {
		np.gate.release(np.dialOne())
	}
}

// dialOne dials one physical connection and admits it to the pool. It reports whether
// the dial reached the server, whether or not the pool kept the pipe.
func (np *NodePool) dialOne() bool {
	_, reached := np.dialPipe()
	return reached
}

// dialPipe is dialOne that also returns the pipe it admitted (nil for none).
func (np *NodePool) dialPipe() (*YamuxSession, bool) {
	if np.dialer == nil || np.stopped() {
		return nil, true // not a failure: no backoff for the other sub-pool
	}
	np.mu.Lock()
	full := np.fullLocked()
	np.mu.Unlock()
	if full {
		return nil, true // no slot: draining pipes still carry streams (not a failure)
	}
	began := time.Now()
	rawYamuxSession, mimicType, err := np.dialer()
	if err == nil && rawYamuxSession != nil {
		np.noteDial(time.Since(began))

		// Initialize with our customized Chaos Wrapper (Token Bucket + protocol-aware
		// retirement budget are rolled inside).
		wrappedSession := NewYamuxSession(rawYamuxSession, np.baseLimitMbps, np.jitterMbps, mimicType, np.lifecycle)
		wrappedSession.watched = np.watch // before any stream can open on it
		wrappedSession.answers = np.answers

		var admitted *YamuxSession
		np.mu.Lock()
		// Admit a fresh ACTIVE pipe when we still need one. Gating on active count
		// is the fix for issue #23. At the total-session cap, evict the oldest
		// draining pipe (they are on their way out) to make room, so the pool can
		// always reach maxConnections active pipes without ever exceeding the cap
		// or starving.
		switch {
		case np.stopped():
			wrappedSession.Close()
		case np.activeCountLocked() >= np.maxConnections:
			wrappedSession.Close() // enough active pipes already
		case len(np.sessions) >= maxTotalFactor*np.maxConnections && !np.evictOldestDrainingLocked():
			wrappedSession.Close() // at the cap with nothing to evict (fail-safe; can't happen while active < max)
		default:
			np.sessions = append(np.sessions, wrappedSession)
			admitted = wrappedSession
			slog.Info("scaled up: dialed new connection", "node", np.Alias, "pool", np.label, "pipe", wrappedSession.id,
				"mimic", mimicType, "active", np.activeCountLocked(), "total", len(np.sessions), "max", np.maxConnections)
		}
		np.mu.Unlock()
		return admitted, true
	}
	np.gate.markFailure(err)
	slog.Warn("failed to dial new connection", "node", np.Alias, "pool", np.label, "err", err)
	return nil, false
}

// GetStats returns aggregated telemetry (TCP + UDP sub-pools) for the dashboard.
func (hm *HubManager) GetStats(nodeAlias string) PoolStats {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return PoolStats{}
	}
	tcp := np.tcp.stats()
	udp := np.udp.stats()
	return PoolStats{
		ActiveConns:   tcp.ActiveConns + udp.ActiveConns,
		DrainingConns: tcp.DrainingConns + udp.DrainingConns,
		TotalMbps:     tcp.TotalMbps + udp.TotalMbps,
	}
}

// PipesByMimic counts a node's active pipes per mimic type, over both sub-pools.
func (hm *HubManager) PipesByMimic(nodeAlias string) map[string]int {
	out := map[string]int{}
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return out
	}
	for _, p := range []*NodePool{np.tcp, np.udp} {
		p.mu.RLock()
		for _, s := range p.sessions {
			if s.IsActive() {
				out[s.mimicType]++
			}
		}
		p.mu.RUnlock()
	}
	return out
}

// Check tests every pipe of an adaptive node now and drops those that do not answer. It
// also ends any wait between dials: the network may have changed.
func (hm *HubManager) Check(nodeAlias string) {
	if np, err := hm.lookup(nodeAlias); err == nil {
		np.tcp.gate.reset() // one gate for both sub-pools
	}
	hm.check(nodeAlias, 0)
}

// check tests the pipes that have been quiet for at least this long.
func (hm *HubManager) check(nodeAlias string, quiet time.Duration) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return
	}
	for _, p := range []*NodePool{np.tcp, np.udp} {
		p.mu.RLock()
		for _, s := range p.sessions {
			if !s.IsClosed() && time.Since(time.Unix(0, s.heardAt())) >= quiet && s.probing.CompareAndSwap(false, true) {
				go p.probePipe(s)
			}
		}
		p.mu.RUnlock()
	}
}

// Ping times a round trip to the node. The UDP sub-pool comes first: no download fills
// its pipes, so nothing queues ahead of the ping.
func (hm *HubManager) Ping(nodeAlias string) (time.Duration, error) {
	np, err := hm.lookup(nodeAlias)
	if err != nil {
		return 0, err
	}
	for _, p := range []*NodePool{np.udp, np.tcp} {
		p.mu.RLock()
		var s *YamuxSession
		for _, x := range p.sessions {
			if x.IsActive() && !x.IsClosed() && (s == nil || x.ActiveStreams() < s.ActiveStreams()) {
				s = x
			}
		}
		p.mu.RUnlock()
		if s != nil {
			return PingWithin(s.session, PingTimeout)
		}
	}
	return 0, errors.New("no active connections available in the pool")
}

// stats snapshots one pool's connection counts and bandwidth.
func (np *NodePool) stats() PoolStats {
	np.mu.RLock()
	defer np.mu.RUnlock()

	var active, draining int
	for _, s := range np.sessions {
		if s.IsActive() {
			active++
		} else if s.IsDraining() {
			draining++
		}
	}
	return PoolStats{
		ActiveConns:   active,
		DrainingConns: draining,
		TotalMbps:     math.Float64frombits(np.currentMbps.Load()),
	}
}

func (np *NodePool) cleanup() {
	np.mu.Lock()
	defer np.mu.Unlock()
	for _, session := range np.sessions {
		session.Close()
	}
	np.sessions = nil
}

// nearCap reports whether a pipe carrying mbps under cap is busy enough to add another.
// A pipe without a cap (0) counts as busy from unlimitedScaleMbps on, never from 0.
func nearCap(mbps float64, cap int) bool {
	if cap <= 0 {
		cap = unlimitedScaleMbps
	}
	return mbps >= float64(cap)*0.8
}
