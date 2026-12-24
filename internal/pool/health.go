package pool

import (
	"log/slog"
	"math/rand"
	"net"
	"slices"
	"sync/atomic"
	"syscall"
	"time"
)

// Pipe health. A pipe whose path went bad (a censor that drops a share of its packets,
// a congested route) still answers, so nothing else in the pool notices it: every
// stream on it just crawls. The health check looks at each pipe's TCP connection where
// the kernel tells (TCP_INFO on Linux and Android: the share of data segments sent
// again, and the smoothed round trip), and elsewhere at how long the pipe has owed an
// answer (an app's pool has its own stall probe for that, see probePipe). The share
// sees the losses of what the pipe sends; the losses of what it receives show only in
// the round trip. It costs one getsockopt per pipe every health check.
//
// Two rules:
//   - The relative one (the relay's pools to its foreign and the apps' pools): a pipe
//     that loses far more than the best of its pool, or whose round trip is far
//     above, takes no new streams from then on (nothing of that shows on the wire).
//     It is replaced only later, at a random moment 1-5 min on and while it is still
//     bad, at most retiresPerHour times an hour per pool, and its replacement dials
//     the same port (the same mimic) first: a prober that slows one flow down must not
//     learn from a quick new connection, or a walk over the mimics, that it found a
//     tunnel.
//   - The flag (every pool, hubs too): a per-flow dropper on some paths drops ~20% of
//     the packets of a TCP flow, both ways and for its whole life, when the flow
//     carried little in its first seconds. Such a pipe never recovers. A pipe that
//     loses LossFlagShare or more over LossFlagMinBytes, in LossFlagLooks checks in a
//     row, is flagged for good: no new streams at once; a few seconds on (random) a
//     fresh pipe is dialed to its port, and only once it is in does the flagged pipe
//     drain (it closes once its streams end, never cutting one). These replacements
//     have their own hourly cap.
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
	// retiresPerHour is how many bad pipes one pool replaces an hour at most.
	retiresPerHour = 3
	// segBytes is about what one data segment carries, to turn bytes into segments.
	segBytes = 1400
)

// The flag and the early window, tunable: the dropper's numbers may change.
var (
	// LossFlagShare is the share of segments sent again that flags a pipe.
	LossFlagShare = 0.11
	// LossFlagMinBytes is how much a pipe must send, over the LossFlagLooks checks
	// together, for its share to count.
	LossFlagMinBytes = 2 << 20
	// LossFlagLooks is how many checks in a row flag a pipe.
	LossFlagLooks = 2
	// FastFlagShare and FastFlagMinBytes: a clear loss flags a pipe sooner, on a smaller
	// sample. A pipe that loses FastFlagShare or more in each of FastFlagLooks judged
	// checks in a row (each of lossMinSegs segments at least), FastFlagMinBytes in all,
	// is flagged without waiting for LossFlagMinBytes: an aged pipe the dropper slowed
	// sends little, and its upload would time out first. Ordinary mobile loss (a few
	// percent, or one bad check) stays under it.
	FastFlagShare    = 0.15
	FastFlagMinBytes = 256 << 10
	FastFlagLooks    = 2
	// FlagReplacesPerHour is how many flagged pipes one pool replaces an hour at most.
	FlagReplacesPerHour = 20
	// FlagReplaceMin and FlagReplaceMax bound the random wait before a flagged pipe's
	// replacement is dialed: no reaction an observer could time.
	FlagReplaceMin = 2 * time.Second
	FlagReplaceMax = 15 * time.Second
	// CleanBytes is how much a pipe must have sent, losing under CleanShare, to be
	// known clean (pickFor prefers it for new streams).
	CleanBytes = 3 << 20
	CleanShare = 0.01
	// EarlyWindow and EarlyBytes: a pipe that moved under EarlyBytes by EarlyWindow
	// old is likely marked by the dropper; it is not kept for hours (an SSH pipe's
	// lifetime) but recycled on the other mimics' lifetime schedule (minutes, random).
	EarlyWindow = 20 * time.Second
	EarlyBytes  = uint64(3 << 20)
	// PrimeEarlyBytes would have a fresh pipe carry this much early so the dropper
	// leaves it alone. Off (0): the owner has not decided; nothing reads it yet but
	// primePipe.
	PrimeEarlyBytes = 0
)

// retireDelay is how long a bad pipe waits before it is replaced: 1-5 min.
var retireDelay = func() time.Duration { return time.Minute + time.Duration(rand.Int63n(int64(4*time.Minute))) }

// flagDelay is how long a flagged pipe waits before its replacement is dialed.
var flagDelay = func() time.Duration {
	return FlagReplaceMin + time.Duration(rand.Int63n(int64(max(FlagReplaceMax-FlagReplaceMin, 1))))
}

