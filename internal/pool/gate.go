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

	mu    sync.Mutex
	fails int
	until time.Time // no dial starts before this
	soon  bool      // the failed dial ending now asked for a short wait (ErrRetrySoon)
}

// ErrRetrySoon marks a dial that failed in a way soon over: a relay that refused a key
// it may learn within a moment (the dialer marks only the first minutes of a refusal run). The gate then waits 2 s, 4 s, then 6 s at most (±20%),
// so the key works within about 10 s, instead of up to its full wait.
var ErrRetrySoon = errors.New("retry soon")

const (
	soonWait    = 2 * time.Second
	soonWaitMax = 6 * time.Second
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
		g.mu.Unlock()
		if wait <= 0 {
			return true
		}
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
	if ok {
		g.fails, g.until = 0, time.Time{}
	} else {
		g.fails++
		wait := min(firstDialWait<<min(g.fails-1, 10), g.maxWait)
		wait = wait/2 + time.Duration(rand.Int63n(int64(wait))) // 50-150 %
		if g.soon {
			wait = min(soonWait<<min(g.fails-1, 2), soonWaitMax)
			wait = wait*4/5 + time.Duration(rand.Int63n(int64(wait)*2/5)) // 80-120 %
			g.until = time.Time{}
		}
		g.soon = false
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
	g.fails, g.until = 0, time.Time{}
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
