package netx

import (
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
