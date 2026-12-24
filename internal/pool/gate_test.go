package pool

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// Failures in a row make the next dial wait longer, with jitter and up to the limit; a
// success or a reset ends the wait.
func TestDialGateBackoff(t *testing.T) {
	g := newDialGate(2, 8*time.Second)
	stop := make(chan struct{})
	wait := func() time.Duration { g.mu.Lock(); defer g.mu.Unlock(); return time.Until(g.until) }
	for i, limit := range []time.Duration{firstDialWait, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second} {
		g.mu.Lock()
		g.until = time.Time{} // as if the wait had passed
		g.mu.Unlock()
		if !g.acquire(stop) {
			t.Fatal("acquire failed")
		}
		g.release(false)
		if w := wait(); w < limit/2-time.Millisecond || w > limit*3/2 {
			t.Errorf("failure %d: waits %v, want %v ±50 %%", i+1, w, limit)
		}
	}
	g.reset()
	if w := wait(); w > 0 {
		t.Fatalf("reset left a wait of %v", w)
	}
	g.acquire(stop)
	g.release(false)
	g.mu.Lock()
	g.until = time.Time{}
	g.mu.Unlock()
	g.acquire(stop)
	g.release(true)
	if wait() > 0 || g.fails != 0 {
		t.Fatal("a success did not clear the backoff")
	}
}

// acquire gives way to stop, during a wait and while every slot is taken.
func TestDialGateStops(t *testing.T) {
	g := newDialGate(1, time.Minute)
	stop := make(chan struct{})
	g.acquire(stop)
	g.release(false) // waits about a second now
	g.acquire(stop)  // and the only slot is taken
	done := make(chan bool)
	go func() { done <- g.acquire(stop) }()
	close(stop)
	select {
	case ok := <-done:
		if ok {
			t.Fatal("acquire went through after stop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("acquire did not give way to stop")
	}
}

// At most slots dials run at once.
func TestDialGateSlots(t *testing.T) {
	g := newDialGate(3, time.Minute)
	stop := make(chan struct{})
	var now, most atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.acquire(stop)
			n := now.Add(1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(10 * time.Millisecond)
			now.Add(-1)
			g.release(true)
		}()
	}
	wg.Wait()
	if most.Load() > 3 {
		t.Fatalf("%d dials at once, want at most 3", most.Load())
	}
}

// The hub's watchdog does not wait for dials, and counts those under way: a server that
// answers slowly gets min dials, not min more at every check (R3).
func TestHubWatchdogDoesNotBlock(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	slow := func() (*yamux.Session, string, error) {
		calls.Add(1)
		<-release
		return nil, "", errors.New("refused")
	}
	np := &NodePool{Alias: "n", label: "tcp", minConnections: 4, maxConnections: 6, dialer: slow,
		lifecycle: NewLifecyclePolicy("w"), shutdown: make(chan struct{}), gate: newDialGate(hubDialSlots, hubDialMaxWait)}
	defer close(release)
	defer close(np.shutdown)
	began := time.Now()
	for range 3 {
		np.evaluateHealthAndScale()
	}
	if took := time.Since(began); took > 500*time.Millisecond {
		t.Fatalf("the health checks took %v: they wait for dials", took)
	}
	if d := np.dialing.Load(); d != 4 {
		t.Fatalf("%d dials under way, want the 4 of the minimum", d)
	}
	time.Sleep(200 * time.Millisecond)
	if c := calls.Load(); c > hubDialSlots {
		t.Fatalf("%d dials ran at once, want at most %d", c, hubDialSlots)
	}
}

// A pipe that cannot open a stream is skipped for the next best (R4).
func TestOpenStreamTriesAnotherPipe(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{})}
	// The first pipe is the preferred one (no load) but its server said go away.
	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cs, _ := yamux.Client(a, cfg)
	ss, _ := yamux.Server(b, cfg)
	t.Cleanup(func() { cs.Close(); ss.Close() })
	if err := ss.GoAway(); err != nil {
		t.Fatal(err)
	}
	gone := NewYamuxSession(cs, 60, 0, "tls", NewLifecyclePolicy("w"))
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := cs.OpenStream(); errors.Is(err, yamux.ErrRemoteGoAway) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the go-away did not arrive")
		}
	}
	sess, _, err := fakeDialer()
	if err != nil {
		t.Fatal(err)
	}
	good := NewYamuxSession(sess, 60, 0, "tls", NewLifecyclePolicy("w"))
	t.Cleanup(func() { good.Close() })
	good.setLoad(5) // busier, so tried second
	np.sessions = []*YamuxSession{gone, good}
	st, err := np.getStreamLeastLoaded()
	if err != nil {
		t.Fatalf("no stream: %v", err)
	}
	defer st.Close()
	if st.(*monitoredStream).parent != good {
		t.Fatal("the stream is not on the working pipe")
	}
}

