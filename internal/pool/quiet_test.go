package pool

import (
	"bytes"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// drainingPipe returns a draining pipe of an adaptive pool that has drained for longer
// than the soft grace and keeps one stream open.
func drainingPipe(t *testing.T, np *NodePool) *YamuxSession {
	t.Helper()
	sess, _, err := fakeDialer()
	if err != nil {
		t.Fatal(err)
	}
	ys := NewYamuxSession(sess, 10, 2, "tls", np.lifecycle)
	if _, err := ys.OpenStream(); err != nil {
		t.Fatal(err)
	}
	ys.SetDraining()
	ys.mu.Lock()
	ys.drainingSince = time.Now().Add(-2 * drainSoftGrace)
	ys.mu.Unlock()
	np.sessions = append(np.sessions, ys)
	return ys
}

// On a phone, a pipe that carries a slow video, or a connection an app keeps between two
// requests, must not be closed when one ten-second look sees little traffic: that cuts
// the app's connection in the middle of its work.
func TestAdaptiveDrainKeepsLiveSlowStream(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", minConnections: 0, maxConnections: 3, dialer: fakeDialer,
		lifecycle: NewLifecyclePolicy("quiet"), shutdown: make(chan struct{}), adaptive: true}
	ys := drainingPipe(t, np)
	for range 3 {
		ys.cumulativeBytes.Add(2000) // far below 1 Mbit/s, but alive
		np.evaluateHealthAndScale()
		if ys.IsClosed() {
			t.Fatal("closed a draining pipe whose stream still moves data")
		}
	}
	// Quiet for longer than the grace: now it goes.
	np.mu.Lock()
	ys.quietSince = time.Now().Add(-drainSoftGrace - time.Second)
	np.mu.Unlock()
	np.evaluateHealthAndScale()
	if !ys.IsClosed() {
		t.Fatal("kept a draining pipe that has been silent past the grace")
	}
}

// The hub drains by the same rule (R1): a stream far below 1 Mbit/s, such as a call or
// a chat socket, keeps its retiring pipe; silence past the grace ends it.
func TestHubDrainKeepsLiveSlowStream(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", minConnections: 0, maxConnections: 3, dialer: fakeDialer,
		lifecycle: NewLifecyclePolicy("quiet"), shutdown: make(chan struct{})}
	ys := drainingPipe(t, np)
	for range 3 {
		ys.cumulativeBytes.Add(2000)
		ys.bytesTransferred.Add(2000)
		np.evaluateHealthAndScale()
		if ys.IsClosed() {
			t.Fatal("the hub closed a draining pipe whose stream still moves data")
		}
	}
	np.mu.Lock()
	ys.quietSince = time.Now().Add(-drainSoftGrace - time.Second)
	np.mu.Unlock()
	np.evaluateHealthAndScale()
	if !ys.IsClosed() {
		t.Fatal("the hub kept a draining pipe that has been silent past the grace")
	}
}

// A 50 kbit/s stream lives through its pipe's retirement on a hub: real bytes through a
// real stream, the pipe retired by its lifecycle, and checks long past the grace.
func TestHubRetirementKeepsLowRateStream(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", minConnections: 0, maxConnections: 3, dialer: fakeDialer,
		lifecycle: NewLifecyclePolicy("slow"), shutdown: make(chan struct{})}
	sess, _, err := fakeDialer()
	if err != nil {
		t.Fatal(err)
	}
	ys := NewYamuxSession(sess, 60, 15, "tls", np.lifecycle)
	t.Cleanup(func() { ys.Close() })
	np.sessions = append(np.sessions, ys)
	st, err := np.getStreamLeastLoaded()
	if err != nil {
		t.Fatal(err)
	}
	ys.retireAfter = time.Nanosecond // due now
	np.evaluateHealthAndScale()
	if !ys.IsDraining() {
		t.Fatal("the pipe was not retired")
	}
	chunk := make([]byte, 50_000/8*healthCheckFreq/time.Second) // ten seconds at 50 kbit/s
	for i := range 6 {
		if _, err := st.Write(chunk); err != nil {
			t.Fatalf("check %d: the stream broke: %v", i, err)
		}
		ys.mu.Lock()
		ys.drainingSince = time.Now().Add(-drainSoftGrace - time.Duration(i)*healthCheckFreq)
		ys.mu.Unlock()
		np.evaluateHealthAndScale()
		if ys.IsClosed() {
			t.Fatalf("check %d: a 50 kbit/s stream was cut by the retirement", i)
		}
	}
	ys.mu.Lock()
	ys.drainingSince = time.Now().Add(-drainHardCeiling - time.Second)
	ys.mu.Unlock()
	if _, err := st.Write(chunk); err != nil {
		t.Fatal(err)
	}
	np.evaluateHealthAndScale()
	if !ys.IsClosed() {
		t.Fatal("the hard ceiling no longer ends a drain")
	}
}

// An adaptive pool scales a pipe down only after its streams were silent for the idle
// limit, not when it merely got no new stream.
func TestAdaptiveScaleDownNeedsSilence(t *testing.T) {
	np := &NodePool{Alias: "n", label: "tcp", minConnections: 0, maxConnections: 3, dialer: fakeDialer,
		lifecycle: NewLifecyclePolicy("quiet"), shutdown: make(chan struct{}), adaptive: true}
	var pipes []*YamuxSession
	for range 2 {
		sess, _, err := fakeDialer()
		if err != nil {
			t.Fatal(err)
		}
		ys := NewYamuxSession(sess, 10, 2, "tls", np.lifecycle)
		ys.retireAfter = time.Hour
		ys.mu.Lock()
		ys.lastActivity = time.Now().Add(-time.Hour) // no new stream for an hour
		ys.mu.Unlock()
		np.sessions = append(np.sessions, ys)
		pipes = append(pipes, ys)
	}
	pipes[0].cumulativeBytes.Add(100)                // its streams move data
	pipes[1].quietSince = time.Now().Add(-time.Hour) // silent for an hour
	np.evaluateHealthAndScale()
	if pipes[0].IsDraining() {
		t.Error("a pipe whose streams move data was scaled down")
	}
	if !pipes[1].IsDraining() {
		t.Error("a silent pipe above the minimum was kept")
	}
}

