package pool

import (
	"errors"
	"log/slog"
	"math/rand"
	"slices"
	"sync/atomic"
	"time"
)

// Pipe health (the relay's pools to its foreign and the apps' pools; a hub's pools
// keep their own rules). A pipe whose path went bad (a censor that drops a share of its packets,
// a congested route) still answers, so nothing else in the pool notices it: every
// stream on it just crawls. The health check looks at each pipe's TCP connection where
// the kernel tells (TCP_INFO on Linux and Android: the share of data segments sent
// again, and the smoothed round trip), and elsewhere at how long the pipe has owed an
// answer (an app's pool has its own stall probe for that, see probePipe). The share
// sees the losses of what the pipe sends; the losses of what it receives show only in
// the round trip.
// A bad pipe takes no new streams from then on (nothing of that shows on the wire). It
// is replaced only later, at a random moment 1-5 min on and while it is still bad, at
// most retiresPerHour times an hour per pool, and its replacement dials the same port
// (the same mimic) first: a prober that slows one flow down must not learn from a quick
// new connection, or a walk over the mimics, that it found a tunnel. It costs one
// getsockopt per pipe every health check.
const (
	// lossMinSegs is the fewest segments a pipe must send between two looks for its
	// share of retransmits to count; a quiet pipe is not judged.
	lossMinSegs = 150
	// lossBadShare is the share of retransmitted segments that makes a look bad, when
	// it is also lossBadFactor times the best pipe's: a line that loses packets on
	// every pipe alike is the line, and a new pipe would do no better.
	lossBadShare  = 0.08
	lossBadFactor = 3
	// lossAloneShare: with no other pipe sending enough to compare, the share alone
	// must be this high (a line that loses that much on one pipe is worth a new one).
	lossAloneShare = 0.2
	// rttBadFactor and rttBadFloor: a look is bad when the pipe's round trip is this
	// many times the best pipe's of the pool, and at least the floor.
	rttBadFactor = 4
	rttBadFloor  = time.Second
	// badLooks is how many bad looks in a row retire a pipe.
	badLooks = 2
	// stallRetire: without TCP_INFO, a pipe that owed an answer this long is bad.
	stallRetire = 6 * time.Second
	// retiresPerHour is how many bad pipes one pool replaces an hour at most (a probe
	// for a pipe of a lossy line counts as one).
	retiresPerHour = 3
	// lossAbsShare: a loaded pipe that loses this share is bad whatever the others do:
	// when every loaded pipe of the pool loses ~20%, the relative rule never fires. Such
	// a pipe takes no new streams, but it is replaced only when a fresh pipe dialed to
	// another port does better (lossProbeGood): the loss may be the line's, and then a
	// new pipe would gain nothing.
	lossAbsShare = 0.15
	// lossProbeGood is the most a probe may lose to count as better.
	lossProbeGood = 0.5 * lossAbsShare
)

// retireDelay is how long a bad pipe waits before it is replaced: 1-5 min.
var retireDelay = func() time.Duration { return time.Minute + time.Duration(rand.Int63n(int64(4*time.Minute))) }

// pipeHealth is what the health check remembers of a pipe; the pool's mu guards it.
type pipeHealth struct {
	segs, retrans uint32 // the counters at the last judged look
	started       bool
	bad           int         // bad looks in a row
	avoid         atomic.Bool // judged bad: pickFor places no new stream on it
	retireAt      time.Time   // when it is replaced, if still bad
	share         float64
	rtt           time.Duration
	// lineLoss: only the absolute rule found it bad (lossAbsShare), so the line may be
	// at fault; it is replaced only after a probe did better (probeFor).
	lineLoss bool
	judged   int           // looks judged so far
	probe    *YamuxSession // the fresh pipe dialed to see whether another port does better
	probed   time.Time     // when that dial was asked for
}

// look reads the pipe's TCP counters: whether the kernel told, and its round trip.
// A look is judged only once lossMinSegs went out since the last judged one.
func (ys *YamuxSession) look() (told bool, judged bool) {
	if ys.wire == nil || ys.wire.Raw == nil {
		return false, false
	}
	segs, retrans, rtt, ok := readTCPStats(ys.wire.Raw)
	if !ok {
		return false, false
	}
	h := &ys.health
	h.rtt = rtt
	if !h.started {
		h.segs, h.retrans, h.started = segs, retrans, true
		return true, false
	}
	ds, dr := segs-h.segs, retrans-h.retrans // wrap-around safe
	if ds < lossMinSegs {
		return true, false
	}
	h.segs, h.retrans = segs, retrans
	h.share = float64(dr) / float64(ds)
	h.judged++
	return true, true
}

