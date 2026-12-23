package pool

import (
	"log/slog"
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
// A bad pipe takes no new streams; it drains, the pool dials a replacement, and its
// port rests for a while so that the replacement comes up on another mimic. It costs
// one getsockopt per pipe every health check and sends nothing.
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
)

// pipeHealth is what the health check remembers of a pipe; the pool's mu guards it.
type pipeHealth struct {
	segs, retrans uint32 // the counters at the last judged look
	started       bool
	bad           int // bad looks in a row
	share         float64
	rtt           time.Duration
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
			lossy := false
			if l.judged {
				if other := bestOther(l.s); other < 0 {
					lossy = h.share >= lossAloneShare
				} else {
					lossy = h.share >= lossBadShare && h.share >= lossBadFactor*other
				}
			}
			bad = slow || lossy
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
		return nil
	}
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

// retireBad drains the pipes judgePipes found bad and rests their ports. With np.mu held.
func (np *NodePool) retireBad(now time.Time) int {
	if !np.healthWatch {
		return 0
	}
	bad := judgePipes(np.sessions, now, !np.adaptive)
	for _, s := range bad {
		s.SetDraining()
		h := s.health
		slog.Warn("retired: the pipe's path is bad, moving its new streams to the others", "node", np.Alias, "pool", np.label,
			"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5), "rtt", h.rtt.Round(time.Millisecond),
			"age", s.Age().Round(time.Second))
		if s.wire != nil && s.wire.OnBad != nil {
			go s.wire.OnBad()
		}
	}
	return len(bad)
}

// readTCPStats is tcpStats, replaced in tests.
var readTCPStats = tcpStats
