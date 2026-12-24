package pool

import (
	"log/slog"
	"math/rand"
	"slices"
	"time"

	"github.com/hashicorp/yamux"
)

// The adaptive mode is for one user on a home or mobile line (the desktop client). The
// hub's rules suit a fast, steady link with many pipes; on a slow one a few pipes fill
// up, and every new page then waits behind the downloads inside them. Adaptive mode
// keeps two pipes quiet for whatever comes next, adds pipes only while there is traffic
// to carry, and drops a pipe that died without a sign.
const (
	watchEvery    = time.Second
	busyMbps      = 0.5             // a pipe carrying more than this is not quiet
	stallSuspect  = 2 * time.Second // asked something and heard nothing: avoid the pipe, test it
	probeLimit    = 4 * time.Second // an answer later than this from a quiet pipe is none
	growPause     = 2 * time.Second // between two additions
	spare         = 2               // quiet pipes to keep ready under load; running transfers cannot move to a new one
	warmupStagger = 200 * time.Millisecond
)

// pipeLoad is what the watch remembers about one pipe between two looks.
type pipeLoad struct {
	seen uint64  // cumulativeBytes at the last look
	mbps float64 // smoothed
}

func (np *NodePool) watchAdaptive() {
	minConns, _ := np.sizes()
	for range minConns {
		go np.addPipe()
		time.Sleep(warmupStagger/2 + time.Duration(rand.Int63n(int64(warmupStagger))))
	}
	ticker := time.NewTicker(watchEvery)
	defer ticker.Stop()
	loads := map[*YamuxSession]*pipeLoad{}
	last, grown := time.Now(), time.Time{}
	for {
		select {
		case <-np.shutdown:
			return
		case <-ticker.C:
		}
		now := time.Now()
		np.mu.RLock()
		sessions := append([]*YamuxSession(nil), np.sessions...)
		np.mu.RUnlock()

		next := make(map[*YamuxSession]*pipeLoad, len(sessions))
		active, quiet := 0, 0
		// What silences one pipe (a lost mobile cell, an expired NAT entry) usually took
		// the idle ones too. Test them together, not one by one as pages run into them.
		stalled := false
		for _, s := range sessions {
			stalled = stalled || s.silentFor(now) > stallSuspect
		}
		for _, s := range sessions {
			l := loads[s]
			if l == nil {
				l = &pipeLoad{seen: s.CumulativeBytes()}
			}
			next[s] = l
			total := s.CumulativeBytes()
			l.mbps = (l.mbps + float64(total-l.seen)*8/1e6/now.Sub(last).Seconds()) / 2
			l.seen = total
			s.setLoad(l.mbps)
			if s.IsClosed() {
				continue
			}
			silent := s.silentFor(now)
			if stalled && now.Sub(time.Unix(0, s.heardAt())) > stallSuspect && s.probing.CompareAndSwap(false, true) {
				go np.probePipe(s)
			}
			if s.IsActive() {
				active++
				if l.mbps < busyMbps && silent < stallSuspect {
					quiet++
				}
			}
		}
		loads, last = next, now

		dialing := int(np.dialing.Load())
		minConns, maxConns := np.sizes()
		switch {
		case active+dialing < minConns:
			for range minConns - active - dialing {
				go np.addPipe()
			}
		case quiet < spare && quiet < active && dialing == 0 && active < maxConns && now.Sub(grown) > growPause:
			grown = now
			go np.addPipe()
			if active+1 < maxConns && quiet == 0 {
				go np.addPipe()
			}
		}
	}
}

// addPipe dials one pipe; several run side by side, so a blocked port delays only one.
func (np *NodePool) addPipe() {
	np.dialing.Add(1)
	defer np.dialing.Add(-1)
	np.gatedDial()
}

// probePipe closes s when it does not answer and delivered nothing meanwhile.
func (np *NodePool) probePipe(s *YamuxSession) {
	defer s.probing.Store(false)
	started := time.Now()
	sent := s.CumulativeBytes()
	s.asked()
	answer := make(chan error, 1)
	go func() { _, err := PingWithin(s.session, PingTimeout); answer <- err }()
	limit := time.After(probeLimit)
	for {
		select {
		case err := <-answer:
			if err == nil {
				if took := time.Since(started); took >= stallAfter {
					np.watch.write("pipe answered a check late", s, started.UnixNano(), int64(took))
				}
				s.heard()
				return
			}
		case <-limit:
			// A pipe busy sending answers late: its queue is ahead of the ping. It gets
			// the ping's own, longer limit.
			if s.getLoad() >= busyMbps {
				limit = nil
				continue
			}
		}
		break
	}
	if s.IsClosed() || time.Unix(0, s.heardAt()).After(started) {
		return // data came meanwhile, maybe for a stream that nobody reads: alive
	}
	if s.CumulativeBytes() != sent {
		return // its streams moved data meanwhile (an upload hears little back): alive
	}
	slog.Info("closing a pipe that stopped answering", "node", np.Alias, "pool", np.label, "pipe", s.id, "mimic", s.mimicType,
		"streams", s.ActiveStreams())
	s.Close()
	np.lost()
}

