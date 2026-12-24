package pool

import (
	"errors"
	"math/rand"
	"sync"
	"time"
)

// dialGate paces the dials of one server, shared by its two sub-pools. At most slots
// dials run at once, and after a dial that failed (every endpoint of the server
// refused or timed out: see the DialFunc) the next waits, longer after each failure in
// a row, with jitter. A blocked server then sees a dial now and then instead of a
// steady stream of SYNs and handshakes, and the pool's watchdog never waits on it.
type dialGate struct {
	slots   chan struct{}
	maxWait time.Duration

	mu       sync.Mutex
	fails    int
	until    time.Time // no dial starts before this
	soon     bool      // the failed dial ending now asked for a short wait (ErrRetrySoon)
	refusal  bool      // the failed dial ending now was refused for good (ErrRefused)
	refused  int       // dials refused in a row (ErrRetrySoon or ErrRefused); 0: none
	inflight int       // dials acquire let through and release has not ended
}

// ErrRetrySoon marks a dial that failed in a way soon over: a relay that refused a key
// it may learn within a moment (the dialer marks only the first refusedRetryFor of a
// refusal run). The gate then waits 2 s, 4 s, then 6 s at most (±20%), so the key works
// within about 10 s, instead of up to its full wait.
var ErrRetrySoon = errors.New("retry soon")

// ErrRefused marks a dial a relay refused after that: the key is likely gone (a removed
// or re-keyed user). The gate backs off from refusedWait, doubling up to
// refusedWaitMax (±25%), so the relay sees a failed login every few minutes, not a
// steady stream. A network change (reset) or a new connection starts fresh.
var ErrRefused = errors.New("refused")

const (
	soonWait       = 2 * time.Second
	soonWaitMax    = 6 * time.Second
	refusedWait    = 15 * time.Second
	refusedWaitMax = 4 * time.Minute
	// refusedPoll is how often a dial waiting for the one refused dial in flight looks.
	refusedPoll = 250 * time.Millisecond
)

// retrySoon makes the next failed release wait the short way.
func (g *dialGate) retrySoon() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.soon = true
	g.mu.Unlock()
}

// refuse makes the next failed release back off as for a refused key.
func (g *dialGate) refuse() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.refusal = true
	g.mu.Unlock()
}

// markFailure tells the gate how a dial failed (see ErrRetrySoon, ErrRefused).
func (g *dialGate) markFailure(err error) {
	switch {
	case errors.Is(err, ErrRefused):
		g.refuse()
	case errors.Is(err, ErrRetrySoon):
		g.retrySoon()
	}
}

// Hub and client gates. A phone must come back fast when its network does, so its
// waits stay short (and Check clears them); the hub serves a blocked server less often.
const (
	hubDialSlots    = 3
	hubDialMaxWait  = time.Minute
	userDialSlots   = 8
	userDialMaxWait = 10 * time.Second
	firstDialWait   = time.Second
)

func newDialGate(slots int, maxWait time.Duration) *dialGate {
	return &dialGate{slots: make(chan struct{}, slots), maxWait: maxWait}
}

// acquire waits for a free slot and the end of any backoff. It returns false when stop
// closed first. A nil gate lets every dial through.
func (g *dialGate) acquire(stop <-chan struct{}) bool {
	if g == nil {
		return true
	}
	for {
		select {
		case g.slots <- struct{}{}:
		case <-stop:
			return false
		}
		g.mu.Lock()
		wait := time.Until(g.until)
		if wait <= 0 && g.refused > 0 && g.inflight > 0 {
			wait = refusedPoll // refused: one dial at a time
		} else if wait <= 0 {
			g.inflight++
			g.mu.Unlock()
			return true
		}
		g.mu.Unlock()
		<-g.slots // waiting must not hold a slot
		if !sleepUnless(stop, wait) {
			return false
		}
	}
}

// release ends a dial that acquire let through, with whether it worked.
func (g *dialGate) release(ok bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.inflight = max(g.inflight-1, 0)
	if ok {
		g.fails, g.until, g.refused = 0, time.Time{}, 0
	} else {
		g.fails++
		wait := min(firstDialWait<<min(g.fails-1, 10), g.maxWait)
		wait = wait/2 + time.Duration(rand.Int63n(int64(wait))) // 50-150 %
		switch {
		case g.refusal:
			g.refused++
			wait = min(refusedWait<<min(g.refused-1, 8), refusedWaitMax)
			wait = wait*3/4 + time.Duration(rand.Int63n(int64(wait)/2)) // 75-125 %
		case g.soon:
			g.refused++
			wait = min(soonWait<<min(g.fails-1, 2), soonWaitMax)
			wait = wait*4/5 + time.Duration(rand.Int63n(int64(wait)*2/5)) // 80-120 %
			g.until = time.Time{}
		default:
			g.refused = 0
		}
		g.soon, g.refusal = false, false
		if u := time.Now().Add(wait); u.After(g.until) {
			g.until = u
		}
	}
	g.mu.Unlock()
	<-g.slots
}

// reset ends a backoff: the network changed, so earlier failures say nothing now.
func (g *dialGate) reset() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.fails, g.until, g.refused = 0, time.Time{}, 0
	g.mu.Unlock()
}

// sleepUnless waits for d and reports whether stop stayed open.
func sleepUnless(stop <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-stop:
			return false
		default:
			return true
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-stop:
		return false
	case <-t.C:
		return true
	}
}
