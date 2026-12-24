package pool

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// onDemandPool is a pool of n old pipes that carried little (perhaps marked), whose
// dialer the test sets.
func onDemandPool(t *testing.T, n int) (*NodePool, []*YamuxSession) {
	t.Helper()
	np, pipes, _ := healthPool(t, n)
	np.lossWatch = true
	np.minConnections, np.maxConnections = 1, 8
	np.gate = newDialGate(2, userDialMaxWait)
	for _, p := range pipes {
		p.bornAt = time.Now().Add(-time.Minute)
	}
	return np, pipes
}

func freshOf(np *NodePool, old []*YamuxSession) *YamuxSession {
	np.mu.RLock()
	defer np.mu.RUnlock()
	for _, s := range np.sessions {
		found := false
		for _, o := range old {
			found = found || o == s
		}
		if !found {
			return s
		}
	}
	return nil
}

// A new stream with no clean or young pipe to go to gets a fresh pipe; the next one,
// within the gap, gets no new dial but goes to that young pipe.
func TestNewStreamGetsAFreshPipe(t *testing.T) {
	np, pipes := onDemandPool(t, 2)
	np.dialer = fakeDialer
	st, err := np.getStreamFor("")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fresh := freshOf(np, pipes)
	if fresh == nil || fresh.ActiveStreams() != 1 {
		t.Fatalf("the stream did not take a fresh pipe: %v", fresh)
	}
	st2, err := np.getStreamFor("")
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if n := len(np.sessions); n != 3 || fresh.ActiveStreams() != 2 {
		t.Fatalf("%d pipes, %d streams on the fresh one", n, fresh.ActiveStreams())
	}
}

// A pipe known clean with room takes the stream: no dial.
func TestCleanPipeNeedsNoFreshDial(t *testing.T) {
	np, pipes := onDemandPool(t, 2)
	np.dialer = func() (*yamux.Session, string, error) { t.Error("dialed"); return nil, "", net.ErrClosed }
	pipes[1].health.clean.Store(true)
	st, err := np.getStreamFor("")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if pipes[1].ActiveStreams() != 1 {
		t.Fatal("the clean pipe did not take the stream")
	}
}

