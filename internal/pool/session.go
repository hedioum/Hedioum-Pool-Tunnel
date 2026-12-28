package pool

import (
	"context"
	"math/rand"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"golang.org/x/time/rate"
)

const (
	StateActive   int32 = 0
	StateDraining int32 = 1 // Connection is waiting for active logical streams to finish
)

// YamuxSession wraps the HashiCorp Yamux multiplexer with our Chaos Balancing metadata.
type YamuxSession struct {
	reverseRetiring chan struct{}
	session         *yamux.Session
	state           int32 // Atomic state: Active vs Draining

	// Atomic counters for real-time bandwidth calculation (Bytes). bytesTransferred
	// is reset every health interval for the Mbps gauge; cumulativeBytes is never
	// reset and drives the lifecycle transfer budget.
	// The atomic types keep them aligned on 32-bit phones and routers.
	bytesTransferred atomic.Uint64
	cumulativeBytes  atomic.Uint64

	// Protocol-aware lifecycle (see lifecycle.go). A non-SSH pipe retires after
	// retireAfter OR byteBudget, whichever comes first; SSH retires on the long
	// retireAfter only (byteBudget == 0 means "no budget").
	mimicType     string
	bornAt        time.Time
	retireAfter   time.Duration
	byteBudget    uint64
	drainingSince time.Time // when SetDraining was called (guarded by mu)

	// Chaos Mesh / DPI Evasion Parameters
	baseLimitMbps  int
	jitterMbps     int
	currentCapMbps int

	// Token Bucket Rate Limiter (Hard Limit)
	limiter *rate.Limiter

	lastActivity time.Time
	mu           sync.RWMutex

	// Adaptive mode (see adaptive.go).
	quietSeen  uint64    // cumulativeBytes at the last health check; guarded by the pool's mu
	quietSince time.Time // when bytes last moved, as the health checks saw it; likewise
	loadKbps   atomic.Int64
	askedAt    atomic.Int64
	lastHeard  atomic.Int64
	probing    atomic.Bool

	// Stall watch (see stall.go): a number for the logs, and the log of a pool that
	// watches its streams.
	id      uint32
	watched *stallLog
	answers *Answers   // the pool's, on a client: whether streams hear back
	wire    *WireConn  // the connection below, when its dialer tracks it (wire.go)
	health  pipeHealth // health.go; the pool's mu guards it

	// Adaptive per-pipe cap (capstep.go); only the pool's watchCaps touches these.
	capSeen     uint64
	capState    CapState
	recentOpens atomic.Int32 // streams opened since watchCaps last looked (pickFor)
	// A heavy stream that just ended here (pickFor): its rate in kbit/s and when.
	// lifeCut, when set, is a shorter lifetime than retireAfter (recycleLate).
	lifeCut   atomic.Int64
	freedKbps atomic.Int64
	freedAt   atomic.Int64

	// Open streams per tag (a relay's user, see pickFor).
	tagMu sync.Mutex
	tags  map[string]int
}

// NewYamuxSession initializes a monitored physical connection with a randomized
// bandwidth cap and a protocol-aware retirement budget rolled from the node's
// lifecycle policy.
func NewYamuxSession(ys *yamux.Session, baseLimit, jitter int, mimicType string, policy LifecyclePolicy) *YamuxSession {
	retireAfter, byteBudget := policy.roll(mimicType)
	s := &YamuxSession{
		session:       ys,
		state:         StateActive,
		mimicType:     mimicType,
		bornAt:        time.Now(),
		retireAfter:   retireAfter,
		byteBudget:    byteBudget,
		baseLimitMbps: baseLimit,
		jitterMbps:    jitter,
		lastActivity:  time.Now(),
		id:            pipeNumbers.Add(1),
	}
	s.quietSince = s.bornAt
	if w, ok := wires.LoadAndDelete(ys); ok {
		s.wire = w.(*WireConn)
	}
	s.lastHeard.Store(time.Now().UnixNano())
	s.UpdateChaosLimit() // Initialize the first fluctuating cap and token bucket
	return s
}

// ShouldRetire reports whether this pipe has reached its randomized lifetime or
// transfer budget and should be drained so the pool churns to a fresh pipe. SSH
// (byteBudget == 0) retires on its long lifetime only.
func (ys *YamuxSession) ShouldRetire() bool {
	if ys.retireAfter > 0 && time.Since(ys.bornAt) >= ys.retireAfter {
		return true
	}
	if cut := time.Duration(ys.lifeCut.Load()); cut > 0 && time.Since(ys.bornAt) >= cut {
		return true
	}
	if ys.byteBudget > 0 && ys.cumulativeBytes.Load() >= ys.byteBudget {
		return true
	}
	return false
}

// monitoredStream is a Decorator for net.Conn that intercepts IO operations to count bytes and shape traffic.
type monitoredStream struct {
	net.Conn
	parent *YamuxSession
	ctx    context.Context    // canceled when this stream closes
	cancel context.CancelFunc // releases any in-flight rate-limit Wait

	stallState // only used when the pool watches its streams (see stall.go)

	tag   string // the tag the stream counts under on its pipe ("" = none)
	untag sync.Once

	heardBack atomic.Bool   // a byte came back on this stream (see Answers)
	opened    time.Time     // when it was opened
	moved     atomic.Uint64 // bytes it carried, both ways
	ended     atomic.Bool
}

