package pool

import (
	"log/slog"
	"math/rand"
	"time"
)

// On-demand fresh pipes. A dropper on some paths marks a TCP flow that carries little in
// its first seconds (health.go), so a pipe kept ready often is marked by the time an
// upload comes. When a new stream starts and no pipe that is known clean, or young
// enough to stay clean, has room for it, the pool dials a fresh pipe. If every pipe
// there is is an aged one never proven clean, the stream waits for the fresh pipe:
// about 1.5 times the pool's recent dial and handshake (freshWait, OnDemandWait to
// OnDemandWaitMax); streams that start meanwhile (a page's twenty at once) wait for the
// same dial, until the same moment, so the burst waits once. Else, or once that moment
// passed, the stream goes to the best pipe there is, and the fresh one, once up, takes
// the next streams (pickFor prefers young pipes) until it is known clean. These dials
// are few: at most OnDemandPerMinute a minute, each at least a random
// OnDemandGapMin-OnDemandGapMax after the one before, so they follow the traffic, not a
// clock.
var (
	OnDemandWait      = 400 * time.Millisecond
	OnDemandWaitMax   = 1500 * time.Millisecond
	OnDemandPerMinute = 4
	OnDemandGapMin    = 4 * time.Second
	OnDemandGapMax    = 20 * time.Second
	// OnDemandRoomMbps: an adaptive-cap pipe (a relay's) has room when a new stream
	// would get this much of its cap; elsewhere a pipe has room when it carries under
	// OnDemandBusyMbps.
	OnDemandRoomMbps = 10.0
	OnDemandBusyMbps = 5.0
)

// onDemandNow is the clock of onDemand's caps, replaced in tests.
var onDemandNow = time.Now

// freshDial is an on-demand dial under way: the streams that wait for it, wait until
// deadline.
type freshDial struct {
	done     chan struct{}
	p        *YamuxSession // once done: the pipe it admitted, nil for none
	deadline time.Time
}

// freshWait is how long a stream waits for a fresh pipe: 1.5 times the pool's recent
// dial (dial and handshake), within OnDemandWait and OnDemandWaitMax; a second when
// none was measured yet.
func (np *NodePool) freshWait() time.Duration {
	took := time.Duration(np.dialTook.Load())
	if took <= 0 {
		return time.Second
	}
	return min(max(took*3/2, OnDemandWait), OnDemandWaitMax)
}

// noteDial keeps the pool's recent dial time, smoothed.
func (np *NodePool) noteDial(d time.Duration) {
	if old := time.Duration(np.dialTook.Load()); old > 0 {
		d = (3*old + d) / 4
	}
	np.dialTook.Store(int64(d))
}

// onDemand dials a fresh pipe for a new stream of tag when no good pipe has room, and
// returns it if the stream should take it (nil otherwise). Not for a control stream
// (small and short: it would only make an idle pool churn), nor in a UDP sub-pool
// (calls and DNS: little to send, nothing for the dropper to slow down much).
func (np *NodePool) onDemand(tag string, control bool) *YamuxSession {
	if np.dialer == nil || control || np.label == "udp" {
		return nil
	}
	now := onDemandNow()
	np.mu.Lock()
	if !np.lossWatch || np.stopped() || np.goodRoomLocked(now, tag) {
		np.mu.Unlock()
		return nil
	}
	f := np.fresh
	if f == nil {
		if !np.freshDueLocked(now) {
			np.mu.Unlock()
			return nil
		}
		np.onDemandAt = append(np.onDemandAt, now)
		np.onDemandNext = now.Add(OnDemandGapMin + time.Duration(rand.Int63n(int64(max(OnDemandGapMax-OnDemandGapMin, 1)))))
		f = &freshDial{done: make(chan struct{}), deadline: time.Now().Add(np.freshWait())}
		np.fresh = f
		np.dialing.Add(1)
		go np.dialFresh(f)
	}
	// Wait only when nothing better than an aged pipe never proven clean is there.
	wait := !np.cleanLocked()
	np.mu.Unlock()
	if !wait {
		return nil
	}
	t := time.NewTimer(time.Until(f.deadline))
	defer t.Stop()
	select {
	case <-f.done:
		return f.p
	case <-t.C:
		return nil
	}
}

// dialFresh runs the dial f stands for.
func (np *NodePool) dialFresh(f *freshDial) {
	defer np.dialing.Add(-1)
	var p *YamuxSession
	if np.gate.acquire(np.shutdown) {
		var reached bool
		p, reached = np.dialPipe()
		np.gate.release(reached)
	}
	np.mu.Lock()
	f.p = p
	if np.fresh == f {
		np.fresh = nil
	}
	np.mu.Unlock()
	close(f.done)
	if p != nil {
		slog.Debug("on-demand fresh pipe up", "node", np.Alias, "pool", np.label, "pipe", p.id)
	}
}

// cleanLocked reports whether a pipe known clean can take streams (with room or not).
// With np.mu held.
func (np *NodePool) cleanLocked() bool {
	for _, s := range np.sessions {
		if !s.IsClosed() && !s.IsDraining() && !s.health.avoid.Load() && s.health.proven() {
			return true
		}
	}
	return false
}

// freshDueLocked reports whether an on-demand dial may start now. With np.mu held.
func (np *NodePool) freshDueLocked(now time.Time) bool {
	kept := np.onDemandAt[:0]
	for _, t := range np.onDemandAt {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	np.onDemandAt = kept
	return len(kept) < OnDemandPerMinute && !now.Before(np.onDemandNext) && np.activeCountLocked() < np.maxConnections
}

// goodRoomLocked reports whether a pipe known clean, or young, has room for a new
// stream of tag. With np.mu held.
func (np *NodePool) goodRoomLocked(now time.Time, tag string) bool {
	for _, s := range np.sessions {
		if s.IsClosed() || s.IsDraining() || s.health.avoid.Load() || s.silentFor(now) > stallSuspect {
			continue
		}
		if u, young := unproven(s, now); u && !young {
			continue
		}
		if np.capAdaptive {
			if capShare(s, tag) >= OnDemandRoomMbps {
				return true
			}
		} else if currentLoad(s) < OnDemandBusyMbps {
			return true
		}
	}
	return false
}