// A fresh pipe slower than OnDemandWait: the stream goes to an existing pipe at once,
// and the fresh one still joins the pool. The dials are capped a minute.
func TestSlowFreshPipeAndCap(t *testing.T) {
	np, pipes := onDemandPool(t, 1)
	release := make(chan struct{})
	np.dialer = func() (*yamux.Session, string, error) {
		<-release
		return fakeDialer()
	}
	began := time.Now()
	st, err := np.getStreamFor("")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if took := time.Since(began); took > OnDemandWait+time.Second || pipes[0].ActiveStreams() != 1 {
		t.Fatalf("took %v; streams on the old pipe %d", took, pipes[0].ActiveStreams())
	}
	close(release)
	for range 500 {
		if freshOf(np, pipes) != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if freshOf(np, pipes) == nil {
		t.Fatal("the fresh pipe never joined")
	}
	np.mu.Lock()
	np.onDemandAt = nil
	for range OnDemandPerMinute {
		np.onDemandAt = append(np.onDemandAt, time.Now())
	}
	np.onDemandNext = time.Time{}
	due := np.freshDueLocked(time.Now())
	np.mu.Unlock()
	if due {
		t.Fatal("more fresh dials than the minute's cap")
	}
}

// An adaptive-cap pool grows when its pipes are loaded, not only when one is at its
// cap; an idle one does not.
func TestGrowOnLoad(t *testing.T) {
	np, pipes, _ := healthPool(t, 4)
	np.capAdaptive, np.minConnections, np.maxConnections = true, 4, 24
	np.gate = newDialGate(2, userDialMaxWait)
	dialed := make(chan struct{}, 4)
	np.dialer = func() (*yamux.Session, string, error) { dialed <- struct{}{}; return fakeDialer() }
	np.growOnLoad(time.Now())
	select {
	case <-dialed:
		t.Fatal("an idle pool grew")
	case <-time.After(100 * time.Millisecond):
	}
	for _, p := range pipes {
		p.setLoad(45) // 180 Mbit/s over four pipes, none near its cap
	}
	np.growOnLoad(time.Now())
	for range 2 {
		select {
		case <-dialed:
		case <-time.After(5 * time.Second):
			t.Fatal("a loaded pool did not grow by two")
		}
	}
	np.growOnLoad(time.Now()) // within the pause: nothing more
	select {
	case <-dialed:
		t.Fatal("grew again within the pause")
	case <-time.After(200 * time.Millisecond):
	}
}

// An idle hour of a relay's pool (4 SSH pipes, a key sync every 15 s, nothing else), on
// a fake clock: the control streams dial nothing, so the pool dials only what the
// pipes' lifetimes need (an idle pipe that carried under EarlyBytes retires on the
// other mimics' 5-60 min lifetime). Before, every sync could ask for a fresh pipe.
func TestIdleHourDials(t *testing.T) {
	run := func(control bool) (dials int) {
		np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{}), lossWatch: true, capAdaptive: true,
			minConnections: 4, maxConnections: 24, lifecycle: NewLifecyclePolicy("idle-hour"), gate: newDialGate(2, userDialMaxWait)}
		newPipe := func() *YamuxSession {
			s := pipePair(t)
			s.retireAfter, s.byteBudget = 8*time.Hour, 0 // an SSH pipe's
			return s
		}
		for range 4 {
			np.sessions = append(np.sessions, newPipe())
		}
		np.dialer = func() (*yamux.Session, string, error) { dials++; return fakeDialer() }
		clock := time.Now()
		old := onDemandNow
		onDemandNow = func() time.Time { return clock }
		defer func() { onDemandNow = old }()
		const step = 15 * time.Second
		for range int(time.Hour / step) {
			clock = clock.Add(step)
			np.mu.Lock()
			for _, s := range np.sessions { // the pipes age by one step
				s.bornAt = s.bornAt.Add(-step)
			}
			np.recycleLate(time.Now())
			var kept []*YamuxSession
			for _, s := range np.sessions {
				if s.IsActive() && s.ShouldRetire() {
					s.Close()
					dials++ // the watchdog replaces it
					kept = append(kept, newPipe())
					continue
				}
				kept = append(kept, s)
			}
			np.sessions = kept
			np.mu.Unlock()
			st, err := np.getStream("", control) // the key sync
			if err != nil {
				t.Fatal(err)
			}
			st.Close()
		}
		return dials
	}
	before, after := run(false), run(true)
	t.Logf("dials in an idle hour: %d with on-demand dials for the sync, %d without", before, after)
	if after > 4*int(time.Hour/auxMinLifetime) {
		t.Fatalf("%d dials in an idle hour", after)
	}
	if before <= after {
		t.Fatalf("the sync no longer dialing changed nothing: %d then %d", before, after)
	}
}

// After an idle spell every pipe is aged and unproven: a page's twenty streams at once
// wait for one fresh pipe, together, about 1.5 times the pool's recent dial (400 ms to
// 1.5 s), and land on it. The dial is one, and the burst waits once.
func TestBurstWaitsOnceForAFreshPipe(t *testing.T) {
	for _, d := range []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 1200 * time.Millisecond} {
		np, pipes := onDemandPool(t, 2)
		np.noteDial(d) // what the pool measured before
		var dials atomic.Int32
		np.dialer = func() (*yamux.Session, string, error) {
			dials.Add(1)
			time.Sleep(d)
			return fakeDialer()
		}
		wait := np.freshWait()
		if want := min(max(d*3/2, OnDemandWait), OnDemandWaitMax); wait != want {
			t.Fatalf("%v: waits %v, want %v", d, wait, want)
		}
		began := time.Now()
		var wg sync.WaitGroup
		for range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				st, err := np.getStreamFor("")
				if err != nil {
					t.Error(err)
					return
				}
				t.Cleanup(func() { st.Close() })
			}()
		}
		wg.Wait()
		took := time.Since(began)
		fresh := freshOf(np, pipes)
		if dials.Load() != 1 || fresh == nil {
			t.Fatalf("%v: %d dials", d, dials.Load())
		}
		if took > wait+300*time.Millisecond {
			t.Errorf("%v: the burst took %v, more than one wait (%v)", d, took, wait)
		}
		if d*3/2 <= OnDemandWaitMax && fresh.ActiveStreams() != 20 {
			t.Errorf("%v: %d of 20 streams on the fresh pipe", d, fresh.ActiveStreams())
		}
	}
}

