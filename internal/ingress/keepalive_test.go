package ingress

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

func fastPings(t *testing.T) {
	old := pingWait
	pingWait = func() time.Duration { return 10 * time.Millisecond }
	t.Cleanup(func() { pingWait = old })
}

func testYamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.ConnectionWriteTimeout = 200 * time.Millisecond // also the ping timeout
	cfg.LogOutput = io.Discard
	return cfg
}

// TestKeepAliveClosesDeadPipe: a pipe whose peer stops answering pings and
// sends nothing (a black-holed path) is closed after a few failed pings.
func TestKeepAliveClosesDeadPipe(t *testing.T) {
	fastPings(t)
	a, b := net.Pipe()
	defer b.Close()
	go func() { _, _ = io.Copy(io.Discard, b) }() // swallows everything, answers nothing
	act := netx.TrackActivity(a)
	s, err := yamux.Client(act, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { keepAlive(s, act, func(time.Duration) {}); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("keepAlive did not give up on a dead pipe")
	}
	if !s.IsClosed() {
		t.Fatal("a dead pipe must be closed")
	}
}

// slowConn delays every write, as a throttled link delays the foreign's bytes.
type slowConn struct {
	net.Conn
	delay time.Duration
}

func (c slowConn) Write(p []byte) (int, error) {
	time.Sleep(c.delay)
	return c.Conn.Write(p)
}

// TestKeepAliveKeepsSlowPipe: on a throttled link every ping times out, but the
// foreign's data keeps arriving; such a pipe must stay open.
func TestKeepAliveKeepsSlowPipe(t *testing.T) {
	fastPings(t)
	a, b := net.Pipe()
	act := netx.TrackActivity(a)
	client, err := yamux.Client(act, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := yamux.Server(slowConn{Conn: b, delay: 300 * time.Millisecond}, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	var stop atomic.Bool
	go func() { // the foreign keeps sending a download
		st, err := server.OpenStream()
		if err != nil {
			return
		}
		for !stop.Load() {
			if _, err := st.Write(make([]byte, 512)); err != nil {
				return
			}
		}
	}()
	go func() {
		if st, err := client.AcceptStream(); err == nil {
			_, _ = io.Copy(io.Discard, st)
		}
	}()
	done := make(chan struct{})
	go func() { keepAlive(client, act, func(time.Duration) {}); close(done) }()
	select {
	case <-done:
		t.Fatal("a slow pipe that still delivers data was closed")
	case <-time.After(4 * time.Second):
	}
	// Once nothing arrives any more, the pipe is closed.
	stop.Store(true)
	b.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe was not closed after data stopped")
	}
}

// TestRelayUpstreamPingsOften: a relay's pipes to its foreign are pinged every 10-15 s,
// 3-5 s after a failed one, a ping failing after 6 s, and closed after two failed pings,
// so a foreign that went away shows as down within about 35 s.
func TestRelayUpstreamPingsOften(t *testing.T) {
	u := NewUpstreamDialer(config.ForeignNode{Alias: "nl", Endpoints: []config.Endpoint{{Target: "h:1", Mimic: "tls"}}})
	if u.d.pings.failures != relayPingFailures || relayPingFailures != 2 {
		t.Fatalf("failures %d", u.d.pings.failures)
	}
	for range 200 {
		if w := u.d.pings.wait(); w < 10*time.Second || w > 15*time.Second {
			t.Fatalf("a relay upstream ping after %v", w)
		}
	}
	for range 200 {
		if w := u.d.pings.retry(); w < 3*time.Second || w > 5*time.Second {
			t.Fatalf("a relay upstream ping after a failed one after %v", w)
		}
	}
	// Worst case from the last answered ping to the close: a full wait, a failed ping,
	// the retry wait and another failed ping.
	if worst := 15*time.Second + 2*u.d.pings.timeout + 5*time.Second; u.d.pings.timeout != relayPingTimeout || worst > 40*time.Second {
		t.Fatalf("a dead foreign shows only after %v", worst)
	}
	if d := newEndpointDialer(config.ForeignNode{}); d.pings.failures != pingFailuresToClose || d.pings.timeout != 0 || d.pings.retry != nil {
		t.Fatalf("an app's pipes changed: %d", d.pings.failures)
	}
	// Two failed pings with nothing received close the pipe.
	a, b := net.Pipe()
	defer b.Close()
	go func() { _, _ = io.Copy(io.Discard, b) }()
	act := netx.TrackActivity(a)
	s, err := yamux.Client(act, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	var pings atomic.Int32
	done := make(chan struct{})
	go func() {
		keepAliveWith(s, act, func(time.Duration) {}, pingPolicy{wait: func() time.Duration { pings.Add(1); return 10 * time.Millisecond }, failures: 2,
			timeout: 50 * time.Millisecond, retry: func() time.Duration { pings.Add(1); return time.Millisecond }})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("not closed")
	}
	if n := pings.Load(); n != 2 {
		t.Fatalf("closed after %d pings", n)
	}
}

// A stream's write on a lossy line may wait out TCP's back-off without the upload being
// cut, while a ping of the pipe still fails after pool.PingTimeout.
func TestWriteTimeoutOutlastsPings(t *testing.T) {
	for _, c := range []*yamux.Config{hubYamuxConfig(), clientYamuxConfig()} {
		if c.ConnectionWriteTimeout < 30*time.Second || c.ConnectionWriteTimeout <= pool.PingTimeout {
			t.Fatalf("write timeout %v", c.ConnectionWriteTimeout)
		}
	}
	a, b := net.Pipe()
	defer b.Close()
	go func() { _, _ = io.Copy(io.Discard, b) }() // never answers
	s, err := yamux.Client(a, hubYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	start := time.Now()
	if _, err := pool.PingWithin(s, 100*time.Millisecond); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("an unanswered ping: %v after %v", err, time.Since(start))
	}
}
