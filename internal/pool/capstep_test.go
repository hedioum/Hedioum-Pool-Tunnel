package pool

import (
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// run feeds the policy the same sample n times, one second each.
func run(st CapState, mbps float64, n int) CapState {
	for range n {
		st = NextCap(st, mbps, CapLadder[st.Level].Base, time.Second)
	}
	return st
}

func TestNextCapClimbsAfterTwoSecondsAtCap(t *testing.T) {
	st := run(CapState{}, 32, 1)
	if st.Level != 0 {
		t.Fatalf("1 s at the cap: level %d, want 0", st.Level)
	}
	st = run(st, 32, 1)
	if st.Level != 1 {
		t.Fatalf("2 s at the cap: level %d, want 1", st.Level)
	}
	// Every further step needs its own 2 s at the new cap.
	st = run(st, 60, 1)
	if st.Level != 1 {
		t.Fatalf("1 s at the second cap: level %d, want 1", st.Level)
	}
	st = run(st, 60, 1)
	if st.Level != 2 {
		t.Fatalf("level %d, want 2", st.Level)
	}
}

func TestNextCapStopsAtTheTop(t *testing.T) {
	st := CapState{}
	for range 100 {
		st = NextCap(st, 1000, CapLadder[st.Level].Base, time.Second)
	}
	if st.Level != len(CapLadder)-1 {
		t.Fatalf("level %d, want the top %d", st.Level, len(CapLadder)-1)
	}
	want := []CapStep{{32, 8}, {60, 15}, {90, 20}} // the owner's choice for a relay's upstream
	if len(CapLadder) != len(want) {
		t.Fatalf("ladder %+v", CapLadder)
	}
	for i := range want {
		if CapLadder[i] != want[i] {
			t.Fatalf("ladder %+v, want %+v", CapLadder, want)
		}
	}
}

func TestNextCapBreakResetsTheClock(t *testing.T) {
	st := run(CapState{}, 32, 1)
	st = run(st, 10, 1) // below 80 % of the cap: the run is broken
	st = run(st, 32, 1)
	if st.Level != 0 {
		t.Fatalf("two broken runs of 1 s climbed to %d", st.Level)
	}
}

func TestNextCapStepsDownWhenIdle(t *testing.T) {
	st := CapState{Level: 2}
	st = run(st, 0.1, 89)
	if st.Level != 2 {
		t.Fatalf("89 s idle: level %d, want 2", st.Level)
	}
	st = run(st, 0.1, 1)
	if st.Level != 1 {
		t.Fatalf("90 s idle: level %d, want 1", st.Level)
	}
	st = run(st, 0.1, 3*90)
	if st.Level != 0 || CapLadder[0].Base != CapStartMbps {
		t.Fatalf("long idle: level %d, want 0 (never below %d)", st.Level, CapStartMbps)
	}
	// Some traffic below the cap keeps the step: it is not idle.
	st = CapState{Level: 2}
	st = run(st, 5, 600)
	if st.Level != 2 {
		t.Fatalf("10 min of light traffic: level %d, want 2", st.Level)
	}
}

// delivered is what one download that fills its pipe moves in secs, starting at st.
func delivered(st CapState, secs int) (mbit float64) {
	for range secs {
		cap := CapLadder[st.Level].Base
		mbit += float64(cap)
		st = NextCap(st, float64(cap), cap, time.Second)
	}
	return mbit
}

// A download that starts a minute after the last one: on the warm pipe it runs at the
// top cap at once; on a cold pipe it climbs for 15 s. The pick takes the warm pipe.
func TestNewDownloadGetsTheWarmPipe(t *testing.T) {
	warmSt := run(CapState{}, 1000, 3*int(CapStepAfter/time.Second)) // a download climbed to the top
	warmSt = run(warmSt, 0.1, 60)                                    // a minute of pause
	if warmSt.Level != len(CapLadder)-1 {
		t.Fatalf("a minute of pause took the pipe to level %d", warmSt.Level)
	}
	for _, secs := range []int{5, 20} {
		warm, cold := delivered(warmSt, secs)/float64(secs), delivered(CapState{}, secs)/float64(secs)
		t.Logf("a download's first %d s: %.0f Mbit/s on the warm pipe, %.0f on a cold one", secs, warm, cold)
		if secs == 5 && warm < 1.5*cold {
			t.Errorf("warm %.0f, cold %.0f", warm, cold)
		}
	}

	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{}), capAdaptive: true}
	coldPipe, warmPipe := pipePair(t), pipePair(t)
	coldPipe.setProfile(CapLadder[0].Base, 0)
	warmPipe.setProfile(CapLadder[warmSt.Level].Base, 0)
	np.sessions = []*YamuxSession{coldPipe, warmPipe}
	if got := np.pickFor(nil, "alice"); got != warmPipe {
		t.Fatal("a new stream went to the cold pipe")
	}
	// A warm pipe that is full leaves the new stream to a pipe with room.
	warmPipe.setLoad(float64(CapLadder[warmSt.Level].Base) - 1)
	if got := np.pickFor(nil, "alice"); got != coldPipe {
		t.Fatal("a new stream went to the full pipe")
	}
	// The download on it just ended (the load still shows it, measured once a second):
	// the next download of the run goes to the warm pipe again.
	warmPipe.streamEnded(80<<20, 10*time.Second) // 80 MB in 10 s: about 67 Mbit/s
	if got := np.pickFor(nil, "alice"); got != warmPipe {
		t.Fatal("the next download after one went to the cold pipe")
	}
	// A light stream frees nothing, and the hold ends.
	other := pipePair(t)
	other.setProfile(CapLadder[warmSt.Level].Base, 0)
	other.setLoad(float64(CapLadder[warmSt.Level].Base) - 1)
	other.streamEnded(100<<10, time.Second)
	if capRoom(other) > 1.5 {
		t.Fatalf("a light stream freed room: %.1f", capRoom(other))
	}
	warmPipe.freedAt.Store(time.Now().Add(-warmHold).UnixNano())
	if got := np.pickFor(nil, "alice"); got != coldPipe {
		t.Fatal("the hold did not end")
	}
	// A warm pipe on its way out (its lifetime or byte budget used up: it drains at the
	// next check) does not draw the next download.
	warmPipe.streamEnded(80<<20, 10*time.Second)
	warmPipe.retireAfter = time.Nanosecond
	if got := np.pickFor(nil, "alice"); got != coldPipe {
		t.Fatal("the next download went to a pipe about to drain")
	}
}