// pipeHealth is what the health check remembers of a pipe; the pool's mu guards it.
type pipeHealth struct {
	segs, retrans uint32 // the counters at the last judged look
	started       bool
	bad           int         // bad looks in a row
	avoid         atomic.Bool // judged bad: pickFor places no new stream on it
	retireAt      time.Time   // when it is replaced, if still bad
	share         float64
	rtt           time.Duration

	// The flag: winSegs/winRetrans what was sent since the window began, winLooks the
	// checks in it.
	winSegs, winRetrans uint64
	winLooks            int
	// fastRun/fastSegs: the judged checks in a row at FastFlagShare or more, and what
	// they sent.
	fastRun   int
	fastSegs  uint64
	flagged   atomic.Bool // for good (see LossFlagShare)
	replaceAt time.Time   // when its replacement is dialed
	replacing bool        // that dial is under way
	// sentSegs/sentRetrans: the whole life's, for clean.
	sentSegs, sentRetrans uint64
	clean                 atomic.Bool // sent CleanBytes losing under CleanShare
	early                 bool        // the early window was looked at
	filled                atomic.Bool // moved EarlyBytes within EarlyWindow
}

// proven reports whether the pipe is known clean: it sent CleanBytes losing almost
// nothing, or it moved EarlyBytes while young, which the dropper leaves alone for good.
// The second is known at once, the first only at the next check (10 s): an upload right
// after another one needs the answer in between.
func (h *pipeHealth) proven() bool {
	return !h.flagged.Load() && (h.clean.Load() || h.filled.Load())
}

// look reads the pipe's TCP counters: whether the kernel told, and its round trip.
// A look is judged only once lossMinSegs went out since the last judged one; flag: it
// also counts for the flag.
func (ys *YamuxSession) look(flag bool) (told bool, judged bool) {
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
	if flag {
		h.flagLook(uint64(ds), uint64(dr))
	}
	return true, true
}

// flagLook counts a judged look into the flag's window and the pipe's life.
func (h *pipeHealth) flagLook(ds, dr uint64) {
	h.sentSegs += ds
	h.sentRetrans += dr
	if h.sentSegs*segBytes >= uint64(CleanBytes) {
		h.clean.Store(float64(h.sentRetrans) < CleanShare*float64(h.sentSegs) && !h.flagged.Load())
	}
	if h.flagged.Load() {
		return
	}
	if float64(dr) >= FastFlagShare*float64(ds) {
		h.fastRun++
		h.fastSegs += ds
	} else {
		h.fastRun, h.fastSegs = 0, 0
	}
	if h.fastRun >= FastFlagLooks && h.fastSegs*segBytes >= uint64(FastFlagMinBytes) {
		h.flagged.Store(true)
		h.clean.Store(false)
		return
	}
	h.winSegs += ds
	h.winRetrans += dr
	h.winLooks++
	if h.winLooks < LossFlagLooks {
		return
	}
	if h.winSegs*segBytes < uint64(LossFlagMinBytes) {
		// Too little for the share to count yet: keep the window, its last look slides.
		return
	}
	if float64(h.winRetrans) >= LossFlagShare*float64(h.winSegs) {
		h.flagged.Store(true)
		h.clean.Store(false)
	}
	h.winSegs, h.winRetrans, h.winLooks = 0, 0, 0
}

