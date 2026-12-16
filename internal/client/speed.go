package client

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// SpeedTest is the speed test the user last asked for, in Mbit/s; 0 is not measured.
//
// The line figures are what this device's internet carries to and from the server, on
// one connection of its own without the tunnel's speed limits. The tunnel figures are
// what applications get now: several connections over the pool, within its limits.
// Neither includes the server's own way to the internet.
type SpeedTest struct {
	Running    bool    `json:"running,omitempty"`
	Phase      string  `json:"phase,omitempty"` // what is measured now; see the speedPhases
	LineDown   float64 `json:"line_down,omitempty"`
	LineUp     float64 `json:"line_up,omitempty"`
	TunnelDown float64 `json:"tunnel_down,omitempty"`
	TunnelUp   float64 `json:"tunnel_up,omitempty"`
	Code       string  `json:"code,omitempty"` // why it stopped early: canceled, old_server, failed
	Error      string  `json:"error,omitempty"`
	Done       int64   `json:"done,omitempty"` // unix seconds when it ended
}

// The parts of a test, in order.
const (
	PhaseLineDown   = "line_down"
	PhaseLineUp     = "line_up"
	PhaseTunnelDown = "tunnel_down"
	PhaseTunnelUp   = "tunnel_up"
)

// Why a speed test ended without all its figures.
const (
	SpeedCanceled  = "canceled"
	SpeedOldServer = "old_server"
	SpeedFailed    = "failed"
)

const (
	speedEach    = 6 * time.Second // each part
	speedStreams = 4               // through the tunnel, as a browser opens several connections
	speedChunk   = 64 << 10
)

var errOldServer = errors.New("the server is too old for a speed test; update it")

// speedTester runs at most one test at a time for an engine.
type speedTester struct {
	each   time.Duration // how long each part takes; 0 is speedEach
	mu     sync.Mutex
	stop   context.CancelFunc // of the running test; nil when none runs
	result atomic.Pointer[SpeedTest]
}

// speedLink is what a test needs of the tunnel.
type speedLink interface {
	line(ctx context.Context) (speedPipe, error)
	tunnel(dir byte, seconds uint16) (net.Conn, error)
}

type speedPipe interface {
	Speedtest(dir byte, seconds uint16) (net.Conn, error)
	Close()
}

// hubSpeed measures through the engine's hub.
type hubSpeed struct{ hub *ingress.LocalHub }

func (h hubSpeed) line(ctx context.Context) (speedPipe, error) {
	p, err := h.hub.DialLine(ctx)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (h hubSpeed) tunnel(dir byte, seconds uint16) (net.Conn, error) {
	return h.hub.Speedtest(dir, seconds)
}

// start begins a test unless one runs. The test ends with ctx.
func (t *speedTester) start(ctx context.Context, link speedLink) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stop != nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	t.stop = cancel
	t.result.Store(&SpeedTest{Running: true, Phase: PhaseLineDown})
	go func() {
		defer func() {
			cancel()
			t.mu.Lock()
			t.stop = nil
			t.mu.Unlock()
		}()
		t.run(ctx, link)
	}()
}

// cancel ends a running test; what it measured so far stays.
func (t *speedTester) cancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stop != nil {
		t.stop()
	}
}

// forget cancels a running test and drops the last result: the network changed.
func (t *speedTester) forget() {
	t.cancel()
	t.result.Store(nil)
}

// MeasureSpeed runs one speed test through hub, each part for the given time, and
// returns its result.
func MeasureSpeed(ctx context.Context, hub *ingress.LocalHub, each time.Duration) SpeedTest {
	t := speedTester{each: each}
	t.run(ctx, hubSpeed{hub})
	return *t.result.Load()
}

