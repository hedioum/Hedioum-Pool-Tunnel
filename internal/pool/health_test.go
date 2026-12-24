package pool

import (
	"crypto/tls"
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

// A pipe that sends a tenth of its segments again for two looks takes no new streams at
// once and is replaced only later, its dialer told; one bad look, or a quiet pipe, does
// nothing; and the last good pipe is never judged.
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
	if np.retireBad(now) != 0 || bad.health.avoid.Load() {
		t.Fatal("retired after one bad look")
	}
	send(bad, 100, 50) // too few segments to judge: the run stands
	np.retireBad(now)
	for _, p := range pipes {
		send(p, 1000, 5)
	}
	send(bad, 0, 120)
	if np.retireBad(now) != 0 || !bad.health.avoid.Load() || pipes[0].health.avoid.Load() || pipes[2].health.avoid.Load() || !bad.IsActive() {
		t.Fatal("the lossy pipe was not the one judged, or was replaced at once")
	}
	if got := np.pickFor(nil, ""); got == bad {
		t.Fatal("a new stream went to the bad pipe")
	}
	stillBad := func() { // the next look finds it as bad
		for _, p := range pipes {
			send(p, 1000, 5)
		}
		send(bad, 0, 120)
	}
	stillBad()
	if np.retireBad(bad.health.retireAt.Add(-time.Second)) != 0 {
		t.Fatal("replaced before its moment")
	}
	stillBad()
	if np.retireBad(bad.health.retireAt) != 1 || bad.IsActive() {
		t.Fatal("not replaced at its moment")
	}
	select {
	case <-told:
	case <-time.After(time.Second):
		t.Fatal("the dialer was not told")
	}
	// Loss on every pipe alike is the line's: none is replaced (a pipe losing that much
	// takes no new streams; it is replaced only once another port did better).
	np2, pipes2, stats2 := healthPool(t, 2)
	np2.retireBad(now)
	for range badLooks {
		for _, p := range pipes2 {
			st := stats2[p.wire.Raw]
			st.segs += 1000
			st.retrans += 200
		}
		if np2.retireBad(now.Add(time.Hour)) != 0 {
			t.Fatal("a pipe was replaced")
		}
	}
	if !pipes2[0].IsActive() || !pipes2[1].IsActive() {
		t.Fatal("a pipe was retired")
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
	if !pipes[0].health.avoid.Load() || pipes[1].health.avoid.Load() {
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
	if !pipes[0].health.avoid.Load() || pipes[1].health.avoid.Load() {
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
	// The pipes' wrappers: a counting one (Unwrap), a TLS one (NetConn), both nested.
	for name, w := range map[string]net.Conn{
		"unwrap": unwrapConn{c},
		"tls":    tls.Client(c, &tls.Config{InsecureSkipVerify: true}),
		"nested": unwrapConn{tls.Client(unwrapConn{c}, &tls.Config{InsecureSkipVerify: true})},
	} {
		if segs, _, _, ok := tcpStats(w); !ok || segs == 0 {
			t.Errorf("%s: segs %d ok %v", name, segs, ok)
		}
	}
	if _, _, _, ok := tcpStats(addrConn{c, nil}); ok {
		t.Error("a wrapper that hides its socket was read")
	}
}

// unwrapConn wraps a connection as the apps' counting one does.
type unwrapConn struct{ net.Conn }

func (c unwrapConn) Unwrap() net.Conn { return c.Conn }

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
	if pipes[0].health.avoid.Load() || pipes[1].health.avoid.Load() || !pipes[2].health.avoid.Load() {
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
		if retired := pipes[0].health.avoid.Load(); retired != c.retired {
			t.Errorf("%d of 1000 sent again alone: retired %v", c.retrans, retired)
		}
	}
}

// A hub's pools keep no relative rule (only the flag), and an app's pool leaves stalls to its own probe.
func TestHealthWatchScope(t *testing.T) {
	np, pipes, stats := healthPool(t, 2)
	np.healthWatch = false
	now := time.Now()
	for range badLooks + 1 {
		stats[pipes[0].wire.Raw].segs += 1000
		stats[pipes[0].wire.Raw].retrans += 500
		np.retireBad(now)
	}
	if pipes[0].health.avoid.Load() {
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
	if pipes2[0].health.avoid.Load() {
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

// The moment of a replacement is 1-5 min after the pipe was judged bad.
func TestRetireDelay(t *testing.T) {
	for range 500 {
		if d := retireDelay(); d < time.Minute || d > 5*time.Minute {
			t.Fatalf("delay %v", d)
		}
	}
}

// A pipe that looks fine again takes streams again and is not replaced; a pool replaces
// at most retiresPerHour pipes an hour.
func TestRetireRecoveryAndCap(t *testing.T) {
	np, pipes, stats := healthPool(t, 6)
	now := time.Now()
	np.retireBad(now)
	look := func(at time.Time, lossy ...*YamuxSession) int {
		for _, p := range pipes {
			stats[p.wire.Raw].segs += 1000
			stats[p.wire.Raw].retrans += 5
		}
		for _, p := range lossy {
			stats[p.wire.Raw].retrans += 200
		}
		return np.retireBad(at)
	}
	look(now, pipes[0])
	look(now, pipes[0])
	if !pipes[0].health.avoid.Load() {
		t.Fatal("not judged")
	}
	look(now) // fine again
	if pipes[0].health.avoid.Load() {
		t.Fatal("a pipe that recovered still takes no streams")
	}
	if look(now.Add(10*time.Minute)) != 0 || !pipes[0].IsActive() {
		t.Fatal("a recovered pipe was replaced")
	}
	// Five pipes bad one after the other: three are replaced within the hour.
	at := now.Add(time.Hour)
	replaced := 0
	for i := range 5 {
		p := pipes[i]
		look(at, p)
		look(at, p)
		at = at.Add(6 * time.Minute)
		replaced += look(at, p)
	}
	if replaced != retiresPerHour {
		t.Fatalf("%d replaced within the hour, want %d", replaced, retiresPerHour)
	}
	if look(at.Add(time.Hour), pipes[3], pipes[4]) == 0 {
		t.Fatal("the cap did not lift after an hour")
	}
}

// addrConn is a connection that reaches a given address (a port of the server).
type addrConn struct {
	net.Conn
	to net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.to }

func portAddr(port int) net.Addr { return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: port} }

// testDialer dials pipes over net.Pipe whose TCP counters the test sets in stats.
func testDialer(t *testing.T, np *NodePool, stats map[net.Conn]*fakeStats, dialed chan<- net.Conn) DialFunc {
	return func() (*yamux.Session, string, error) {
		a, b := net.Pipe()
		t.Cleanup(func() { a.Close(); b.Close() })
		go func() {
			if srv, err := yamux.Server(b, nil); err == nil {
				_, _ = srv.AcceptStream()
			}
		}()
		ys, err := yamux.Client(a, nil)
		if err != nil {
			return nil, "", err
		}
		raw := addrConn{a, portAddr(443)}
		np.mu.Lock()
		stats[raw] = &fakeStats{rtt: 50 * time.Millisecond}
		np.mu.Unlock()
		TrackWire(ys, &WireConn{Raw: raw})
		dialed <- raw
		return ys, "tls", nil
	}
}

// The dropper's mark: every loaded pipe loses ~20%, so the relative rule cannot tell,
// and the flag does. Two checks over 2 MB flag a pipe for good: no new streams at once;
// a few seconds on a fresh pipe is dialed to its port, and only once that pipe is in
// does the flagged one drain (it closes once its streams end). The hour's cap of the
// relative rule does not hold these back, and a flagged pipe never recovers.
func TestFlaggedPipeIsReplacedFreshFirst(t *testing.T) {
	np, pipes, stats := healthPool(t, 3)
	np.healthWatch, np.lossWatch = false, true // a hub's pool: the flag only
	np.minConnections, np.maxConnections = 3, 3
	np.gate = newDialGate(1, userDialMaxWait)
	np.retired = []time.Time{time.Now(), time.Now(), time.Now()} // the relative rule's cap is used up
	dialed := make(chan net.Conn, 1)
	np.dialer = testDialer(t, np, stats, dialed)
	redialed := make(chan struct{}, 1)
	pipes[0].wire.OnBad = func() { redialed <- struct{}{} }
	send := func(raw net.Conn, segs, retrans uint32) {
		np.mu.Lock()
		defer np.mu.Unlock()
		stats[raw].segs += segs
		stats[raw].retrans += retrans
	}
	look := func(at time.Time) {
		np.mu.Lock()
		defer np.mu.Unlock()
		np.retireBad(at)
	}
	now := time.Now()
	look(now)
	send(pipes[0].wire.Raw, 1000, 200)
	send(pipes[1].wire.Raw, 300, 36) // 12%: too little sent to flag, under the fast share
	send(pipes[2].wire.Raw, 1000, 50)
	look(now)
	if pipes[0].health.flagged.Load() {
		t.Fatal("flagged after one check")
	}
	send(pipes[0].wire.Raw, 1000, 220)
	send(pipes[1].wire.Raw, 300, 36)
	send(pipes[2].wire.Raw, 1000, 50) // 5%: under the flag
	look(now)
	if !pipes[0].health.flagged.Load() || pipes[1].health.flagged.Load() || pipes[2].health.flagged.Load() {
		t.Fatalf("flags %v %v %v", pipes[0].health.flagged.Load(), pipes[1].health.flagged.Load(), pipes[2].health.flagged.Load())
	}
	if !pipes[0].health.avoid.Load() || np.pickFor(nil, "") == pipes[0] {
		t.Fatal("a flagged pipe still takes new streams")
	}
	select {
	case <-dialed:
		t.Fatal("replaced at once, not at a random moment")
	default:
	}
	// A stream runs on it: the replacement must not cut it.
	st, err := pipes[0].session.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	look(now.Add(FlagReplaceMax))
	select {
	case <-redialed:
	case <-time.After(5 * time.Second):
		t.Fatal("the dialer was not told to redial its port")
	}
	select {
	case <-dialed:
	case <-time.After(5 * time.Second):
		t.Fatal("no replacement dialed")
	}
	for range 500 {
		np.mu.Lock()
		n := len(np.sessions)
		np.mu.Unlock()
		if n == 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	np.mu.Lock()
	n := len(np.sessions)
	np.mu.Unlock()
	if n != 4 || !pipes[0].IsDraining() || pipes[0].IsClosed() {
		t.Fatalf("%d pipes; the flagged one draining %v, closed %v", n, pipes[0].IsDraining(), pipes[0].IsClosed())
	}
	// Losing nothing for a while does not bring it back.
	send(pipes[0].wire.Raw, 1000, 0)
	look(now.Add(time.Hour))
	if !pipes[0].health.flagged.Load() || !pipes[0].health.avoid.Load() {
		t.Fatal("a flagged pipe recovered")
	}
}

// A pipe that sent 3 MB losing almost nothing is known clean, and pickFor takes it
// before an older pipe that carried little; a young pipe comes before that one too.
func TestPickPrefersCleanThenYoung(t *testing.T) {
	np, pipes, stats := healthPool(t, 3)
	np.lossWatch = true
	now := time.Now()
	np.retireBad(now)
	for range 3 {
		stats[pipes[1].wire.Raw].segs += 1000 // 1.4 MB a look, no loss
		np.retireBad(now)
	}
	if !pipes[1].health.clean.Load() || pipes[0].health.clean.Load() {
		t.Fatal("clean not told")
	}
	pipes[0].bornAt = now.Add(-time.Minute) // old, carried little
	pipes[2].bornAt = now.Add(-time.Minute)
	pipes[1].bornAt = now.Add(-time.Minute)
	pipes[1].setLoad(3) // a little busy, still first
	if got := np.pickFor(nil, ""); got != pipes[1] {
		t.Fatal("the clean pipe was not first")
	}
	pipes[1].setLoad(50)
	pipes[2].bornAt = now // young
	if got := np.pickFor(nil, ""); got != pipes[2] {
		t.Fatal("the young pipe did not come before an old unproven one")
	}
}

// A pipe that moved under EarlyBytes by EarlyWindow old does not keep its long (SSH)
// life: it retires on the other mimics' schedule; one that carried early keeps it.
func TestLateIdlePipeIsRecycled(t *testing.T) {
	np, pipes, _ := healthPool(t, 2)
	np.lossWatch = true
	np.lifecycle = NewLifecyclePolicy("k")
	for _, p := range pipes {
		p.retireAfter = 10 * time.Hour
		p.bornAt = time.Now().Add(-EarlyWindow)
	}
	pipes[1].cumulativeBytes.Store(EarlyBytes)
	np.retireBad(time.Now())
	if cut := time.Duration(pipes[0].lifeCut.Load()); cut < auxMinLifetime || cut > auxMaxLifetime {
		t.Fatalf("an idle pipe's life %v", cut)
	}
	if pipes[1].lifeCut.Load() != 0 {
		t.Fatal("a pipe that carried early was cut")
	}
	pipes[0].lifeCut.Store(int64(time.Second))
	if !pipes[0].ShouldRetire() {
		t.Fatal("the cut life was not heeded")
	}
}

// A clear loss flags a pipe on a small sample: two checks in a row at 15% or more,
// 256 KB in all, well under the 2 MB window. Ordinary mobile loss does not: a few
// percent over the same checks, or one bad check between good ones.
func TestFastFlag(t *testing.T) {
	for _, c := range []struct {
		name  string
		looks [][2]uint32 // segments, retransmits
		want  bool
	}{
		{"an aged pipe stalling at 20%", [][2]uint32{{200, 41}, {200, 40}}, true},
		{"mobile loss of 6%", [][2]uint32{{200, 12}, {200, 12}, {200, 13}, {200, 12}}, false},
		{"one bad check between good ones", [][2]uint32{{200, 60}, {200, 4}, {200, 60}, {200, 4}}, false},
		{"under 15%", [][2]uint32{{200, 28}, {200, 28}}, false},
	} {
		np, pipes, stats := healthPool(t, 2)
		np.healthWatch, np.lossWatch = false, true
		now := time.Now()
		np.retireBad(now)
		for _, l := range c.looks {
			st := stats[pipes[0].wire.Raw]
			st.segs += l[0]
			st.retrans += l[1]
			np.retireBad(now)
		}
		if got := pipes[0].health.flagged.Load(); got != c.want {
			t.Errorf("%s: flagged %v, want %v", c.name, got, c.want)
		}
	}
}
