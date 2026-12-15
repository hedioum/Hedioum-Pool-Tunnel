// Package netx holds the TCP socket defaults shared by the hub and the foreign:
// the keep-alive policy, the accept loop with backoff, and a limiter for
// connections that have not authenticated yet.
package netx

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"
)

// KeepAlive turns TCP keep-alive on with the operating system's own timers
// (Linux: first probe after 2 h), like OpenSSH's TCPKeepAlive. Go's default of a
// probe every 15 s on every socket is a runtime tell; the tunnel has its own
// randomized heartbeat for liveness.
var KeepAlive = net.KeepAliveConfig{Enable: true, Idle: -1, Interval: -1, Count: -1}

// Listen opens a TCP listener whose accepted connections use KeepAlive.
func Listen(network, addr string) (net.Listener, error) {
	lc := net.ListenConfig{KeepAliveConfig: KeepAlive}
	return lc.Listen(context.Background(), network, addr)
}

// Dialer returns a dialer that uses KeepAlive.
func Dialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAliveConfig: KeepAlive}
}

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
		handle(c)
	}
}

// Limiter caps connections that are still unauthenticated (handshake, auth, or
// a decoy dialogue), in total and per source IP, so a scanner cannot exhaust the
// file table or memory of the server.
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
