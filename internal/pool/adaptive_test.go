package pool

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// gate is a pipe that can go silent: it swallows writes and delivers nothing.
type gate struct {
	net.Conn
	dead atomic.Bool
}

func (g *gate) Write(b []byte) (int, error) {
	if g.dead.Load() {
		return len(b), nil
	}
	return g.Conn.Write(b)
}

func adaptivePool(t *testing.T, minConns, maxConns int) (*HubManager, func() []*gate) {
	t.Helper()
	var mu sync.Mutex
	var gates []*gate
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.LogOutput = io.Discard
	dial := func() (*yamux.Session, string, error) {
		a, b := net.Pipe()
		g := &gate{Conn: a}
		mu.Lock()
		gates = append(gates, g)
		mu.Unlock()
		srv, err := yamux.Server(b, cfg)
		if err != nil {
			return nil, "", err
		}
		go func() { // an echo server
			for {
				c, err := srv.Accept()
				if err != nil {
					return
				}
				go func() { _, _ = io.Copy(c, c); c.Close() }()
			}
		}()
		s, err := yamux.Client(g, cfg)
		return s, "tls", err
	}
	m := NewHubManager()
	m.RegisterNodeSized(config.ForeignNode{Alias: "x", AuthToken: "t", MinConnections: minConns, MaxConnections: maxConns, BandwidthLimitMbps: 100}, dial, 1, 1)
	t.Cleanup(m.Close)
	waitActive(t, m, minConns+1)
	return m, func() []*gate { mu.Lock(); defer mu.Unlock(); return append([]*gate(nil), gates...) }
}

func waitActive(t *testing.T, m *HubManager, n int) {
	t.Helper()
	for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if m.GetStats("x").ActiveConns >= n {
			return
		}
	}
	t.Fatalf("%d pipes, want %d", m.GetStats("x").ActiveConns, n)
}

func echo(m *HubManager) error {
	c, err := m.GetStreamTCP("x")
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
	if _, err := c.Write([]byte("hi")); err != nil {
		return err
	}
	_, err = io.ReadFull(c, make([]byte, 2))
	return err
}

// Every pipe dies silently; the pool must notice with little traffic and recover.
func TestAdaptiveReplacesSilentPipes(t *testing.T) {
	m, gates := adaptivePool(t, 3, 6)
	if err := echo(m); err != nil {
		t.Fatal(err)
	}
	for _, g := range gates() {
		g.dead.Store(true)
	}
	start := time.Now()
	for echo(m) != nil {
		if time.Since(start) > 15*time.Second {
			t.Fatal("the pool did not recover")
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("recovered after %v", time.Since(start).Round(100*time.Millisecond))
}

// Idle, it stays at the minimum; with every pipe busy it grows, but not past the limit.
func TestAdaptiveGrowsUnderLoad(t *testing.T) {
	m, _ := adaptivePool(t, 2, 5)
	time.Sleep(4 * time.Second)
	if n := m.GetStats("x").ActiveConns; n != 3 { // with the UDP one
		t.Fatalf("idle pool has %d pipes", n)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	defer func() { close(stop); wg.Wait() }()
	for range 8 { // transfers that start one after another, as in real use
		time.Sleep(1200 * time.Millisecond)
		c, err := m.GetStreamTCP("x")
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer c.Close()
			b := make([]byte, 16<<10)
			for {
				select {
				case <-stop:
					return
				case <-time.After(20 * time.Millisecond):
				}
				if _, err := c.Write(b); err != nil {
					return
				}
				if _, err := io.ReadFull(c, b); err != nil {
					return
				}
			}
		}()
	}
	time.Sleep(time.Second)
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		n := m.GetStats("x").ActiveConns
		if n > 6 {
			t.Fatalf("%d pipes, over the limit", n)
		}
		if n >= 5 {
			return
		}
	}
	t.Fatalf("grew to only %d pipes", m.GetStats("x").ActiveConns)
}

// After a phone slept: the dead pipe goes, the others stay, and no traffic was needed.
func TestCheckDropsOnlyDeadPipes(t *testing.T) {
	m, gates := adaptivePool(t, 3, 6)
	before := gates()
	before[0].dead.Store(true)
	m.Check("x")
	for end := time.Now().Add(probeLimit + 4*time.Second); len(gates()) == len(before); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the dead pipe was not replaced")
		}
	}
	waitActive(t, m, 4)
	if n := len(gates()); n != len(before)+1 {
		t.Errorf("%d new pipes for one dead one", n-len(before))
	}
}

// A server that goes silent must not live on in the idle pipe of the other sub-pool.
func TestSilentServerLeavesNoPipe(t *testing.T) {
	m, gates := adaptivePool(t, 2, 4)
	np, err := m.lookup("x")
	if err != nil {
		t.Fatal(err)
	}
	np.udp.mu.RLock()
	idle := np.udp.sessions[0]
	np.udp.mu.RUnlock()
	time.Sleep(stallSuspect)
	for _, g := range gates() {
		g.dead.Store(true)
	}
	c, err := m.GetStreamTCP("x")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("x"))
	for end := time.Now().Add(2*probeLimit + 2*stallSuspect + 2*time.Second); !idle.IsClosed(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the idle pipe still counts as a connection")
		}
	}
}