// Close cancels the stream context so a goroutine blocked in the rate limiter's
// WaitN returns promptly instead of waiting out the full token delay.
func (m *monitoredStream) Close() error {
	m.cancel()
	if a := m.parent.answers; a != nil && !m.ended.Swap(true) && !m.heardBack.Load() {
		at := m.opened
		if at.IsZero() {
			at = time.Now()
		}
		a.unanswered(at)
	}
	if !m.opened.IsZero() {
		m.parent.streamEnded(m.moved.Load(), time.Since(m.opened))
	}
	if m.tag != "" {
		m.untag.Do(func() { m.parent.addTag(m.tag, -1) })
	}
	return m.Conn.Close()
}

// addTag counts one more (d=1) or one fewer (d=-1) open stream of tag on the pipe.
func (ys *YamuxSession) addTag(tag string, d int) {
	ys.tagMu.Lock()
	defer ys.tagMu.Unlock()
	if ys.tags == nil {
		ys.tags = map[string]int{}
	}
	if n := ys.tags[tag] + d; n > 0 {
		ys.tags[tag] = n
	} else {
		delete(ys.tags, tag)
	}
}

// tagged is how many open streams of tag the pipe carries.
func (ys *YamuxSession) tagged(tag string) int {
	ys.tagMu.Lock()
	defer ys.tagMu.Unlock()
	return ys.tags[tag]
}

func (m *monitoredStream) Read(b []byte) (int, error) {
	var began int64
	if m.parent.watched != nil {
		began = time.Now().UnixNano()
	}
	n, err := m.Conn.Read(b)
	if n > 0 || farEnded(err) {
		if began != 0 {
			m.answered(began, n, len(b))
		}
		m.parent.heard() // a close from the far side came over the pipe too
	}
	if n > 0 {
		if a := m.parent.answers; a != nil && !m.heardBack.Load() {
			m.heardBack.Store(true)
			a.got()
		}
		m.parent.bytesTransferred.Add(uint64(n))
		m.parent.moved(uint64(n))
		m.moved.Add(uint64(n))

		// Enforce Hard Rate Limit (Token Bucket) AFTER reading.
		// This forces the app to consume data slowly, filling up the OS socket buffer.
		// The OS will then naturally reduce the TCP Window Size (Backpressure), slowing down the sender.
		toWait := n
		burst := m.parent.limiter.Burst()
		if toWait > burst {
			toWait = burst // Clamp to burst size to prevent WaitN from returning an error
		}
		// Bound the wait to the stream's lifetime; on close WaitN returns immediately.
		_ = m.parent.limiter.WaitN(m.ctx, toWait)
	}
	return n, err
}

func (m *monitoredStream) Write(b []byte) (int, error) {
	// Enforce Hard Rate Limit BEFORE writing.
	// This prevents dumping huge payloads into the OS buffer instantly, smoothing out outbound traffic.
	if len(b) > 0 {
		toWait := len(b)
		burst := m.parent.limiter.Burst()
		if toWait > burst {
			toWait = burst
		}
		_ = m.parent.limiter.WaitN(m.ctx, toWait)
	}

	m.parent.asked()
	if m.parent.watched != nil && len(b) > 0 {
		m.asked()
	}
	n, err := m.Conn.Write(b)
	if n > 0 {
		m.parent.bytesTransferred.Add(uint64(n))
		m.parent.moved(uint64(n))
		m.moved.Add(uint64(n))
	}
	return n, err
}

// OpenStream opens a new logical stream, wrapping it in our bandwidth monitor & shaper.
func (ys *YamuxSession) OpenStream() (net.Conn, error) { return ys.openStreamTagged("") }

// openStreamTagged is OpenStream for a stream that counts under tag while it is open.
func (ys *YamuxSession) openStreamTagged(tag string) (net.Conn, error) {
	stream, err := ys.session.OpenStream()
	if err == nil {
		ys.mu.Lock()
		ys.lastActivity = time.Now()
		ys.mu.Unlock()
		if tag != "" {
			ys.addTag(tag, 1)
		}
		// Wrap the native stream to intercept, count, and throttle traffic
		ctx, cancel := context.WithCancel(context.Background())
		return &monitoredStream{Conn: stream, parent: ys, ctx: ctx, cancel: cancel, tag: tag, opened: time.Now()}, nil
	}
	return nil, err
}

// GetAndResetBytes atomically fetches the total transferred bytes since the last check, and resets the counter to 0.
func (ys *YamuxSession) GetAndResetBytes() uint64 {
	return ys.bytesTransferred.Swap(0)
}

// Unlimited as a node's BandwidthLimitMbps turns the per-pipe cap off. A cap of 0 or
// less than 1 still means the 1 Mbit/s floor, so "no limit" is never reached by accident.
const Unlimited = -1