// judgePipes updates the bad-look run of every active pipe and returns those to
// retire. With the pool's mu held.
// stall: whether a pipe without TCP counters is judged by the stall timer.
func judgePipes(sessions []*YamuxSession, now time.Time, stall bool) []*YamuxSession {
	type seen struct {
		s            *YamuxSession
		told, judged bool
	}
	var looks []seen
	var best time.Duration
	for _, s := range sessions {
		if !s.IsActive() || s.IsClosed() {
			continue
		}
		told, judged := s.look()
		looks = append(looks, seen{s, told, judged})
		if told && s.health.rtt > 0 && (best == 0 || s.health.rtt < best) {
			best = s.health.rtt
		}
	}
	// bestOther is the lowest share of the other pipes judged this look; -1 for none.
	bestOther := func(self *YamuxSession) float64 {
		b := -1.0
		for _, l := range looks {
			if l.judged && l.s != self && (b < 0 || l.s.health.share < b) {
				b = l.s.health.share
			}
		}
		return b
	}
	var out []*YamuxSession
	for _, l := range looks {
		h := &l.s.health
		var bad bool
		switch {
		case l.told:
			slow := best > 0 && h.rtt >= rttBadFloor && h.rtt >= rttBadFactor*best
			if !l.judged && !slow {
				continue // too little sent to judge: the run stands
			}
			lossy, line := false, false
			if l.judged {
				if other := bestOther(l.s); other < 0 {
					lossy = h.share >= lossAloneShare
				} else {
					lossy = h.share >= lossBadShare && h.share >= lossBadFactor*other
				}
				line = !lossy && h.share >= lossAbsShare
			}
			bad = slow || lossy || line
			if bad {
				h.lineLoss = line && !slow
			}
		case stall:
			bad = l.s.silentFor(now) >= stallRetire
		default:
			continue
		}
		if !bad {
			h.bad = 0
			continue
		}
		if h.bad++; h.bad >= badLooks {
			out = append(out, l.s)
		}
	}
	// Never the last good pipe: with nothing to move to, a bad pipe beats none. One a
	// look at most, the worst first: no burst of new connections.
	if len(out) >= len(looks) {
		// Every pipe is bad alike: only those of the absolute rule are marked, as each
		// is replaced only once a probe to another port did better.
		out = slices.DeleteFunc(out, func(s *YamuxSession) bool { return !s.health.lineLoss })
	}
	// Those already marked stay marked (retireBad); the one a look is among the others.
	out = slices.DeleteFunc(out, func(s *YamuxSession) bool { return s.health.avoid.Load() })
	if len(out) > 1 {
		worst := out[0]
		for _, s := range out[1:] {
			if s.health.share > worst.health.share || s.health.rtt > worst.health.rtt && s.health.share == worst.health.share {
				worst = s
			}
		}
		out = []*YamuxSession{worst}
	}
	return out
}

