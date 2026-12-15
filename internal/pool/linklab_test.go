package pool_test

import (
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// A line between the client and the server, imitated in the process: every pipe of the
// client shares one bottleneck per direction with a bounded queue, a rate, a delay with
// jitter, and losses. A lost packet holds up everything behind it on its connection for
// a retransmission timeout, as TCP delivers in order; congestion control is not
// imitated. It needs no privileges and touches no real network.
type labLink struct {
	rate   float64 // bytes per second
	delay  time.Duration
	jitter time.Duration
	loss   float64 // per 1400-byte packet
	rto    time.Duration
	limit  int // bytes the bottleneck queue holds

	mu      sync.Mutex
	free    time.Time // when everything admitted has left the bottleneck
	departs []labDeparture
	queued  int
}

type labDeparture struct {
	at time.Time
	n  int
}

// labFlow keeps one connection's bytes in order on one direction.
type labFlow struct {
	mu   sync.Mutex
	last time.Time
}

const labChunk = 16 << 10

// admit waits for room in the bottleneck queue and returns when n bytes reach the far end.
func (l *labLink) admit(f *labFlow, n int) time.Time {
	for {
		l.mu.Lock()
		now := time.Now()
		for len(l.departs) > 0 && !l.departs[0].at.After(now) {
			l.queued -= l.departs[0].n
			l.departs = l.departs[1:]
		}
		if l.queued == 0 || l.queued+n <= l.limit {
			start := l.free
			if start.Before(now) {
				start = now
			}
			depart := start.Add(time.Duration(float64(n) / l.rate * 1e9))
			l.free = depart
			l.departs = append(l.departs, labDeparture{depart, n})
			l.queued += n
			at := depart.Add(l.delay)
			if l.jitter > 0 {
				at = at.Add(time.Duration(rand.Int64N(int64(l.jitter))))
			}
			if packets := float64((n + 1399) / 1400); l.loss > 0 && rand.Float64() < 1-math.Pow(1-l.loss, packets) {
				at = at.Add(l.rto)
			}
			l.mu.Unlock()
			f.mu.Lock()
			if at.Before(f.last) {
				at = f.last
			}
			f.last = at
			f.mu.Unlock()
			return at
		}
		wait := l.departs[0].at.Sub(now)
		l.mu.Unlock()
		time.Sleep(wait)
	}
}

type labPiece struct {
	b  []byte
	at time.Time
}

// shapedConn is the client's end of a pipe, carried over the lab line.
type shapedConn struct {
	net.Conn
	up          *labLink
	upFlow      labFlow
	downFlow    labFlow
	in, out     chan labPiece
	cur         []byte
	closed      chan struct{}
	once        sync.Once
	readErr     error
	writeFailed chan struct{}
}

func shape(c net.Conn, down, up *labLink) *shapedConn {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(64 << 10) // the queue is the line's, not the kernel's
		_ = tc.SetNoDelay(true)
	}
	s := &shapedConn{Conn: c, up: up, in: make(chan labPiece, 4096), out: make(chan labPiece, 4096),
		closed: make(chan struct{}), writeFailed: make(chan struct{})}
	go func() {
		defer close(s.in)
		for {
			b := make([]byte, labChunk)
			n, err := c.Read(b)
			if n > 0 {
				at := down.admit(&s.downFlow, n)
				select {
				case s.in <- labPiece{b[:n], at}:
				case <-s.closed:
					return
				}
			}
			if err != nil {
				s.readErr = err
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case <-s.closed:
				return
			case p := <-s.out:
				time.Sleep(time.Until(p.at))
				if _, err := c.Write(p.b); err != nil {
					close(s.writeFailed)
					s.Close()
					return
				}
			}
		}
	}()
	return s
}

func (s *shapedConn) Read(b []byte) (int, error) {
	if len(s.cur) == 0 {
		p, ok := <-s.in
		if !ok {
			if s.readErr == nil {
				return 0, io.EOF
			}
			return 0, s.readErr
		}
		time.Sleep(time.Until(p.at))
		s.cur = p.b
	}
	n := copy(b, s.cur)
	s.cur = s.cur[n:]
	return n, nil
}

func (s *shapedConn) Write(b []byte) (int, error) {
	written := 0
	for len(b) > 0 {
		n := min(len(b), labChunk)
		at := s.up.admit(&s.upFlow, n)
		select {
		case s.out <- labPiece{append([]byte(nil), b[:n]...), at}:
		case <-s.closed:
			return written, net.ErrClosed
		case <-s.writeFailed:
			return written, net.ErrClosed
		}
		written += n
		b = b[n:]
	}
	return written, nil
}

func (s *shapedConn) Close() error {
	s.once.Do(func() { close(s.closed) })
	return s.Conn.Close()
}

// labServer is the foreign server's tunnel end with its real handshake and multiplexer
// settings. Behind it is no internet but a content server inside each stream: the client
// sends [u32 size][u32 wait ms] and gets size bytes after wait. The leg from the server
// onward is a data centre's, so leaving it out changes little.
type labServer struct {
	ln    net.Listener
	token string
}

func startLabServer(t testing.TB, addr, token string, sndbuf int) *labServer {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	m := &mimic.TLSMimic{Token: token, Filter: securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	srv := &labServer{ln: ln, token: token}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			if tc, ok := c.(*net.TCPConn); ok && sndbuf > 0 {
				_ = tc.SetWriteBuffer(sndbuf)
			}
			go srv.serve(c, m)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return srv
}

func (s *labServer) Addr() string { return s.ln.Addr().String() }

func (s *labServer) serve(c net.Conn, m *mimic.TLSMimic) {
	sc, _, err := m.Accept(c)
	if err != nil {
		c.Close()
		return
	}
	// As the egress sets it up (internal/egress/server.go).
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.MaxStreamWindowSize = 4 * 1024 * 1024
	cfg.StreamCloseTimeout = 3 * time.Minute
	cfg.LogOutput = io.Discard
	sess, err := yamux.Server(sc, cfg)
	if err != nil {
		sc.Close()
		return
	}
	for {
		st, err := sess.AcceptStream()
		if err != nil {
			sess.Close()
			return
		}
		go serveLabStream(st)
	}
}

func serveLabStream(st net.Conn) {
	defer st.Close()
	if typ, err := tunproto.ReadStreamType(st); err != nil || typ != tunproto.StreamTCP {
		return
	}
	if _, err := tunproto.ReadTCPTarget(st); err != nil {
		return
	}
	buf := make([]byte, 32<<10) // what io.Copy from the destination writes at once
	var req [8]byte
	for {
		if _, err := io.ReadFull(st, req[:]); err != nil {
			return
		}
		size := int(binary.BigEndian.Uint32(req[:4]))
		time.Sleep(time.Duration(binary.BigEndian.Uint32(req[4:])) * time.Millisecond)
		for size > 0 {
			n, err := st.Write(buf[:min(size, len(buf))])
			if err != nil {
				return
			}
			size -= n
		}
	}
}

// labRequest asks the content server for size bytes.
func labRequest(c net.Conn, size int, wait time.Duration) error {
	var req [8]byte
	binary.BigEndian.PutUint32(req[:4], uint32(size))
	binary.BigEndian.PutUint32(req[4:], uint32(wait.Milliseconds()))
	_, err := c.Write(req[:])
	return err
}

var errShort = errors.New("short answer")
