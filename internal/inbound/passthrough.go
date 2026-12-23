package inbound

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
)

// Native SNI pass-through: an implicit-TLS listener that owns its public port can share
// it with another local service without nginx. It reads the ClientHello, and when the
// SNI is listed in cfg.SNIPassthrough it forwards the connection raw and unmodified
// (ClientHello included) to that backend, which does its own TLS. Everything else —
// the tunnel SNI, the ACME domain, hellos without SNI, anything that is not TLS — goes
// through the mimic exactly as before, with the peeked bytes replayed first.

// helloPeekTimeout matches the TLS mimic's own handshake deadline, so a client that
// stalls before finishing its hello is treated exactly as without pass-through (a var
// for tests).
var helloPeekTimeout = 15 * time.Second

const passthroughDialTTL = 5 * time.Second

var errHelloRead = errors.New("client hello read")

// sniRouter is the pass-through table of one listener.
type sniRouter struct {
	routes map[string]string // lower-case SNI, or "*", -> backend host:port
	tunnel map[string]bool   // names that always stay with Hedioum
}

// newSNIRouter returns the listener's router, or nil when pass-through is off for it
// or the mimic does not start with a TLS ClientHello.
func newSNIRouter(cfg *config.AppConfig, ty string, m mimic.ServerMimic) *sniRouter {
	routes := cfg.SNIPassthrough[ty]
	if len(routes) == 0 {
		return nil
	}
	if _, ok := m.(*mimic.TLSMimic); !ok {
		slog.Warn("SNI pass-through ignored: the listener does not start with TLS", "type", ty)
		return nil
	}
	r := &sniRouter{routes: map[string]string{}, tunnel: map[string]bool{}}
	for sni, be := range routes {
		r.routes[strings.ToLower(sni)] = be
	}
	for _, ml := range cfg.Mimics {
		if ml.ServerName != "" {
			r.tunnel[strings.ToLower(ml.ServerName)] = true
		}
	}
	if cfg.Domain != "" {
		r.tunnel[strings.ToLower(cfg.Domain)] = true
	}
	return r
}

// backendFor returns the backend for an SNI, or "" to keep the connection.
func (r *sniRouter) backendFor(sni string) string {
	sni = strings.ToLower(sni)
	if sni == "" || r.tunnel[sni] {
		return ""
	}
	if be, ok := r.routes[sni]; ok {
		return be
	}
	return r.routes["*"]
}

// handle routes one accepted connection. release frees the pre-auth slot.
func (r *sniRouter) handle(s *Server, conn net.Conn, m mimic.ServerMimic, label string, release func()) {
	sni, ok, prefix, err := peekClientHello(conn, helloPeekTimeout)
	var ne net.Error
	if !ok && errors.As(err, &ne) && ne.Timeout() {
		// Same as the mimic after its 15 s handshake deadline: a TLS server closes a
		// client that never finished its hello.
		release()
		conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if ok {
		if be := r.backendFor(sni); be != "" {
			if backend, err := net.DialTimeout("tcp", be, passthroughDialTTL); err == nil {
				release() // the backend applies its own limits
				splice(conn, backend, prefix)
				return
			} else {
				slog.Warn("SNI pass-through backend unreachable; serving the connection as usual", "backend", be, "err", err)
			}
		}
	}
	s.HandleConn(&prefixConn{Conn: conn, r: io.MultiReader(bytes.NewReader(prefix), conn)}, conn, m, label, release)
}

// peekClientHello reads the ClientHello with the standard library's own parser and
// returns its SNI plus every byte read, so the connection can be replayed unchanged.
// ok is false when the bytes are not a TLS ClientHello (or none arrived in time).
// The connection's deadline is left as set (the caller clears it), so a timeout looks
// exactly like the mimic's own handshake deadline.
func peekClientHello(conn net.Conn, timeout time.Duration) (sni string, ok bool, prefix []byte, err error) {
	var buf bytes.Buffer
	_ = conn.SetDeadline(time.Now().Add(timeout))
	err = tls.Server(readOnlyConn{Conn: conn, r: io.TeeReader(conn, &buf)}, &tls.Config{
		GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			sni, ok = h.ServerName, true
			return nil, errHelloRead
		},
	}).Handshake()
	return sni, ok, buf.Bytes(), err
}

// splice forwards the client to the backend: the peeked bytes first, then both
// directions raw until either side ends.
func splice(client, backend net.Conn, prefix []byte) {
	defer client.Close()
	defer backend.Close()
	if _, err := backend.Write(prefix); err != nil {
		return
	}
	errCh := make(chan error, 2)
	go func() { _, e := io.Copy(backend, client); errCh <- e }()
	go func() { _, e := io.Copy(client, backend); errCh <- e }()
	<-errCh
}

// readOnlyConn feeds the hello parser and swallows its alert: nothing is written to
// the client while peeking.
type readOnlyConn struct {
	net.Conn
	r io.Reader
}

func (c readOnlyConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c readOnlyConn) Write(p []byte) (int, error) { return len(p), nil }

// prefixConn replays the peeked bytes before reading from the connection.
type prefixConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixConn) Read(p []byte) (int, error) { return c.r.Read(p) }
