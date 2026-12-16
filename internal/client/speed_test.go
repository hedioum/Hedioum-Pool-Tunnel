package client

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// waitSpeed waits for the test to end and returns its result.
func waitSpeed(t *testing.T, st *speedTester) SpeedTest {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if r := st.result.Load(); r != nil && !r.Running {
			st.mu.Lock()
			idle := st.stop == nil
			st.mu.Unlock()
			if idle {
				return *r
			}
		}
	}
	t.Fatal("the speed test did not end")
	return SpeedTest{}
}

// fakeSpeedLink serves streams that do what conn returns.
type fakeSpeedLink struct {
	conn func(dir byte) net.Conn
	mu   sync.Mutex
	open []net.Conn
}

func (f *fakeSpeedLink) line(context.Context) (speedPipe, error) { return f, nil }
func (f *fakeSpeedLink) tunnel(dir byte, _ uint16) (net.Conn, error) {
	return f.Speedtest(dir, 0)
}
func (f *fakeSpeedLink) Speedtest(dir byte, _ uint16) (net.Conn, error) {
	c := f.conn(dir)
	f.mu.Lock()
	f.open = append(f.open, c)
	f.mu.Unlock()
	return c, nil
}
func (f *fakeSpeedLink) Close() {}

// endless never ends a transfer on its own.
type endless struct {
	net.Conn
	closed chan struct{}
	once   sync.Once
}

func newEndless() *endless {
	a, b := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, b) }()
	go func() {
		buf := make([]byte, 32<<10)
		for {
			if _, err := b.Write(buf); err != nil {
				return
			}
		}
	}()
	return &endless{Conn: a, closed: make(chan struct{})}
}

func (e *endless) Close() error {
	e.once.Do(func() { close(e.closed) })
	return e.Conn.Close()
}

func TestSpeedTestCancel(t *testing.T) {
	f := &fakeSpeedLink{conn: func(byte) net.Conn { return newEndless() }}
	st := speedTester{each: 2 * time.Second}
	st.start(context.Background(), f)
	time.Sleep(800 * time.Millisecond)
	st.cancel()
	r := waitSpeed(t, &st)
	if r.Code != SpeedCanceled || r.Running || r.Done == 0 {
		t.Fatalf("not canceled: %+v", r)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.open {
		select {
		case <-c.(*endless).closed:
		default:
			t.Error("a stream was left open")
		}
	}
}

// An old server closes a stream of a kind it does not know at once.
func TestSpeedTestOldServer(t *testing.T) {
	f := &fakeSpeedLink{conn: func(byte) net.Conn {
		a, b := net.Pipe()
		b.Close()
		return a
	}}
	st := speedTester{each: 2 * time.Second}
	st.start(context.Background(), f)
	if r := waitSpeed(t, &st); r.Code != SpeedOldServer {
		t.Fatalf("got %+v", r)
	}
}

func TestSpeedTestEndsWithEngine(t *testing.T) {
	f := &fakeSpeedLink{conn: func(byte) net.Conn { return newEndless() }}
	ctx, cancel := context.WithCancel(context.Background())
	st := speedTester{each: 2 * time.Second}
	st.start(ctx, f)
	time.Sleep(300 * time.Millisecond)
	cancel()
	if r := waitSpeed(t, &st); r.Code != SpeedCanceled {
		t.Fatalf("got %+v", r)
	}
	st.forget()
	if st.result.Load() != nil {
		t.Fatal("forget kept the result")
	}
}

func TestEngineMessages(t *testing.T) {
	var cfg EngineConfig
	tell := engineMessages(&cfg)
	tell("speedtest")
	tell("speedtest-stop")
	tell("ping")
	tell("probe")
	tell("nonsense")
	if v := <-cfg.Speed; !v {
		t.Error("speedtest did not start")
	}
	if v := <-cfg.Speed; v {
		t.Error("speedtest-stop started a test")
	}
	select {
	case <-cfg.Ping:
	default:
		t.Error("no ping")
	}
	select {
	case <-cfg.Probe:
	default:
		t.Error("no probe")
	}
	select {
	case <-cfg.Probe:
		t.Error("an unknown message started a probe")
	default:
	}
}