// bytesPerCapMbps is one "Mbit/s" of a pipe's cap in bytes per second, as the limiter
// counts it (2^20 bits).
const bytesPerCapMbps = 1024 * 1024 / 8

// unlimitedScaleMbps is what a pipe without a cap must carry before the pool adds one.
const unlimitedScaleMbps = 100

// UpdateChaosLimit shifts the bandwidth cap randomly and updates the Hard Rate Limiter.
func (ys *YamuxSession) UpdateChaosLimit() {
	ys.mu.Lock()
	defer ys.mu.Unlock()

	if ys.baseLimitMbps < 0 { // Unlimited: no cap, so nothing to vary either
		ys.currentCapMbps = 0
		if ys.limiter == nil {
			ys.limiter = rate.NewLimiter(rate.Inf, 2*1024*1024)
		} else {
			ys.limiter.SetLimit(rate.Inf)
		}
		return
	}
	if ys.jitterMbps == 0 {
		ys.currentCapMbps = ys.baseLimitMbps
	} else {
		// Calculate a random variance between -jitter and +jitter
		variance := rand.Intn((ys.jitterMbps*2)+1) - ys.jitterMbps
		ys.currentCapMbps = ys.baseLimitMbps + variance
	}

	// Ensure the cap never drops to zero or below
	if ys.currentCapMbps < 1 {
		ys.currentCapMbps = 1
	}

	// Convert Mbps to Bytes per Second (Bps)
	bytesPerSec := float64(ys.currentCapMbps) * bytesPerCapMbps

	// Update or Initialize the Token Bucket Limiter
	// Burst size is set to 2MB to allow normal TCP window scaling, while strictly enforcing the sustained Bps rate.
	if ys.limiter == nil {
		ys.limiter = rate.NewLimiter(rate.Limit(bytesPerSec), 2*1024*1024)
	} else {
		ys.limiter.SetLimit(rate.Limit(bytesPerSec))
	}
}

// CurrentCap returns the active fluctuating limit for this specific connection; 0 when
// it has none (Unlimited).
func (ys *YamuxSession) CurrentCap() int {
	ys.mu.RLock()
	defer ys.mu.RUnlock()
	return ys.currentCapMbps
}

// --- State Management (Active / Draining) ---

func (ys *YamuxSession) SetDraining() {
	ys.mu.Lock()
	ys.drainingSince = time.Now()
	atomic.StoreInt32(&ys.state, StateDraining)
	if ys.reverseRetiring != nil {
		close(ys.reverseRetiring)
		ys.reverseRetiring = nil
	}
	ys.mu.Unlock()
}

func (ys *YamuxSession) Revive() {
	ys.mu.Lock()
	ys.drainingSince = time.Time{}
	ys.mu.Unlock()
	atomic.StoreInt32(&ys.state, StateActive)
}

// DrainingFor reports how long this session has been in the Draining state (0 if it
// is not draining), used to bound the drain grace period.
func (ys *YamuxSession) DrainingFor() time.Duration {
	ys.mu.RLock()
	defer ys.mu.RUnlock()
	if ys.drainingSince.IsZero() {
		return 0
	}
	return time.Since(ys.drainingSince)
}

func (ys *YamuxSession) IsDraining() bool {
	return atomic.LoadInt32(&ys.state) == StateDraining
}

func (ys *YamuxSession) IsActive() bool {
	return atomic.LoadInt32(&ys.state) == StateActive
}

// --- Core Wrapper Functions ---

func (ys *YamuxSession) ActiveStreams() int {
	if ys.session == nil || ys.session.IsClosed() {
		return 0
	}
	return ys.session.NumStreams()
}

func (ys *YamuxSession) IsClosed() bool {
	return ys.session.IsClosed()
}

func (ys *YamuxSession) Close() error {
	return ys.session.Close()
}

// Age reports how long this physical connection has been alive.
func (ys *YamuxSession) Age() time.Duration {
	return time.Since(ys.bornAt)
}

// moved counts n bytes that went over the pipe, either way. The moment it passes
// EarlyBytes within EarlyWindow of its birth, it is known to stay clean (health.go).
func (ys *YamuxSession) moved(n uint64) {
	total := ys.cumulativeBytes.Add(n)
	if total >= EarlyBytes && total-n < EarlyBytes && time.Since(ys.bornAt) < EarlyWindow {
		ys.health.filled.Store(true)
	}
}

// CumulativeBytes reports total bytes moved over this connection's whole lifetime
// (never reset), used for the transfer-budget retirement.
func (ys *YamuxSession) CumulativeBytes() uint64 {
	return ys.cumulativeBytes.Load()
}

func (ys *YamuxSession) IdleTime() time.Duration {
	ys.mu.RLock()
	defer ys.mu.RUnlock()
	return time.Since(ys.lastActivity)
}

// cutLife makes the pipe retire at life old at the latest.
func (ys *YamuxSession) cutLife(life time.Duration) {
	if life > 0 && (ys.retireAfter <= 0 || life < ys.retireAfter) {
		ys.lifeCut.Store(int64(life))
	}
}
