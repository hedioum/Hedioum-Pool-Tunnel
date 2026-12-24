package pool

import (
	"log/slog"
	"math/rand"
	"time"
)

// Adaptive per-pipe cap (relay upstreams, config.ForeignNode.AdaptiveMbps).
//
// A hub caps each pipe at 8±2 Mbit/s: many modest flows, the look of a hub. One TCP
// stream rides one pipe, so that cap is also the ceiling of a single download, and a
// relay carrying apps needs more (the field test: 9 Mbit/s per download at the hub
// cap, 45 at 60±15). A relay's pipes run from one datacenter to another, a path
// watched far less than a home line's, so the owner chose speed there: every pipe
// starts at 32±8, and one held at its cap climbs the ladder below after CapStepAfter
// at each step, and steps back down one rung for every CapIdleStep it stays idle,
// never below the first. New streams go where the cap has the most room (pickFor), so
// a download that starts after the last one gets the warm pipe and its speed at once.
// The apps' own pools and the hub keep their rules; only a relay's upstream uses this.
//
// The whole policy is NextCap and the values next to it; the owner tunes it here.

// CapStep is one rung of the ladder: the per-pipe cap and its jitter, in Mbit/s.
type CapStep struct{ Base, Jitter int }

// CapLadder is a relay upstream pipe's caps, from the start to the top.
var CapLadder = []CapStep{{CapStartMbps, 8}, {60, 15}, {90, 20}}

const (
	// CapStartMbps is where every relay upstream pipe starts, and the lowest it goes.
	CapStartMbps = 32
	// CapStepAfter is how long a pipe must run at its cap before it climbs a step.
	CapStepAfter = 2 * time.Second
	// CapIdleStep is how long a pipe must be idle to step one rung down: a pipe at the
	// top is back at the start after two of them (3 min).
	CapIdleStep = 90 * time.Second
	// capAtCapShare is the share of the cap a pipe must carry to count as held at it
	// (the token bucket keeps a busy pipe just below the cap).
	capAtCapShare = 0.8
	// capIdleMbps is what an idle pipe carries at most (keep-alives, a chat socket).
	capIdleMbps = 0.5
	// capSample is how often the relay looks at its pipes.
	capSample = time.Second
)

// CapState is what the policy remembers about one pipe.
type CapState struct {
	Level int           // index in CapLadder
	AtCap time.Duration // how long the pipe has been held at its cap, without a break
	Idle  time.Duration // how long it has been idle, without a break
}

// NextCap is the adaptive cap policy: the state after a pipe carried mbps (in the
// cap's units) for dt under a cap of capMbps. A pipe held at its cap for
// CapStepAfter climbs one step (and needs another CapStepAfter for the next); a
// pipe idle for CapIdleStep steps one rung down (and needs another CapIdleStep for
// the next). Anything in between keeps the step it has.
func NextCap(st CapState, mbps float64, capMbps int, dt time.Duration) CapState {
	if capMbps > 0 && mbps >= capAtCapShare*float64(capMbps) {
		st.AtCap += dt
	} else {
		st.AtCap = 0
	}
	if mbps < capIdleMbps {
		st.Idle += dt
	} else {
		st.Idle = 0
	}
	if st.AtCap >= CapStepAfter && st.Level < len(CapLadder)-1 {
		st.Level++
		st.AtCap = 0
	}
	if st.Idle >= CapIdleStep && st.Level > 0 {
		st.Level--
		st.Idle = 0
	}
	return st
}

// watchCaps applies NextCap to every pipe of the pool once a second.
func (np *NodePool) watchCaps() {
	ticker := time.NewTicker(capSample)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-np.shutdown:
			return
		case <-ticker.C:
		}
		now := time.Now()
		dt := now.Sub(last)
		last = now
		np.mu.RLock()
		sessions := append([]*YamuxSession(nil), np.sessions...)
		np.mu.RUnlock()
		for _, s := range sessions {
			if s.IsClosed() {
				continue
			}
			s.stepCap(dt)
		}
		np.growOnLoad(now)
	}
}

// Growth of an adaptive-cap pool (a relay's to its foreign) under load, looked at once a
// second: it adds a pipe when the pipes that take new streams carry GrowMbps each on
// average, hold GrowStreams streams each, or one of them is near its top cap; two when
// the load is twice that. A random pause of GrowPauseMin-GrowPauseMax follows each
// addition. Idle pipes above the minimum drain again (the watchdog's scale-down).
var (
	GrowMbps     = 20.0
	GrowStreams  = 3.0
	GrowPauseMin = 1500 * time.Millisecond
	GrowPauseMax = 3 * time.Second
)

// growOnLoad adds pipes as GrowMbps says. Only watchCaps calls it.
func (np *NodePool) growOnLoad(now time.Time) {
	if now.Before(np.growNext) || np.dialing.Load() > 0 {
		return
	}
	np.mu.RLock()
	active, usable, streams, load, near := 0, 0, 0, 0.0, false
	top := float64(CapLadder[len(CapLadder)-1].Base) * bytesPerCapMbps * 8 / 1e6
	for _, s := range np.sessions {
		if s.IsClosed() || !s.IsActive() {
			continue
		}
		active++
		if s.health.avoid.Load() {
			continue
		}
		usable++
		streams += s.ActiveStreams()
		l := s.getLoad()
		load += l
		near = near || l >= 0.8*top
	}
	maxConns := np.maxConnections
	np.mu.RUnlock()
	if usable == 0 || active >= maxConns {
		return
	}
	perPipe := load / float64(usable)
	if !near && perPipe < GrowMbps && float64(streams)/float64(usable) < GrowStreams {
		return
	}
	n := 1
	if perPipe >= 2*GrowMbps && active+1 < maxConns {
		n = 2
	}
	np.growNext = now.Add(GrowPauseMin + time.Duration(rand.Int63n(int64(max(GrowPauseMax-GrowPauseMin, 1)))))
	slog.Info("scaling up on load", "node", np.Alias, "pool", np.label, "active", active, "max", maxConns,
		"mbps_per_pipe", int(perPipe), "streams", streams, "adding", n)
	np.spawnDials(n)
}

// stepCap runs the policy for one pipe over the last dt. Only watchCaps calls it.
func (ys *YamuxSession) stepCap(dt time.Duration) {
	total := ys.CumulativeBytes()
	moved := total - ys.capSeen
	ys.capSeen = total
	if dt <= 0 {
		return
	}
	mbps := float64(moved) / dt.Seconds() / bytesPerCapMbps
	ys.setLoad(mbps * bytesPerCapMbps * 8 / 1e6) // fresher than the 10 s health check, for pickFor
	ys.recentOpens.Store(0)                      // the load now counts them
	next := NextCap(ys.capState, mbps, ys.CurrentCap(), dt)
	if next.Level != ys.capState.Level {
		step := CapLadder[next.Level]
		ys.setProfile(step.Base, step.Jitter)
		slog.Debug("pipe cap changed", "pipe", ys.id, "mimic", ys.mimicType, "cap_mbps", step.Base, "jitter_mbps", step.Jitter)
	}
	ys.capState = next
}

// setProfile changes the pipe's base cap and jitter and rolls a new cap from them.
func (ys *YamuxSession) setProfile(base, jitter int) {
	ys.mu.Lock()
	ys.baseLimitMbps, ys.jitterMbps = base, jitter
	ys.mu.Unlock()
	ys.UpdateChaosLimit()
}
