// Package netx holds the TCP socket defaults shared by the hub and the foreign:
// the keep-alive policy, the accept loop with backoff, and a limiter for
// connections that have not authenticated yet.
package netx

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// KeepAliveConfig returns the TCP keep-alive policy for one connection: the
// first probe after 60-120 s of silence (drawn per connection, so the pipes of
// one server do not share a cadence), then up to 4 probes 20-30 s apart. A peer
// that vanished without a FIN or RST is then noticed within about 4 minutes,
// while Go's default (a probe every 15 s on every socket) would be a uniform
// tell and the kernel's own default (2 h) keeps dead sessions far too long.
func KeepAliveConfig() net.KeepAliveConfig {
	return net.KeepAliveConfig{
		Enable:   true,
		Idle:     60*time.Second + time.Duration(rand.Int64N(int64(60*time.Second))),
		Interval: 20*time.Second + time.Duration(rand.Int64N(int64(10*time.Second))),
		Count:    4,
	}
}

// Listen opens a TCP listener whose connections get the tunnel's keep-alive
// (the hub's SOCKS port).
func Listen(network, addr string) (net.Listener, error) {
	lc := net.ListenConfig{KeepAliveConfig: KeepAliveConfig()}
	return lc.Listen(context.Background(), network, addr)
}

// ListenPublic opens a TCP listener for a public port that strangers reach
// (mimics, :80). Its connections get SO_KEEPALIVE with the kernel's own timing
// (first probe after 2 h by default), as sshd (TCPKeepAlive yes) and Apache set
// it: Go's default (a probe every 15 s) or the tunnel's 60-120 s would show on
// a stranger's idle connection. Every decoy dialogue ends long before 2 h, so
// it is also what a mail server without SO_KEEPALIVE looks like. A connection
// that authenticates gets the tunnel's keep-alive (SetKeepAlive) afterwards.
func ListenPublic(network, addr string) (net.Listener, error) {
	lc := net.ListenConfig{KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: -1, Interval: -1, Count: -1}}
	return lc.Listen(context.Background(), network, addr)
}

// Dialer returns a dialer for one connection, with its own KeepAliveConfig.
func Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAliveConfig: KeepAliveConfig()}
}

// SetKeepAlive applies a fresh KeepAliveConfig to c when it is a TCP connection.
func SetKeepAlive(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetKeepAliveConfig(KeepAliveConfig())
	}
}

// idleConn closes the read side of a connection that received nothing for idle:
// each Read pushes the read deadline forward.
type idleConn struct {
	net.Conn
	idle time.Duration
}

func (c idleConn) Read(p []byte) (int, error) {
	_ = c.Conn.SetReadDeadline(time.Now().Add(c.idle))
	return c.Conn.Read(p)
}

// IdleTimeout wraps c so a Read fails once nothing arrived for idle. The foreign
// wraps a hub's pipe with it: the hub pings every 20-45 s, so a pipe silent for
// minutes belongs to a hub that is gone.
func IdleTimeout(c net.Conn, idle time.Duration) net.Conn { return idleConn{Conn: c, idle: idle} }

// Accept error backoff bounds (as net/http does on temporary errors such as
// EMFILE): without it a full file table turns the accept loop into a busy spin.
const (
	acceptBackoffMin = 5 * time.Millisecond
	acceptBackoffMax = time.Second
)

// AcceptLoop accepts connections until the listener is closed and hands each one
// to handle (which must not block). Accept errors back off exponentially.
func AcceptLoop(l net.Listener, name string, handle func(net.Conn)) {
	var delay time.Duration
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if delay == 0 {
				delay = acceptBackoffMin
				slog.Warn("accept failed; backing off", "listener", name, "err", err)
			} else if delay *= 2; delay > acceptBackoffMax {
				delay = acceptBackoffMax
			}
			time.Sleep(delay)
			continue
		}
		delay = 0
		handle(c) // keep-alive: as the listener sets it (Listen, ListenPublic)
	}
}

// Limiter is a hard cap on concurrent connections (the hub's SOCKS port), in
// total and optionally per source IP, so a flood cannot exhaust the file table.
type Limiter struct {
	mu       sync.Mutex
	total    int
	perIP    map[string]int
	maxTotal int
	maxPerIP int
}

// NewLimiter returns a limiter; maxPerIP <= 0 disables the per-IP cap.
func NewLimiter(maxTotal, maxPerIP int) *Limiter {
	return &Limiter{perIP: map[string]int{}, maxTotal: maxTotal, maxPerIP: maxPerIP}
}

// Acquire takes a slot for ip ("" = do not count per IP). It returns a release
// func (safe to call more than once) and false when a cap is reached.
func (l *Limiter) Acquire(ip string) (func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.maxTotal || (ip != "" && l.maxPerIP > 0 && l.perIP[ip] >= l.maxPerIP) {
		return func() {}, false
	}
	l.total++
	if ip != "" {
		l.perIP[ip]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.total--
			if ip != "" {
				if l.perIP[ip]--; l.perIP[ip] <= 0 {
					delete(l.perIP, ip)
				}
			}
			l.mu.Unlock()
		})
	}, true
}

// InUse returns the number of slots taken (for tests and logs).
func (l *Limiter) InUse() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total
}

// ActivityConn records when its last read returned data. The hub uses it to
// tell a slow pipe (bytes still arrive) from a dead one before closing it.
type ActivityConn struct {
	net.Conn
	last atomic.Int64 // Unix nanoseconds of the last read with data
}

// TrackActivity wraps c; the creation time counts as the first activity.
func TrackActivity(c net.Conn) *ActivityConn {
	a := &ActivityConn{Conn: c}
	a.last.Store(time.Now().UnixNano())
	return a
}

func (a *ActivityConn) Read(p []byte) (int, error) {
	n, err := a.Conn.Read(p)
	if n > 0 {
		a.last.Store(time.Now().UnixNano())
	}
	return n, err
}

// LastRead returns when data last arrived.
func (a *ActivityConn) LastRead() time.Time { return time.Unix(0, a.last.Load()) }