// logged collects what the pool logs while f runs.
func logged(t *testing.T, f func()) string {
	t.Helper()
	var mu sync.Mutex
	var b bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return b.Write(p)
	}), nil)))
	defer slog.SetDefault(old)
	f()
	mu.Lock()
	defer mu.Unlock()
	return b.String()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// watchedPair is a watched pipe and the far end of its multiplexer.
func watchedPair(t *testing.T) (*YamuxSession, *yamux.Session) {
	t.Helper()
	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.LogOutput = io.Discard
	cs, err := yamux.Client(a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := yamux.Server(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close(); ss.Close() })
	ys := NewYamuxSession(cs, 1000, 0, "tls", NewLifecyclePolicy("w"))
	ys.watched = newStallLog("server", "tcp")
	return ys, ss
}

// A slow answer is reported with what the pipe did meanwhile: nothing at all points to
// the line; data for another stream points past the pipe.
func TestStallWatchReportsSlowAnswer(t *testing.T) {
	for _, other := range []bool{false, true} {
		ys, far := watchedPair(t)
		c, err := ys.OpenStream()
		if err != nil {
			t.Fatal(err)
		}
		var o net.Conn
		if other {
			if o, err = ys.OpenStream(); err != nil {
				t.Fatal(err)
			}
			if _, err := o.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
		}
		go func() {
			s, err := far.AcceptStream()
			if err != nil {
				return
			}
			var s2 net.Conn
			if other {
				if s2, err = far.AcceptStream(); err != nil {
					return
				}
			}
			buf := make([]byte, 4)
			_, _ = io.ReadFull(s, buf)
			time.Sleep(600 * time.Millisecond)
			if s2 != nil {
				_, _ = s2.Write([]byte("meanwhile"))
			}
			time.Sleep(500 * time.Millisecond)
			_, _ = s.Write([]byte("answer"))
		}()
		out := logged(t, func() {
			if _, err := c.Write([]byte("ask!")); err != nil {
				t.Fatal(err)
			}
			if o != nil {
				go func() { _, _ = o.Read(make([]byte, 16)) }()
			}
			if _, err := c.Read(make([]byte, 16)); err != nil {
				t.Fatal(err)
			}
		})
		want := "cause=line"
		if other {
			want = "cause=far-end"
		}
		if !strings.Contains(out, "stream waited for an answer") || !strings.Contains(out, want) ||
			!strings.Contains(out, "pipe="+strconv.Itoa(int(ys.id))) {
			t.Fatalf("other stream %v: %q", other, out)
		}
		c.Close()
	}
}

func TestStallWatchQuietWhenFast(t *testing.T) {
	ys, far := watchedPair(t)
	c, err := ys.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go func() {
		s, err := far.AcceptStream()
		if err != nil {
			return
		}
		_, _ = io.Copy(s, s) // echo
	}()
	out := logged(t, func() {
		for range 20 {
			if _, err := c.Write([]byte("ping")); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 4)
			if _, err := io.ReadFull(c, buf); err != nil {
				t.Fatal(err)
			}
		}
	})
	if out != "" {
		t.Fatalf("logged a stall that was none: %q", out)
	}
}

func TestStallLogIsBounded(t *testing.T) {
	ys, _ := watchedPair(t)
	out := logged(t, func() {
		for range 50 {
			ys.watched.write("stream waited for an answer", ys, time.Now().UnixNano(), int64(time.Second))
		}
	})
	if n := strings.Count(out, "\n"); n > 7 {
		t.Fatalf("%d lines for one burst", n)
	}
	var none *stallLog
	none.write("x", ys, 0, 0) // a pool that is not watched writes nothing
}

// A player whose buffer is full stops reading while the server's data still arrives.
// The pipe is alive and must not be taken for a dead one: avoided, tested, closed.
func TestUnreadStreamKeepsPipeAlive(t *testing.T) {
	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.LogOutput = io.Discard
	wire := NewWireConn(a)
	cs, err := yamux.Client(wire, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := yamux.Server(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	defer ss.Close()
	TrackWire(cs, wire)
	ys := NewYamuxSession(cs, 1000, 0, "tls", NewLifecyclePolicy("w"))
	if ys.wire != wire {
		t.Fatal("the pipe did not take its connection")
	}
	if _, ok := wires.Load(cs); ok {
		t.Fatal("the registry kept the pipe")
	}
	c, err := ys.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("get")); err != nil { // the far end owes an answer now
		t.Fatal(err)
	}
	s, err := ss.AcceptStream()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := s.Write(make([]byte, 1000)); err != nil { // nobody reads it
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for ys.heardAt() <= ys.askedAt.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if d := ys.silentFor(time.Now().Add(10 * time.Second)); d != 0 {
		t.Fatalf("an alive pipe counts as silent for %v", d)
	}
	// Then the pipe dies: a new question must start a clock that runs.
	ss.Close()
	time.Sleep(5 * time.Millisecond)
	ys.asked()
	if d := ys.silentFor(time.Now().Add(10 * time.Second)); d < 9*time.Second {
		t.Fatalf("a pipe that stopped answering counts as silent for only %v", d)
	}
}