// pick returns the pipe a new stream suits best, skipping those in skip: the one
// carrying the least now, avoiding any that has gone silent. Hub and adaptive pools
// alike; the hub measures the load every health check, an adaptive pool every second.
// Caller holds np.mu.
func (np *NodePool) pick(skip []*YamuxSession) *YamuxSession { return np.pickFor(skip, "") }

// tagWeight is what one open stream of the same tag adds to a pipe's score: a
// relay's user is spread over the pipes before the load decides, so one user's
// many streams do not pile onto the pipes everyone else also uses. It is the
// simple reading of "a user's least-loaded pipes": fewest streams of that user
// first, then the least traffic.
const tagWeight = 1.0

// pickFor is pick for a stream of tag ("" = none). Caller holds np.mu.
func (np *NodePool) pickFor(skip []*YamuxSession, tag string) *YamuxSession {
	var best *YamuxSession
	var bestScore float64
	now := time.Now()
	for _, s := range np.sessions {
		if s.IsClosed() || s.IsDraining() || slices.Contains(skip, s) {
			continue
		}
		// An open stream may be an idle one of a browser, so traffic weighs more; the
		// count still spreads a burst of new streams.
		score := s.getLoad() + 0.2*float64(s.ActiveStreams())
		if tag != "" {
			score += tagWeight * float64(s.tagged(tag))
		}
		if np.capAdaptive {
			score = -capShare(s, tag) * shareFactor(s, now)
		} else {
			score += currentLoad(s) - s.getLoad() + unprovenPenalty(s, now)
		}
		if s.silentFor(now) > stallSuspect || s.health.avoid.Load() {
			score += 1e6 // a bad pipe takes a stream only when every pipe is bad
		} else if np.capAdaptive && s.ShouldRetire() {
			score += 1e3 // it drains at the next check: a download would end on a pipe on its way out
		}
		if best == nil || score < bestScore {
			best, bestScore = s, score
		}
	}
	return best
}

// How pickFor ranks pipes the dropper may have marked (health.go): one known clean (it
// sent CleanBytes losing almost nothing) first, then a young one that can still carry
// its first megabytes (and so stay clean), then an older one that carried little (it
// may be marked; nothing tells until it carries). On an adaptive-cap pipe its share is
// scaled by the factor; elsewhere the penalty is added, in Mbit/s of load.
var (
	YoungShareFactor    = 0.95
	UnprovenShareFactor = 0.7
	YoungPenaltyMbps    = 1.0
	UnprovenPenaltyMbps = 5.0
)

// unproven tells a pipe that is not known clean: young (within EarlyWindow and under
// EarlyBytes) or not.
func unproven(s *YamuxSession, now time.Time) (u, young bool) {
	if s.health.clean.Load() {
		return false, false
	}
	return true, now.Sub(s.bornAt) < EarlyWindow && s.CumulativeBytes() < EarlyBytes
}

func shareFactor(s *YamuxSession, now time.Time) float64 {
	switch u, young := unproven(s, now); {
	case !u:
		return 1
	case young:
		return YoungShareFactor
	}
	return UnprovenShareFactor
}

func unprovenPenalty(s *YamuxSession, now time.Time) float64 {
	switch u, young := unproven(s, now); {
	case !u:
		return 0
	case young:
		return YoungPenaltyMbps
	}
	return UnprovenPenaltyMbps
}

// What pickFor weighs on an adaptive-cap pipe (a relay's pool to its foreign): the
// share of the room under the pipe's cap a new stream would get. A warm pipe carries a
// new download at its speed at once, a cold one climbs from the first step for 15 s.
// An open stream (maybe an idle one of a browser) takes a quarter share; a stream of
// the same user, or one opened since the load was last measured (once a second),
// takes capSpread shares, so a burst of new streams, a speed test's or several users'
// at once, spreads over the pipes instead of sharing one.
const (
	capOpenShare = 0.25
	capSpread    = 8
)