// No wait when a young or known-clean pipe is there, even with a slow dial: a clean
// pipe without room gets the dial started, but the stream does not wait for it.
func TestNoWaitBesideAGoodPipe(t *testing.T) {
	np, pipes := onDemandPool(t, 2)
	np.noteDial(time.Second)
	np.dialer = func() (*yamux.Session, string, error) { time.Sleep(time.Second); return fakeDialer() }
	pipes[1].health.clean.Store(true)
	pipes[1].setLoad(1e6) // known clean, but full
	np.capAdaptive = false
	pipes[1].recentOpens.Store(0)
	began := time.Now()
	st, err := np.getStreamFor("")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if took := time.Since(began); took > 200*time.Millisecond {
		t.Fatalf("waited %v beside a clean pipe", took)
	}
}

// An upload right after another one goes to the pipe that has just carried the first
// cleanly, though its measured load has not come down yet: not to an aged pipe, and
// without a fresh dial.
func TestNextUploadTakesTheCleanPipe(t *testing.T) {
	np, pipes := onDemandPool(t, 2)
	np.capAdaptive = false
	dialed := false
	np.dialer = func() (*yamux.Session, string, error) { dialed = true; return fakeDialer() }
	// Fresh, and 20 MB went over it: no health check has judged it yet.
	pipes[1].bornAt = time.Now().Add(-4 * time.Second)
	for range 20 {
		pipes[1].moved(1 << 20)
	}
	pipes[1].setLoad(12) // what is left of 50 Mbit/s a few seconds later
	pipes[1].streamEnded(20<<20, 3*time.Second)

	np.mu.Lock()
	got, room := np.pick(nil), np.goodRoomLocked(time.Now(), "")
	np.mu.Unlock()
	if got != pipes[1] || !room {
		t.Fatalf("picked pipe %d (clean is %d), room %v", got.id, pipes[1].id, room)
	}
	if np.onDemand("", false) != nil || dialed {
		t.Fatal("dialed a fresh pipe beside a clean one with room")
	}

	// Another upload still running there: the load is real once the hold is over.
	pipes[1].freedAt.Store(time.Now().Add(-warmHold).UnixNano())
	if currentLoad(pipes[1]) != 12 {
		t.Fatalf("load %v after the hold", currentLoad(pipes[1]))
	}
}

// Only the early window counts: a pipe that moves its first megabytes later may be
// marked already, and a flagged pipe is not known clean whatever it moved.
func TestFilledEarlyIsProven(t *testing.T) {
	_, pipes := onDemandPool(t, 2)
	pipes[0].moved(2 * EarlyBytes) // a minute old
	if pipes[0].health.proven() {
		t.Fatal("an aged pipe counts as known clean")
	}
	pipes[1].bornAt = time.Now()
	pipes[1].moved(EarlyBytes - 1)
	if pipes[1].health.proven() {
		t.Fatal("known clean too early")
	}
	pipes[1].moved(1)
	if !pipes[1].health.proven() {
		t.Fatal("not known clean after its early megabytes")
	}
	pipes[1].health.flagged.Store(true)
	if pipes[1].health.proven() {
		t.Fatal("a flagged pipe counts as known clean")
	}
}
