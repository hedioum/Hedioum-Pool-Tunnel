package pool

import (
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
)

// WireConn is a pipe's connection below its multiplexer. It notes when the server last
// sent anything, so the pool can tell a dead pipe from one whose applications are merely
// slow to read: data the server sent for a stream nobody reads now still proves the pipe
// alive. It costs one clock reading per read of the connection and sends nothing.
type WireConn struct {
	net.Conn
	last atomic.Int64 // unix nanoseconds of the last byte from the server
	// Raw is the TCP connection at the bottom, for the health check (health.go); nil
	// when the dialer does not say.
	Raw net.Conn
	// OnBad, when set, is called once the health check replaced the pipe: the dialer
	// dials the same port first (health.go).
	OnBad func()
	// OnProbe, when set, is called before the pool dials a pipe to see whether another
	// port does better than this one (health.go): the dialer tries another port first.
	OnProbe func()
}

func NewWireConn(c net.Conn) *WireConn {
	w := &WireConn{Conn: c}
	w.last.Store(time.Now().UnixNano())
	return w
}

func (w *WireConn) Read(b []byte) (int, error) {
	n, err := w.Conn.Read(b)
	if n > 0 {
		w.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// LastRead is when the server last sent anything over the connection.
func (w *WireConn) LastRead() time.Time { return time.Unix(0, w.last.Load()) }

// wires hands a dialer's WireConn to the YamuxSession made from its session. Only the
// pool's dialers register, and the pool takes the entry right after the dial.
var wires sync.Map // *yamux.Session -> *WireConn

// TrackWire tells the pool which WireConn carries s; a DialFunc calls it before it
// returns s.
func TrackWire(s *yamux.Session, w *WireConn) { wires.Store(s, w) }

// heardAt is when the pipe last showed it was alive: a stream got data, or anything
// came over its connection.
func (ys *YamuxSession) heardAt() int64 {
	at := ys.lastHeard.Load()
	if ys.wire != nil {
		at = max(at, ys.wire.last.Load())
	}
	return at
}