func TestRelayUDPPipes(t *testing.T) {
	for users, want := range map[int]int{0: 1, 1: 1, 3: 1, 4: 2, 7: 2, 8: 3, 27: 7, 28: 8, 100: 8, -1: 1} {
		if got := RelayUDPPipes(users); got != want {
			t.Errorf("RelayUDPPipes(%d) = %d, want %d", users, got, want)
		}
	}
}

// pipePair returns a yamux client session whose server side accepts and holds
// streams, wrapped as a pool pipe.
func pipePair(t *testing.T) *YamuxSession {
	t.Helper()
	a, b := net.Pipe()
	srv, err := yamux.Server(b, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			st, err := srv.AcceptStream()
			if err != nil {
				return
			}
			_ = st
		}
	}()
	cli, err := yamux.Client(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(); srv.Close() })
	return NewYamuxSession(cli, 100, 0, "tls", NewLifecyclePolicy("k"))
}

// One user's streams spread over the pipes before they pile up on one; another
// user's first stream still goes to the least loaded pipe.
func TestPickForSpreadsOneUser(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{})}
	for _, load := range []float64{0, 0.5, 0.9} { // without the tag all three would go to the first
		s := pipePair(t)
		s.setLoad(load)
		np.sessions = append(np.sessions, s)
	}
	var open []net.Conn
	seen := map[*YamuxSession]int{}
	for range 3 {
		c, err := np.getStreamFor("alice")
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, c)
		seen[c.(*monitoredStream).parent]++
	}
	if len(seen) != 3 {
		t.Fatalf("alice's 3 streams landed on %d pipes, want 3", len(seen))
	}
	for _, s := range np.sessions {
		if s.tagged("alice") != 1 {
			t.Fatalf("a pipe counts %d streams of alice, want 1", s.tagged("alice"))
		}
	}
	for _, c := range open {
		c.Close()
		c.Close() // a second close must not count twice
	}
	for _, s := range np.sessions {
		if n := s.tagged("alice"); n != 0 {
			t.Fatalf("after close a pipe still counts %d streams of alice", n)
		}
	}
}

func TestSetUDPSize(t *testing.T) {
	hm := NewHubManager()
	np := &NodePool{Alias: "n", label: "udp", minConnections: 1, maxConnections: 8, shutdown: make(chan struct{})}
	hm.pools["n"] = &nodePools{tcp: &NodePool{shutdown: make(chan struct{})}, udp: np}
	hm.SetUDPSize("n", 3, 2)
	if lo, hi := np.sizes(); lo != 3 || hi != 3 {
		t.Fatalf("sizes %d/%d, want 3/3 (max never below min)", lo, hi)
	}
	hm.SetUDPSize("missing", 1, 1) // no panic
}