// judgePipes updates the bad-look run of every active pipe and returns those to
// retire by the relative rule. With the pool's mu held.
// stall: whether a pipe without TCP counters is judged by the stall timer.
// relative: whether the relative rule applies; flag: whether the flag does.
func judgePipes(sessions []*YamuxSession, now time.Time, stall, relative, flag bool) []*YamuxSession {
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
		told, judged := s.look(flag)
		looks = append(looks, seen{s, told, judged})
		if told && s.health.rtt > 0 && (best == 0 || s.health.rtt < best) {
			best = s.health.rtt
		}
	}
	if !relative {
		return nil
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
		if h.flagged.Load() {
			continue // replaced by the flag's rule
		}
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
// pipe that recovered take streams again, replaces a bad pipe once its moment came,
// within retiresPerHour, and has flagged pipes replaced (replaceFlagged). It returns
// how many it retired. With np.mu held.
func (np *NodePool) retireBad(now time.Time) int {
	if !np.healthWatch && !np.lossWatch {
		return 0
	}
	for _, s := range judgePipes(np.sessions, now, !np.adaptive && np.healthWatch, np.healthWatch, np.lossWatch) {
		if !s.health.avoid.Load() {
			s.health.avoid.Store(true)
			s.health.retireAt = now.Add(retireDelay())
			h := &s.health
			slog.Info("the pipe's path looks bad: no new streams on it", "node", np.Alias, "pool", np.label,
				"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5), "rtt", h.rtt.Round(time.Millisecond))
		}
	}
	np.replaceFlagged(now)
	np.recycleLate(now)
	np.retired = slices.DeleteFunc(np.retired, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	n := 0
	for _, s := range np.sessions {
		h := &s.health
		if !h.avoid.Load() || !s.IsActive() || h.flagged.Load() {
			continue
		}
		if h.bad == 0 { // it looked fine again
			h.avoid.Store(false)
			continue
		}
		if now.Before(h.retireAt) || len(np.retired) >= retiresPerHour {
			continue
		}
		s.SetDraining()
		np.retired = append(np.retired, now)
		n++
		slog.Warn("retired: the pipe's path stayed bad", "node", np.Alias, "pool", np.label,
			"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5), "rtt", h.rtt.Round(time.Millisecond),
			"age", s.Age().Round(time.Second))
		if s.wire != nil && s.wire.OnBad != nil {
			go s.wire.OnBad()
		}
	}
	return n
}

// replaceFlagged marks newly flagged pipes (no new streams) and, at each one's random
// moment and within FlagReplacesPerHour, dials its replacement. With np.mu held.
func (np *NodePool) replaceFlagged(now time.Time) {
	np.flagReplaced = slices.DeleteFunc(np.flagReplaced, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	for _, s := range np.sessions {
		h := &s.health
		if !h.flagged.Load() || !s.IsActive() || s.IsClosed() {
			continue
		}
		if !h.avoid.Load() {
			h.avoid.Store(true)
			h.replaceAt = now.Add(flagDelay())
			slog.Info("the pipe loses packets for good: no new streams on it", "node", np.Alias, "pool", np.label,
				"mimic", s.mimicType, "pipe", s.id, "retransmits", int(h.share*100+0.5), "age", s.Age().Round(time.Second))
			continue
		}
		if h.replacing || now.Before(h.replaceAt) || len(np.flagReplaced) >= FlagReplacesPerHour {
			continue
		}
		h.replacing = true
		np.flagReplaced = append(np.flagReplaced, now)
		go np.dialReplacement(s)
	}
}

// dialReplacement dials a fresh pipe for a flagged one, to its port first (OnBad), and
// once that pipe is in, drains the flagged one: it closes once its streams end. The
// fresh pipe joins beyond the pool's size if need be (the flagged one still carries its
// streams). A dial that failed is tried again a random moment later.
func (np *NodePool) dialReplacement(old *YamuxSession) {
	np.dialing.Add(1)
	defer np.dialing.Add(-1)
	retry := func() {
		np.mu.Lock()
		old.health.replacing, old.health.replaceAt = false, time.Now().Add(flagDelay())
		np.mu.Unlock()
	}
	if !np.gate.acquire(np.shutdown) {
		retry()
		return
	}
	reached := false
	defer func() { np.gate.release(reached) }()
	if old.wire != nil && old.wire.OnBad != nil {
		old.wire.OnBad()
	}
	raw, mimicType, err := np.dialer()
	if err != nil || raw == nil {
		np.gate.markFailure(err)
		slog.Warn("the replacement of a flagged pipe failed", "node", np.Alias, "pool", np.label, "err", err)
		retry()
		return
	}
	reached = true
	p := NewYamuxSession(raw, np.baseLimitMbps, np.jitterMbps, mimicType, np.lifecycle)
	p.watched = np.watch
	p.answers = np.answers
	np.mu.Lock()
	defer np.mu.Unlock()
	switch {
	case np.stopped() || old.IsClosed():
		p.Close()
		return
	case len(np.sessions) >= maxTotalFactor*np.maxConnections && !np.evictOldestDrainingLocked():
		p.Close()
		old.health.replacing, old.health.replaceAt = false, time.Now().Add(flagDelay())
		return
	}
	np.sessions = append(np.sessions, p)
	old.SetDraining()
	slog.Info("replaced a flagged pipe: it drains", "node", np.Alias, "pool", np.label,
		"pipe", old.id, "by", p.id, "mimic", mimicType, "streams", old.ActiveStreams())
	primePipe(p)
}

// recycleLate shortens the life of a pipe that moved under EarlyBytes by EarlyWindow
// old: it likely carries the dropper's mark, so it is not kept for hours but retires
// on the other mimics' lifetime schedule (random minutes; never a fixed period). With
// np.mu held.
func (np *NodePool) recycleLate(now time.Time) {
	for _, s := range np.sessions {
		h := &s.health
		if h.early || now.Sub(s.bornAt) < EarlyWindow {
			continue
		}
		h.early = true
		if s.CumulativeBytes() >= EarlyBytes {
			continue
		}
		life, _ := np.lifecycle.roll("")
		s.cutLife(life)
	}
}

// primePipe is the hook for PrimeEarlyBytes: it does nothing while that is off (0).
func primePipe(*YamuxSession) {}

// socketOf finds the socket under a connection that wraps it: the first of the chain
// (NetConn, as a tls.Conn has, or Unwrap) that is a syscall.Conn; nil for none.
func socketOf(c net.Conn) syscall.Conn {
	for range 8 {
		if sc, ok := c.(syscall.Conn); ok {
			return sc
		}
		switch w := c.(type) {
		case interface{ NetConn() net.Conn }:
			c = w.NetConn()
		case interface{ Unwrap() net.Conn }:
			c = w.Unwrap()
		default:
			return nil
		}
		if c == nil {
			return nil
		}
	}
	return nil
}

// readTCPStats is tcpStats, replaced in tests.
var readTCPStats = tcpStats

// TCPStats is tcpStats for other packages' tests of their pipe wrappers.
func TCPStats(c net.Conn) (segs, retrans uint32, rtt time.Duration, ok bool) { return tcpStats(c) }
