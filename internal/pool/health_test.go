package pool

import (
	"errors"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

type fakeStats struct {
	segs, retrans uint32
	rtt           time.Duration
}

// healthPool is a pool of n pipes whose TCP counters the test sets.
func healthPool(t *testing.T, n int) (*NodePool, []*YamuxSession, map[net.Conn]*fakeStats) {
	t.Helper()
	stats := map[net.Conn]*fakeStats{}
	old := readTCPStats
	readTCPStats = func(c net.Conn) (uint32, uint32, time.Duration, bool) {
		st, ok := stats[c]
		if !ok {
			return 0, 0, 0, false
		}
		return st.segs, st.retrans, st.rtt, true
	}
	t.Cleanup(func() { readTCPStats = old })
	np := &NodePool{Alias: "n", label: "tcp", shutdown: make(chan struct{}), healthWatch: true}
	var pipes []*YamuxSession
	for range n {
		s := pipePair(t)
		raw, other := net.Pipe()
		t.Cleanup(func() { raw.Close(); other.Close() })
		s.wire = &WireConn{Raw: raw}
		stats[raw] = &fakeStats{rtt: 50 * time.Millisecond}
		np.sessions = append(np.sessions, s)
		pipes = append(pipes, s)
	}
	return np, pipes, stats
}

// A pipe that sends a tenth of its segments again for two looks is retired, its port
// told; one bad look, or a quiet pipe, is not; and the last good pipe never is.
func TestLossyPipeIsRetired(t *testing.T) {
	np, pipes, stats := healthPool(t, 3)
	bad := pipes[1]
	told := make(chan struct{}, 1)
	bad.wire.OnBad = func() { told <- struct{}{} }
	send := func(c *YamuxSession, segs, retrans uint32) {
		st := stats[c.wire.Raw]
		st.segs += segs
		st.retrans += retrans
	}
	now := time.Now()
	np.retireBad(now) // the first look only notes the counters
	for _, p := range pipes {
		send(p, 1000, 5)
	}
	send(bad, 0, 120)
	if np.retireBad(now) != 0 || !bad.IsActive() {
		t.Fatal("retired after one bad look")
	}
	send(bad, 100, 50) // too few segments to judge: the run stands
	np.retireBad(now)
	for _, p := range pipes {
		send(p, 1000, 5)
	}
	send(bad, 0, 120)
	if np.retireBad(now) != 1 || bad.IsActive() || !pipes[0].IsActive() || !pipes[2].IsActive() {
		t.Fatal("the lossy pipe was not the one retired")
	}
	select {
	case <-told:
	case <-time.After(time.Second):
		t.Fatal("the dialer was not told")
	}
	// Loss on every pipe alike is the line's: none is retired.
	np2, pipes2, stats2 := healthPool(t, 2)
	np2.retireBad(now)
	for range badLooks {
		for _, p := range pipes2 {
			st := stats2[p.wire.Raw]
			st.segs += 1000
			st.retrans += 200
		}
		np2.retireBad(now)
	}
	if !pipes2[0].IsActive() || !pipes2[1].IsActive() {
		t.Fatal("every pipe was retired")
	}
}

// A pipe whose round trip is far above the others' is retired too.
func TestSlowPipeIsRetired(t *testing.T) {
	np, pipes, stats := healthPool(t, 2)
	stats[pipes[0].wire.Raw].rtt = 3 * time.Second
	now := time.Now()
	for range badLooks + 1 {
		np.retireBad(now)
	}
	if pipes[0].IsActive() || !pipes[1].IsActive() {
		t.Fatal("the slow pipe was not retired")
	}
}

// Without TCP counters a pipe that owes an answer for stallRetire is retired.
func TestStalledPipeIsRetiredWithoutTCPInfo(t *testing.T) {
	np, pipes, stats := healthPool(t, 2)
	clear(stats)
	pipes[0].askedAt.Store(time.Now().Add(-stallRetire - time.Second).UnixNano())
	pipes[0].lastHeard.Store(time.Now().Add(-time.Minute).UnixNano())
	pipes[0].wire.last.Store(time.Now().Add(-time.Minute).UnixNano())
	now := time.Now()
	for range badLooks {
		np.retireBad(now)
	}
	if pipes[0].IsActive() || !pipes[1].IsActive() {
		t.Fatal("the stalled pipe was not retired")
	}
}

// On Linux the kernel's counters are read from a real connection.
func TestTCPStatsOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("TCP_INFO is read on Linux only")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			buf := make([]byte, 1024)
			for {
				if _, err := c.Read(buf); err != nil {
					return
				}
			}
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	segs, _, rtt, ok := tcpStats(c)
	if !ok || segs == 0 || rtt <= 0 {
		t.Fatalf("segs %d rtt %v ok %v", segs, rtt, ok)
	}
}

