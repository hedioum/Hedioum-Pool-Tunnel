package netx

import (
	"io"
	"net"
	"sync/atomic"
	"time"
)

// HalfCloseIdle bounds how long the remaining direction of a relay may stay
// idle after the other direction has finished.
const HalfCloseIdle = 2 * time.Minute

// closeWriter is a connection that can close its sending half (TCP FIN while
// still reading), such as *net.TCPConn.
type closeWriter interface{ CloseWrite() error }

// closeWrite signals end of data on c without tearing down its read side where
// the type allows it. A yamux stream has no CloseWrite, but its Close is a
// half-close: it sends FIN and keeps reading until the peer's FIN.
func closeWrite(c net.Conn) {
	if w, ok := c.(closeWriter); ok {
		_ = w.CloseWrite()
		return
	}
	_ = c.Close()
}

// idleReader pushes the read deadline forward on every read once the relay is
// half-closed, so the remaining direction ends after HalfCloseIdle of silence.
type idleReader struct {
	c    net.Conn
	half *atomic.Bool
	idle time.Duration
}

func (r idleReader) Read(p []byte) (int, error) {
	if r.half.Load() {
		_ = r.c.SetReadDeadline(time.Now().Add(r.idle))
	}
	return r.c.Read(p)
}

// Relay copies a<->b until both directions finish. When one side ends its data
// (EOF), the write half of the other side is closed and the opposite direction
// keeps running, so a client that half-closes after its request still gets the
// whole response. An error in either direction, or HalfCloseIdle of silence on
// the remaining direction, tears both down. The caller closes a and b after
// Relay returns.
func Relay(a, b net.Conn) { relay(a, b, HalfCloseIdle) }

func relay(a, b net.Conn, idle time.Duration) {
	var half atomic.Bool
	done := make(chan error, 2)
	pipe := func(dst, src net.Conn) {
		_, err := io.Copy(dst, idleReader{src, &half, idle})
		if err == nil {
			closeWrite(dst)
		}
		done <- err
	}
	go pipe(b, a)
	go pipe(a, b)

	if err := <-done; err != nil {
		a.Close()
		b.Close()
		<-done
		return
	}
	// One direction finished cleanly. The other may still carry a response:
	// bound its idle time (the reader blocked right now gets a deadline here,
	// later reads push it forward).
	half.Store(true)
	deadline := time.Now().Add(idle)
	_ = a.SetReadDeadline(deadline)
	_ = b.SetReadDeadline(deadline)
	if err := <-done; err != nil {
		a.Close()
		b.Close()
	}
}
