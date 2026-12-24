package pool

import (
	"log/slog"
	"math/rand"
	"time"
)

// On-demand fresh pipes. A dropper on some paths marks a TCP flow that carries little in
// its first seconds (health.go), so a pipe kept ready often is marked by the time an
// upload comes. When a new stream starts and no pipe that is known clean, or young
// enough to stay clean, has room for it, the pool dials a fresh pipe and places the
// stream there if it is up within OnDemandWait; else the stream goes to the best pipe
// there is, and the fresh one, once up, takes the next streams (pickFor prefers young
// pipes) until it is known clean. These dials are few: at most OnDemandPerMinute a
// minute, each at least a random OnDemandGapMin-OnDemandGapMax after the one before, so
// they follow the traffic, not a clock.
var (
	OnDemandWait      = 400 * time.Millisecond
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

// onDemand dials a fresh pipe for a new stream of tag when no good pipe has room, and
// returns it if it is up within OnDemandWait (nil otherwise). Not for a control stream
// (small and short: it would only make an idle pool churn), nor in a UDP sub-pool
// (calls and DNS: little to send, nothing for the dropper to slow down much).
func (np *NodePool) onDemand(tag string, control bool) *YamuxSession {
	if control || np.label == "udp" {
		return nil
	}
	now := onDemandNow()
	np.mu.Lock()
	if !np.lossWatch || np.stopped() || !np.freshDueLocked(now) || np.goodRoomLocked(now, tag) {
		np.mu.Unlock()
		return nil
	}
	np.onDemandAt = append(np.onDemandAt, now)
	np.onDemandNext = now.Add(OnDemandGapMin + time.Duration(rand.Int63n(int64(max(OnDemandGapMax-OnDemandGapMin, 1)))))
	np.mu.Unlock()

	up := make(chan *YamuxSession, 1)
	np.dialing.Add(1)
	go func() {
		defer np.dialing.Add(-1)
		var p *YamuxSession
		if np.gate.acquire(np.shutdown) {
			var reached bool
			p, reached = np.dialPipe()
			np.gate.release(reached)
		}
		up <- p
	}()
	select {
	case p := <-up:
		if p != nil {
			slog.Debug("a new stream took a fresh pipe", "node", np.Alias, "pool", np.label, "pipe", p.id)
		}
		return p
	case <-time.After(OnDemandWait):
		return nil
	}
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
		} else if s.getLoad() < OnDemandBusyMbps {
			return true
		}
	}
	return false
}