// At the session cap a fresh pipe evicts the draining pipe that cuts least: an empty
// one before one whose stream still moves data.
func TestEvictPrefersQuietDrainer(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{})}
	mk := func(streams bool, drained time.Duration) *YamuxSession {
		sess, _, err := fakeDialer()
		if err != nil {
			t.Fatal(err)
		}
		ys := NewYamuxSession(sess, 60, 0, "tls", NewLifecyclePolicy("w"))
		t.Cleanup(func() { ys.Close() })
		if streams {
			if _, err := ys.OpenStream(); err != nil {
				t.Fatal(err)
			}
		}
		ys.SetDraining()
		ys.mu.Lock()
		ys.drainingSince = time.Now().Add(-drained)
		ys.mu.Unlock()
		np.sessions = append(np.sessions, ys)
		return ys
	}
	busy := mk(true, time.Hour) // drained longest, but carries a stream
	empty := mk(false, time.Minute)
	np.mu.Lock()
	ok := np.evictOldestDrainingLocked()
	np.mu.Unlock()
	if !ok || !empty.IsClosed() || busy.IsClosed() {
		t.Fatalf("evicted the wrong pipe: empty closed %v, busy closed %v", empty.IsClosed(), busy.IsClosed())
	}
	np.sessions = []*YamuxSession{busy}

	// A drainer whose stream still moves data (an upload) is not cut for a slot while
	// the pool has its minimum of active pipes; the new pipe waits.
	sess, _, err := fakeDialer()
	if err != nil {
		t.Fatal(err)
	}
	active := NewYamuxSession(sess, 60, 0, "tls", NewLifecyclePolicy("w"))
	t.Cleanup(func() { active.Close() })
	np.sessions = append(np.sessions, active)
	np.minConnections, np.maxConnections = 1, 1
	np.mu.Lock()
	busy.quietSeen, busy.quietSince = busy.CumulativeBytes(), time.Now() // it just moved data
	ok, full := np.evictOldestDrainingLocked(), np.fullLocked()
	np.mu.Unlock()
	if ok || busy.IsClosed() || !full {
		t.Fatalf("a busy drainer was cut for a slot: evicted %v, full %v", ok, full)
	}
	// Quiet long enough, it may go.
	np.mu.Lock()
	busy.quietSince = time.Now().Add(-evictBusyAfter - time.Second)
	ok = np.evictOldestDrainingLocked()
	np.mu.Unlock()
	if !ok || !busy.IsClosed() {
		t.Fatal("a quiet drainer was kept")
	}
}

// A dial that failed with ErrRetrySoon waits 2 s, 4 s, then 6 s at most (±20%), however
// long the failures before it: a key a relay learns a moment later works within ~10 s.
func TestGateRetrySoon(t *testing.T) {
	g := newDialGate(1, userDialMaxWait)
	for range 6 { // a long run of ordinary failures: up to 10 s ±50 %
		g.slots <- struct{}{}
		g.release(false)
	}
	for _, want := range []time.Duration{6, 6} {
		g.slots <- struct{}{}
		g.retrySoon()
		g.release(false)
		if w := time.Until(g.until); w > want*time.Second*6/5 || w < want*time.Second*4/5-time.Millisecond {
			t.Fatalf("waits %v, want about %v s", w, want)
		}
	}
	g = newDialGate(1, userDialMaxWait)
	for _, want := range []time.Duration{2, 4, 6, 6} {
		g.slots <- struct{}{}
		g.retrySoon()
		g.release(false)
		if w := time.Until(g.until); w > want*time.Second*6/5 || w < want*time.Second*4/5-10*time.Millisecond {
			t.Fatalf("waits %v, want about %v s", w, want)
		}
	}
}

// A relay that keeps refusing the key (ErrRefused, after the short retries): the waits
// grow from 15 s, doubling to 4 min (±25%), and only one dial runs at a time while
// refused. A dial that works, or a network change (reset), starts fresh.
func TestGateRefusedBacksOff(t *testing.T) {
	g := newDialGate(userDialSlots, userDialMaxWait)
	for _, want := range []time.Duration{15, 30, 60, 120, 240, 240} {
		g.until = time.Time{} // no waiting in the test
		if !g.acquire(nil) {
			t.Fatal("no slot")
		}
		g.markFailure(fmt.Errorf("%w: handshake", ErrRefused))
		g.release(false)
		w := time.Until(g.until)
		if lo, hi := want*time.Second*3/4-time.Second, want*time.Second*5/4; w < lo || w > hi {
			t.Fatalf("waits %v, want about %v s", w, want)
		}
	}
	// One at a time while refused: a second dial waits for the first to end.
	g.until = time.Time{}
	if !g.acquire(nil) {
		t.Fatal("no slot")
	}
	second := make(chan struct{})
	go func() {
		if g.acquire(nil) {
			close(second)
		}
	}()
	select {
	case <-second:
		t.Fatal("two dials at once while refused")
	case <-time.After(3 * refusedPoll):
	}
	g.mu.Lock()
	g.refused = 0 // as if the first dial worked: the second may go
	g.mu.Unlock()
	select {
	case <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("the second dial never went")
	}
	g.release(true)
	g.release(true)
	g.until = time.Time{}
	if !g.acquire(nil) {
		t.Fatal("no slot")
	}
	g.markFailure(ErrRefused)
	g.release(false)
	g.reset() // a network change
	if g.refused != 0 || !g.until.IsZero() || g.inflight != 0 {
		t.Fatalf("reset left refused %d, until %v, inflight %d", g.refused, g.until, g.inflight)
	}
}