func (t *speedTester) run(ctx context.Context, link speedLink) {
	each := t.each
	if each <= 0 {
		each = speedEach
	}
	res := SpeedTest{Running: true}
	publish := func() { r := res; t.result.Store(&r) }
	finish := func(err error) {
		res.Running, res.Phase, res.Done = false, "", time.Now().Unix()
		switch {
		case err == nil:
		case ctx.Err() != nil:
			res.Code = SpeedCanceled
		case errors.Is(err, errOldServer):
			res.Code, res.Error = SpeedOldServer, err.Error()
		default:
			res.Code, res.Error = SpeedFailed, err.Error()
		}
		publish()
		if err != nil && ctx.Err() == nil {
			slog.Info("speed test failed", "err", err)
		} else if err == nil {
			slog.Info("speed test", "line_down", res.LineDown, "line_up", res.LineUp, "tunnel_down", res.TunnelDown, "tunnel_up", res.TunnelUp)
		}
	}
	// The server starts its clock when the request arrives, so it stops just after us
	// and sends nothing that would still be under way during the next part.
	seconds := uint16((each + time.Second - 1) / time.Second)
	phase := func(name string, open func(byte) ([]net.Conn, error), dir byte, into *float64) error {
		res.Phase = name
		publish()
		conns, err := open(dir)
		if err != nil {
			return err
		}
		return measure(ctx, conns, dir == tunproto.SpeedDown, each, func(mbps float64) { *into = mbps; publish() })
	}

	p, err := link.line(ctx)
	if err != nil {
		finish(err)
		return
	}
	lineOpen := func(dir byte) ([]net.Conn, error) {
		c, err := p.Speedtest(dir, seconds)
		return []net.Conn{c}, err
	}
	err = phase(PhaseLineDown, lineOpen, tunproto.SpeedDown, &res.LineDown)
	if err == nil {
		err = phase(PhaseLineUp, lineOpen, tunproto.SpeedUp, &res.LineUp)
	}
	p.Close()
	if err != nil {
		finish(err)
		return
	}
	tunnelOpen := func(dir byte) ([]net.Conn, error) {
		var out []net.Conn
		for range speedStreams {
			c, err := link.tunnel(dir, seconds)
			if err != nil {
				for _, c := range out {
					c.Close()
				}
				return nil, err
			}
			out = append(out, c)
		}
		return out, nil
	}
	err = phase(PhaseTunnelDown, tunnelOpen, tunproto.SpeedDown, &res.TunnelDown)
	if err == nil {
		err = phase(PhaseTunnelUp, tunnelOpen, tunproto.SpeedUp, &res.TunnelUp)
	}
	finish(err)
}

// measure moves data over conns for the given time and reports Mbit/s as it goes. The
// first quarter is not counted: TCP's slow start, and the queues filling. It closes conns.
func measure(ctx context.Context, conns []net.Conn, down bool, each time.Duration, report func(float64)) error {
	warmup := each / 4
	var moved atomic.Int64
	var wg sync.WaitGroup
	var failed atomic.Pointer[error]
	for _, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, speedChunk)
			for {
				var n int
				var err error
				if down {
					n, err = c.Read(buf)
				} else {
					n, err = c.Write(buf)
				}
				moved.Add(int64(n))
				if err != nil {
					failed.CompareAndSwap(nil, &err)
					return
				}
			}
		}()
	}
	closeAll := func() {
		for _, c := range conns {
			_ = c.SetDeadline(time.Now()) // a closed stream would go on taking what arrives
			c.Close()
		}
		wg.Wait()
	}
	start := time.Now()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var warmAt time.Time
	var warmBytes int64
	rate := func(now time.Time) float64 {
		from, base := start, int64(0)
		if !warmAt.IsZero() {
			from, base = warmAt, warmBytes
		}
		if s := now.Sub(from).Seconds(); s > 0 {
			return float64(moved.Load()-base) * 8 / 1e6 / s
		}
		return 0
	}
	for {
		select {
		case <-ctx.Done():
			closeAll()
			return ctx.Err()
		case now := <-tick.C:
			if warmAt.IsZero() && now.Sub(start) >= warmup {
				warmAt, warmBytes = now, moved.Load()
			}
			if e := failed.Load(); e != nil && now.Sub(start) < each {
				// Every stream must keep going; one that ends early means the server
				// does not take part, or the connection broke.
				closeAll()
				if moved.Load() == 0 && errors.Is(*e, io.EOF) {
					return errOldServer // it closed a stream it does not know at once
				}
				return *e
			}
			if now.Sub(start) >= each {
				r := rate(now)
				closeAll()
				report(r)
				return nil
			}
			report(rate(now))
		}
	}
}