// retireBad marks the pipes judgePipes found bad (no new streams from now on), lets a
// pipe that recovered take streams again, and replaces a bad pipe once its moment came,
// within retiresPerHour. It returns how many it replaced. With np.mu held.
func (np *NodePool) retireBad(now time.Time) int {
	if !np.healthWatch {
		return 0
	}
	for _, s := range judgePipes(np.sessions, now, !np.adaptive) {
		if !s.health.avoid.Load() {
			s.health.avoid.Store(true)
			s.health.retireAt = now.Add(retireDelay())
			h := &s.health
			slog.Info("the pipe's path looks bad: no new streams on it", "node", np.Alias, "pool", np.label,
				"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5), "rtt", h.rtt.Round(time.Millisecond))
		}
	}
	np.retired = slices.DeleteFunc(np.retired, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	n := 0
	for _, s := range np.sessions {
		h := &s.health
		if !h.avoid.Load() || !s.IsActive() {
			continue
		}
		if h.bad == 0 { // it looked fine again
			h.avoid.Store(false)
			h.lineLoss, h.probed, h.probe = false, time.Time{}, nil
			continue
		}
		// A probe for it already used the hour's slot (and once it is in, the relative
		// rule may judge the old pipe against it).
		probing := !h.probed.IsZero()
		if now.Before(h.retireAt) || !probing && len(np.retired) >= retiresPerHour {
			continue
		}
		if (h.lineLoss || probing) && !np.probeBetter(s, now) {
			continue
		}
		s.SetDraining()
		if !probing {
			np.retired = append(np.retired, now)
		}
		n++
		slog.Warn("retired: the pipe's path stayed bad", "node", np.Alias, "pool", np.label,
			"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5), "rtt", h.rtt.Round(time.Millisecond),
			"age", s.Age().Round(time.Second))
		if s.wire != nil && s.wire.OnBad != nil && !probing { // else its probe replaces it
			go s.wire.OnBad()
		}
	}
	return n
}

// probeBetter is for a pipe only the absolute rule found bad, at its moment to be
// replaced: whether a fresh pipe dialed to another port did better. The first call
// dials that pipe (counted in retiresPerHour); once the probe was judged, a loss under
// lossProbeGood says the old pipe's path was bad; more says the line loses alike
// everywhere, and the old pipe stays (avoided) and is looked at again a retireDelay
// later. With np.mu held.
func (np *NodePool) probeBetter(s *YamuxSession, now time.Time) bool {
	h := &s.health
	if h.probed.IsZero() {
		h.probed, h.probe = now, nil
		np.retired = append(np.retired, now)
		slog.Info("the pipe's path looks bad: trying another port before replacing it", "node", np.Alias, "pool", np.label,
			"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5))
		go np.dialProbe(s)
		return false
	}
	p := h.probe
	later := func() { h.probed, h.probe, h.retireAt = time.Time{}, nil, now.Add(retireDelay()) }
	switch {
	case p == nil || p.IsClosed():
		if now.Sub(h.probed) > 2*time.Minute { // the probe never came: try again later
			later()
		}
		return false
	case p.health.judged == 0:
		return false // it has not carried enough to judge yet
	case p.health.avoid.Load() || p.health.bad > 0 || p.health.share >= lossProbeGood:
		slog.Info("another port loses as much: the line, not the pipe; it stays", "node", np.Alias, "pool", np.label,
			"pipe", s.id, "probe", p.id, "retransmits", int(p.health.share*100+0.5))
		later()
		if np.activeCountLocked() > np.maxConnections {
			p.SetDraining() // no better: the pool goes back to its size
		}
		return false
	}
	return true // judged, and it loses much less
}

// remote is the address the pipe's connection reaches (its port); "" when unknown.
func (ys *YamuxSession) remote() string {
	if ys.wire == nil || ys.wire.Raw == nil || ys.wire.Raw.RemoteAddr() == nil {
		return ""
	}
	return ys.wire.Raw.RemoteAddr().String()
}

// dialProbe dials the pipe probeBetter judges, to another port than old's (the dialer
// tries old's port last, see WireConn.OnProbe). It joins the pool beyond its size if
// need be: old still carries its streams. A probe that reached old's port after all
// (no other port answered) is dropped, and old waits for its next moment.
func (np *NodePool) dialProbe(old *YamuxSession) {
	np.dialing.Add(1)
	defer np.dialing.Add(-1)
	if !np.gate.acquire(np.shutdown) {
		return
	}
	reached := false
	defer func() { np.gate.release(reached) }()
	if old.wire != nil && old.wire.OnProbe != nil {
		old.wire.OnProbe()
	}
	raw, mimicType, err := np.dialer()
	if err != nil || raw == nil {
		if errors.Is(err, ErrRetrySoon) {
			np.gate.retrySoon()
		}
		slog.Warn("the probe of another port failed", "node", np.Alias, "pool", np.label, "err", err)
		return
	}
	reached = true
	p := NewYamuxSession(raw, np.baseLimitMbps, np.jitterMbps, mimicType, np.lifecycle)
	p.watched = np.watch
	p.answers = np.answers
	np.mu.Lock()
	defer np.mu.Unlock()
	switch {
	case np.stopped() || old.IsClosed() || !old.health.avoid.Load():
		p.Close()
	case p.remote() != "" && p.remote() == old.remote():
		p.Close()
		slog.Info("the probe reached the same port: no other port to try now", "node", np.Alias, "pool", np.label, "pipe", old.id)
		old.health.probed, old.health.retireAt = time.Time{}, time.Now().Add(retireDelay())
	case len(np.sessions) >= maxTotalFactor*np.maxConnections && !np.evictOldestDrainingLocked():
		p.Close()
	default:
		np.sessions = append(np.sessions, p)
		old.health.probe = p
		slog.Info("probe dialed", "node", np.Alias, "pool", np.label, "pipe", p.id, "mimic", mimicType, "for", old.id)
	}
}

// readTCPStats is tcpStats, replaced in tests.
var readTCPStats = tcpStats
