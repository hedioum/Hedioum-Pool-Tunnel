package netx

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestLimiterCaps(t *testing.T) {
	l := NewLimiter(3, 2)
	r1, ok1 := l.Acquire("1.1.1.1")
	_, ok2 := l.Acquire("1.1.1.1")
	if _, ok := l.Acquire("1.1.1.1"); !ok1 || !ok2 || ok {
		t.Fatal("per-IP cap of 2 not enforced")
	}
	if _, ok := l.Acquire("2.2.2.2"); !ok {
		t.Fatal("another IP must still get a slot")
	}
	if _, ok := l.Acquire(""); ok {
		t.Fatal("total cap of 3 not enforced")
	}
	r1()
	r1() // idempotent
	if l.InUse() != 2 {
		t.Fatalf("in use = %d after one release, want 2", l.InUse())
	}
	if _, ok := l.Acquire("1.1.1.1"); !ok {
		t.Fatal("a released slot must be reusable")
	}
}

type errListener struct {
	net.Listener
	n atomic.Int32
}

func (e *errListener) Accept() (net.Conn, error) {
	if e.n.Add(1) > 8 {
		return nil, net.ErrClosed
	}
	return nil, &net.OpError{Op: "accept", Err: errEMFILE{}}
}

type errEMFILE struct{}

func (errEMFILE) Error() string   { return "too many open files" }
func (errEMFILE) Timeout() bool   { return false }
func (errEMFILE) Temporary() bool { return true }

// TestAcceptLoopBacksOff: repeated accept errors must not spin; 8 errors take
// well over 8 x the 5 ms first step.
func TestAcceptLoopBacksOff(t *testing.T) {
	start := time.Now()
	AcceptLoop(&errListener{}, "test", func(net.Conn) {})
	if d := time.Since(start); d < 500*time.Millisecond {
		t.Fatalf("8 accept errors took only %v: no backoff", d)
	}
}

func TestKeepAliveConfigJittered(t *testing.T) {
	seen := map[time.Duration]bool{}
	for i := 0; i < 50; i++ {
		c := KeepAliveConfig()
		if !c.Enable || c.Idle < 60*time.Second || c.Idle >= 120*time.Second ||
			c.Interval < 20*time.Second || c.Interval >= 30*time.Second || c.Count != 4 {
			t.Fatalf("out of policy: %+v", c)
		}
		seen[c.Idle] = true
	}
	if len(seen) < 10 {
		t.Fatalf("idle not jittered: %d distinct values", len(seen))
	}
}

func TestIdleTimeoutClosesSilentPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_, _ = c.Write([]byte("x"))
			time.Sleep(2 * time.Second)
			c.Close()
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ic := IdleTimeout(c, 200*time.Millisecond)
	buf := make([]byte, 1)
	if _, err := ic.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	start := time.Now()
	_, err = ic.Read(buf)
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() || time.Since(start) > time.Second {
		t.Fatalf("silent peer not timed out: %v after %v", err, time.Since(start))
	}
}