// Two lossy pipes of three: one is retired a look, the worst first.
func TestOneRetiredALook(t *testing.T) {
	np, pipes, stats := healthPool(t, 3)
	now := time.Now()
	np.retireBad(now)
	for range badLooks {
		for i, p := range pipes {
			st := stats[p.wire.Raw]
			st.segs += 1000
			st.retrans += []uint32{0, 150, 300}[i]
		}
		np.retireBad(now)
	}
	if !pipes[0].IsActive() || !pipes[1].IsActive() || pipes[2].IsActive() {
		t.Fatal("not the worst pipe alone was retired")
	}
}

// One heavy pipe among idle ones has nothing to compare with: it is retired only when
// its share alone is high.
func TestLonePipeNeedsAHighShare(t *testing.T) {
	for _, c := range []struct {
		retrans uint32
		retired bool
	}{{100, false}, {250, true}} {
		np, pipes, stats := healthPool(t, 3)
		now := time.Now()
		np.retireBad(now)
		for range badLooks {
			st := stats[pipes[0].wire.Raw]
			st.segs += 1000
			st.retrans += c.retrans
			np.retireBad(now)
		}
		if retired := !pipes[0].IsActive(); retired != c.retired {
			t.Errorf("%d of 1000 sent again alone: retired %v", c.retrans, retired)
		}
	}
}

// A hub's pools are not watched, and an app's pool leaves stalls to its own probe.
func TestHealthWatchScope(t *testing.T) {
	np, pipes, stats := healthPool(t, 2)
	np.healthWatch = false
	now := time.Now()
	for range badLooks + 1 {
		stats[pipes[0].wire.Raw].segs += 1000
		stats[pipes[0].wire.Raw].retrans += 500
		np.retireBad(now)
	}
	if !pipes[0].IsActive() {
		t.Fatal("a hub's pipe was retired")
	}
	np2, pipes2, stats2 := healthPool(t, 2)
	np2.adaptive = true
	clear(stats2)
	pipes2[0].askedAt.Store(time.Now().Add(-time.Minute).UnixNano())
	pipes2[0].lastHeard.Store(time.Now().Add(-2 * time.Minute).UnixNano())
	pipes2[0].wire.last.Store(time.Now().Add(-2 * time.Minute).UnixNano())
	for range badLooks + 1 {
		np2.retireBad(now)
	}
	if !pipes2[0].IsActive() {
		t.Fatal("an app's pool retired a stalled pipe itself")
	}
}

// Both kinds of pools that should be watched are.
func TestWatchedPools(t *testing.T) {
	hm := NewHubManager()
	defer hm.Close()
	never := func() (*yamux.Session, string, error) { return nil, "", errors.New("no") }
	hm.RegisterRelayNode(config.ForeignNode{Alias: "r", MinConnections: 1, MaxConnections: 1}, never)
	hm.RegisterNodeSized(config.ForeignNode{Alias: "a", MinConnections: 1, MaxConnections: 1}, never, 1, 1)
	hm.RegisterNode(config.ForeignNode{Alias: "h", MinConnections: 1, MaxConnections: 1}, never)
	for alias, want := range map[string]bool{"r": true, "a": true, "h": false} {
		np, _ := hm.lookup(alias)
		for _, p := range []*NodePool{np.tcp, np.udp} {
			p.mu.RLock()
			got := p.healthWatch
			p.mu.RUnlock()
			if got != want {
				t.Errorf("%s %s: watched %v", alias, p.label, got)
			}
		}
	}
}