// capRoom is how much more a pipe may carry under its cap now, in Mbit/s (the cap's
// units, near enough). A heavy stream that ended here within warmHold still shows in
// the load (measured once a second) but is gone: its rate is room again, so the next
// download of a run goes to the warm pipe the last one left, not to a cold one.
func capRoom(s *YamuxSession) float64 {
	c := float64(s.CurrentCap())
	return min(max(c-s.getLoad()+freedRate(s), 0), c)
}

// freedRate is the rate, in Mbit/s, of a heavy stream that ended on s within warmHold
// (0 for none, or when s is not to be used anyway).
func freedRate(s *YamuxSession) float64 {
	if at := s.freedAt.Load(); at != 0 && time.Since(time.Unix(0, at)) < warmHold && !s.health.avoid.Load() && !s.IsDraining() {
		return float64(s.freedKbps.Load()) / 1000
	}
	return 0
}

// currentLoad is what s carries now, in Mbit/s: its measured load, which lags by
// seconds, without a heavy stream that just ended there. Else the pipe that has just
// carried an upload cleanly looks busy, and the next upload goes to an aged pipe the
// dropper may have marked.
func currentLoad(s *YamuxSession) float64 { return max(s.getLoad()-freedRate(s), 0) }

// warmHold is how long a pipe a heavy stream left keeps its room (capRoom); heavyBytes
// is what makes a stream heavy.
const (
	warmHold   = 5 * time.Second
	heavyBytes = 1 << 20
)

// streamEnded notes a stream that carried moved bytes over d: a heavy one leaves its
// rate as room (capRoom).
func (ys *YamuxSession) streamEnded(moved uint64, d time.Duration) {
	if moved < heavyBytes || d <= 0 {
		return
	}
	ys.freedKbps.Store(int64(float64(moved) * 8 / 1000 / max(d.Seconds(), 1)))
	ys.freedAt.Store(time.Now().UnixNano())
}

// capShare is what a new stream of tag would get on s.
func capShare(s *YamuxSession, tag string) float64 {
	spread := float64(s.recentOpens.Load())
	if tag != "" {
		spread += float64(s.tagged(tag))
	}
	return capRoom(s) / (1 + capOpenShare*float64(s.ActiveStreams()) + capSpread*spread)
}

// asked and heard track whether a pipe answers. They see only real traffic, so watching
// a pipe adds no regular packets an observer could recognise.
func (ys *YamuxSession) asked() {
	ys.askedAt.CompareAndSwap(0, time.Now().UnixNano())
}

func (ys *YamuxSession) heard() {
	ys.lastHeard.Store(time.Now().UnixNano())
	ys.askedAt.Store(0)
}

// silentFor is how long the pipe has owed an answer, 0 when it owes none. Anything
// from the server since the question counts as an answer: a stream whose application
// reads slowly, or not at all while its buffer is full, says nothing about the pipe.
func (ys *YamuxSession) silentFor(now time.Time) time.Duration {
	at := ys.askedAt.Load()
	if at == 0 {
		return 0
	}
	if ys.heardAt() > at {
		ys.askedAt.CompareAndSwap(at, 0) // answered: the next question starts a fresh clock
		return 0
	}
	return now.Sub(time.Unix(0, at))
}

// quietFor is how long no byte has moved on the pipe, in steps of the health check that
// calls it (holding the pool's mu). On a phone an idle pipe is one whose streams have
// all been silent for minutes: a video that plays from its buffer, or a page that waits
// for the next click, is not idle, and closing its pipe breaks the app's connection.
func (ys *YamuxSession) quietFor(now time.Time) time.Duration {
	if b := ys.CumulativeBytes(); b != ys.quietSeen || ys.quietSince.IsZero() {
		ys.quietSeen, ys.quietSince = b, now
	}
	return now.Sub(ys.quietSince)
}

func (ys *YamuxSession) setLoad(mbps float64) { ys.loadKbps.Store(int64(mbps * 1000)) }
func (ys *YamuxSession) getLoad() float64     { return float64(ys.loadKbps.Load()) / 1000 }

// PingTimeout is how long a ping of a pipe may take before it failed. It is shorter
// than the pipes' write timeout (see the yamux configs): a stream's write may wait
// longer on a lossy line than a check of the pipe should.
const PingTimeout = 10 * time.Second

// PingWithin pings s, giving up after d.
func PingWithin(s *yamux.Session, d time.Duration) (time.Duration, error) {
	type res struct {
		rtt time.Duration
		err error
	}
	ch := make(chan res, 1)
	go func() { rtt, err := s.Ping(); ch <- res{rtt, err} }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.rtt, r.err
	case <-t.C:
		return 0, yamux.ErrTimeout
	}
}