// The cap watch moves a pipe that runs at its cap up the ladder and changes its
// token bucket.
func TestStepCapRaisesTheBucket(t *testing.T) {
	s := pipePair(t)
	s.setProfile(CapLadder[0].Base, 0)
	for range 2 {
		s.cumulativeBytes.Add(uint64(CapStartMbps * bytesPerCapMbps)) // at the start cap for a second
		s.stepCap(time.Second)
	}
	if s.capState.Level != 1 || s.CurrentCap() < CapLadder[1].Base-CapLadder[1].Jitter {
		t.Fatalf("level %d cap %d after 2 s at the start cap", s.capState.Level, s.CurrentCap())
	}
}

// burst opens one stream per tag at once on a pool of a warm pipe (at the top cap)
// and three cold ones, and returns what they move together in their first 20 s, each
// pipe with a stream filling its cap.
func burst(t *testing.T, capAdaptive bool, tags []string, secs int) float64 {
	t.Helper()
	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{}), capAdaptive: capAdaptive}
	top := len(CapLadder) - 1
	levels := map[*YamuxSession]int{}
	for i := range 4 {
		s := pipePair(t)
		level := 0
		if i == 3 { // the warm pipe last: a pick that ignores the caps takes the first
			level = top
		}
		s.setProfile(CapLadder[level].Base, 0)
		levels[s] = level
		np.sessions = append(np.sessions, s)
	}
	used := map[*YamuxSession]bool{}
	for _, tag := range tags {
		c, err := np.getStreamFor(tag)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		used[c.(*monitoredStream).parent] = true
	}
	var mbit float64
	for s := range used {
		mbit += delivered(CapState{Level: levels[s]}, secs)
	}
	return mbit / float64(secs)
}

// New streams on a relay's pool: one download takes the warm pipe; a burst, of one
// user (a speed test) or of several users at once, still spreads over the pipes as
// before, so no case moves less than a pick that ignores the caps.
func TestBurstsSpreadOverThePipes(t *testing.T) {
	for _, c := range []struct {
		name string
		tags []string
	}{
		{"one download", []string{"ali"}},
		{"one user, 4 streams", []string{"ali", "ali", "ali", "ali"}},
		{"4 users, 1 stream each", []string{"ali", "sara", "reza", "mina"}},
	} {
		for _, secs := range []int{5, 20} {
			now, before := burst(t, true, c.tags, secs), burst(t, false, c.tags, secs)
			t.Logf("%s, first %d s: %.0f Mbit/s, %.0f with a pick that ignores the caps", c.name, secs, now, before)
			if now < before {
				t.Errorf("%s: %.0f < %.0f", c.name, now, before)
			}
		}
	}
}

// A relay's TCP sub-pool to its foreign: 4 idle pipes, growing under load to 12, one
// more for every two users online, at most 24; a fixed cap keeps the node's sizes.
func TestRelayTCPPipes(t *testing.T) {
	for users, want := range map[int]int{0: 12, 1: 12, 2: 13, 10: 17, 24: 24, 100: 24, -1: 12} {
		if got := RelayTCPPipes(users); got != want {
			t.Errorf("RelayTCPPipes(%d) = %d, want %d", users, got, want)
		}
	}
	dial := func() (*yamux.Session, string, error) { return nil, "", net.ErrClosed }
	hm := NewHubManager()
	defer hm.Close()
	hm.RegisterRelayNode(config.ForeignNode{Alias: "a", AuthToken: "k", MinConnections: 6, MaxConnections: 20, AdaptiveMbps: true}, dial)
	hm.RegisterRelayNode(config.ForeignNode{Alias: "f", AuthToken: "k", MinConnections: 6, MaxConnections: 20, BandwidthLimitMbps: 50}, dial)
	if lo, hi := hm.TCPSizes("a"); lo != 4 || hi != 20 {
		t.Fatalf("adaptive relay pool %d/%d, want 4/20", lo, hi)
	}
	if lo, hi := hm.pools["f"].tcp.sizes(); lo != 6 || hi != 20 {
		t.Fatalf("a fixed cap's pool %d/%d, want its own 6/20", lo, hi)
	}
	hm.SetRelayTCPUsers("a", 20)
	if lo, hi := hm.pools["a"].tcp.sizes(); lo != 4 || hi != 22 {
		t.Fatalf("20 users online: %d/%d, want 4/22", lo, hi)
	}
	hm.SetRelayTCPUsers("a", 0)
	if _, hi := hm.pools["a"].tcp.sizes(); hi != 20 {
		t.Fatalf("no users: max %d, want the node's 20", hi)
	}
	hm.SetRelayTCPUsers("f", 10) // not adaptive: unchanged
	if lo, hi := hm.pools["f"].tcp.sizes(); lo != 6 || hi != 20 {
		t.Fatalf("a fixed cap's pool changed: %d/%d", lo, hi)
	}
}
