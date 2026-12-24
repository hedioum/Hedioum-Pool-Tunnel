package e2e

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

const (
	userKey   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	otherKey  = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	relayID   = "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"
	typeTCP   = 0x01
	typeOther = 0x02
)

// tap is one end of a pipe whose bytes, both ways, are recorded: what a relay sees.
type tap struct {
	net.Conn
	mu   sync.Mutex
	seen bytes.Buffer
}

func (t *tap) Read(p []byte) (int, error) {
	n, err := t.Conn.Read(p)
	t.mu.Lock()
	t.seen.Write(p[:n])
	t.mu.Unlock()
	return n, err
}

func (t *tap) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.seen.Write(p)
	t.mu.Unlock()
	return t.Conn.Write(p)
}

func (t *tap) bytes() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.seen.Bytes()...)
}

// serve reads the type byte and completes the layer as the foreign does.
type served struct {
	conn   *Conn
	t      byte
	device []byte
	err    error
}

func serve(raw net.Conn, key string) chan served {
	out := make(chan served, 1)
	go func() {
		var tb [1]byte
		if _, err := io.ReadFull(raw, tb[:]); err != nil {
			out <- served{err: err}
			return
		}
		c, dev, err := Server(raw, tb[0], key, relayID)
		out <- served{c, tb[0], dev, err}
	}()
	return out
}

func TestRoundTripAndBlindness(t *testing.T) {
	a, b := net.Pipe()
	seen := &tap{Conn: b}
	got := serve(seen, userKey)
	dev := bytes.Repeat([]byte{7}, DeviceIDLen)
	c := Client(a, userKey, relayID, dev)
	go func() {
		_, _ = c.Write(append([]byte{typeTCP}, []byte("canary.example.org:443 GET /secret")...))
	}()
	s := <-got
	if s.err != nil || s.t != typeTCP || !bytes.Equal(s.device, dev) {
		t.Fatalf("%+v", s)
	}
	buf := make([]byte, 64)
	n, err := s.conn.Read(buf)
	if err != nil || string(buf[:n]) != "canary.example.org:443 GET /secret" {
		t.Fatalf("%q %v", buf[:n], err)
	}
	go func() { _, _ = s.conn.Write([]byte("canary answer")); _ = s.conn.CloseWrite() }()
	all, err := io.ReadAll(c)
	if err != nil || string(all) != "canary answer" {
		t.Fatalf("%q %v", all, err)
	}
	if w := seen.bytes(); bytes.Contains(w, []byte("canary")) || bytes.Contains(w, dev) {
		t.Fatal("the relay saw plaintext")
	} else if w[0] != typeTCP {
		t.Fatal("the type byte is not first in clear") // the positive control: the tap saw the stream
	}
}

// A relay holds only derived keys: a hello it makes with them (or with another
// user's key), a replayed hello, a hello moved to another type or relay, and an old
// plain stream all fail the same way, before the foreign counts anything.
func TestForgeriesRefused(t *testing.T) {
	try := func(name string, clientKey, clientRelay string, mangle func([]byte) []byte) error {
		t.Helper()
		a, b := net.Pipe()
		defer a.Close()
		got := serve(b, userKey)
		raw := mangleConn{Conn: a, f: mangle}
		c := Client(raw, clientKey, clientRelay, nil)
		go func() { _, _ = c.Write([]byte{typeTCP, 'x'}) }()
		select {
		case s := <-got:
			return s.err
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: no answer", name)
			return nil
		}
	}
	if err := try("derived key", "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3", relayID, nil); !errors.Is(err, ErrAuth) {
		t.Errorf("derived key: %v", err)
	}
	if err := try("other user", otherKey, relayID, nil); !errors.Is(err, ErrAuth) {
		t.Errorf("other user: %v", err)
	}
	if err := try("other relay", userKey, "e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2e2", nil); !errors.Is(err, ErrAuth) {
		t.Errorf("other relay: %v", err)
	}
	flip := func(b []byte) []byte {
		if len(b) > 0 && b[0] == typeTCP {
			b = append([]byte{typeOther}, b[1:]...)
		}
		return b
	}
	if err := try("type flipped", userKey, relayID, flip); !errors.Is(err, ErrAuth) {
		t.Errorf("type flipped: %v", err)
	}
	// An old app's plain stream: the type byte, then a TCP header.
	a, b := net.Pipe()
	got := serve(b, userKey)
	go func() {
		_, _ = a.Write(append([]byte{typeTCP}, bytes.Repeat([]byte("example.org:443"), 4)...))
		a.Close()
	}()
	if s := <-got; !errors.Is(s.err, ErrAuth) {
		t.Errorf("plain stream: %v", s.err)
	}

	// A replayed hello: refused at once (the foreign remembers it), and even later
	// without the app's private key the relay cannot send the first record.
	a, b = net.Pipe()
	rec := &tap{Conn: a}
	got = serve(b, userKey)
	c := Client(rec, userKey, relayID, nil)
	go func() { _, _ = c.Write([]byte{typeTCP, 'x'}) }()
	if s := <-got; s.err != nil {
		t.Fatal(s.err)
	}
	hello := rec.bytes()[:1+helloLen]
	a2, b2 := net.Pipe()
	got = serve(b2, userKey)
	answered := make(chan bool, 1)
	go func() {
		_, _ = a2.Write(hello)
		_, err := io.ReadFull(a2, make([]byte, replyLen))
		answered <- err == nil
		junk := make([]byte, 40)
		_, _ = rand.Read(junk)
		junk[0], junk[1] = 0, 38
		_, _ = a2.Write(junk)
		a2.Close()
	}()
	if s := <-got; !errors.Is(s.err, ErrAuth) {
		t.Errorf("replayed hello: %v", s.err)
	}
	b2.Close()
	if <-answered {
		t.Error("a replayed hello was answered")
	}
}

// The foreign remembers a hello's key for helloWindow, per relay.
func TestHelloWindow(t *testing.T) {
	h := &seenHellos{seen: map[string]time.Time{}}
	now := time.Now()
	pub := []byte("k")
	if !h.fresh("r1", pub, now) || h.fresh("r1", pub, now.Add(helloWindow-time.Second)) {
		t.Fatal("a replay within the window was taken")
	}
	if !h.fresh("r2", pub, now) {
		t.Fatal("the window is not per relay")
	}
	if !h.fresh("r1", pub, now.Add(helloWindow)) {
		t.Fatal("remembered past the window")
	}
}

// mangleConn changes what a client writes, as a relay could.
type mangleConn struct {
	net.Conn
	f func([]byte) []byte
}

func (m mangleConn) Write(p []byte) (int, error) {
	if m.f != nil {
		q := m.f(append([]byte(nil), p...))
		_, err := m.Conn.Write(q)
		return len(p), err
	}
	return m.Conn.Write(p)
}

// A relay that cuts a stream short, or changes a record, is noticed.
func TestTruncationAndTampering(t *testing.T) {
	a, b := net.Pipe()
	got := serve(b, userKey)
	c := Client(a, userKey, relayID, nil)
	go func() { _, _ = c.Write([]byte{typeTCP, 'h', 'i'}); a.Close() }()
	s := <-got
	if s.err != nil {
		t.Fatal(s.err)
	}
	if all, err := io.ReadAll(s.conn); !errors.Is(err, ErrTruncated) || string(all) != "hi" {
		t.Errorf("a cut stream: %q %v", all, err)
	}

	a, b = net.Pipe()
	got = serve(b, userKey)
	flipLast := func(p []byte) []byte {
		if len(p) > 30 {
			p[len(p)-1] ^= 1
		}
		return p
	}
	c = Client(mangleConn{Conn: a, f: nil}, userKey, relayID, nil)
	go func() { _, _ = c.Write([]byte{typeTCP}) }()
	s = <-got
	if s.err != nil {
		t.Fatal(s.err)
	}
	c.raw = mangleConn{Conn: a, f: flipLast}
	go func() { _, _ = c.Write(bytes.Repeat([]byte{'z'}, 100)) }()
	if _, err := s.conn.Read(make([]byte, 200)); !errors.Is(err, ErrAuth) {
		t.Errorf("a changed record: %v", err)
	}
}

// Every write is one record, so a datagram stays one record; big writes split.
func TestRecordsPerWrite(t *testing.T) {
	a, b := net.Pipe()
	seen := &tap{Conn: b}
	got := serve(seen, userKey)
	c := Client(a, userKey, relayID, nil)
	go func() { _, _ = c.Write([]byte{typeTCP}) }()
	s := <-got
	if s.err != nil {
		t.Fatal(s.err)
	}
	before := len(seen.bytes())
	big := make([]byte, 3*maxData+5)
	go func() {
		_, _ = c.Write([]byte("datagram"))
		_, _ = c.Write(big)
	}()
	buf := make([]byte, len(big))
	if n, _ := s.conn.Read(buf); string(buf[:n]) != "datagram" {
		t.Fatalf("%q", buf[:n])
	}
	if _, err := io.ReadFull(s.conn, buf); err != nil {
		t.Fatal(err)
	}
	if got := len(seen.bytes()) - before; got != len("datagram")+len(big)+5*Overhead {
		t.Errorf("%d bytes on the wire, want %d", got, len("datagram")+len(big)+5*Overhead)
	}
}

// A client closed before it wrote never starts the layer, and a Read then ends.
func TestCloseBeforeWrite(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := Client(a, userKey, relayID, nil)
	done := make(chan error, 1)
	go func() { _, err := c.Read(make([]byte, 1)); done <- err }()
	c.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read after close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a read before the first write hangs after Close")
	}
}

// A peer that takes the hello and never answers: Close ends the waiting Write at once,
// and without a Close the handshake gives up after handshakeTimeout.
func TestHandshakeWithNoReply(t *testing.T) {
	silent := func() (net.Conn, net.Conn) {
		a, b := net.Pipe()
		go func() { _, _ = io.Copy(io.Discard, b) }() // reads everything, answers nothing
		return a, b
	}
	a, b := silent()
	defer b.Close()
	c := Client(a, userKey, relayID, nil)
	wrote := make(chan error, 1)
	go func() { _, err := c.Write([]byte{typeTCP, 1, 2, 3}); wrote <- err }()
	time.Sleep(50 * time.Millisecond) // the handshake waits for the reply
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	for _, ch := range []chan error{closed, wrote} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("Close during a handshake with no reply hangs")
		}
	}

	a, b = silent()
	defer b.Close()
	c = Client(a, userKey, relayID, nil)
	c.hsTimeout = 100 * time.Millisecond
	go func() { _, err := c.Write([]byte{typeTCP}); wrote <- err }()
	select {
	case err := <-wrote:
		if !errors.Is(err, ErrNoReply) || errors.Is(err, ErrAuth) {
			t.Fatalf("a handshake with no reply: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the handshake has no deadline")
	}
	c.Close()

	// Closed unanswered (a relay that cannot reach the foreign): no reply, not a bad key.
	a, b = net.Pipe()
	go func() { _, _ = io.ReadFull(b, make([]byte, 1+helloLen)); b.Close() }()
	c = Client(a, userKey, relayID, nil)
	if _, err := c.Write([]byte{typeTCP}); !errors.Is(err, ErrNoReply) {
		t.Fatalf("closed unanswered: %v", err)
	}
	c.Close()
}

// CloseWrite before the first Write is an error: no half-closed stream without a handshake.
func TestCloseWriteBeforeWrite(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := Client(a, userKey, relayID, nil)
	if err := c.CloseWrite(); !errors.Is(err, ErrCloseWriteFirst) {
		t.Fatalf("CloseWrite before Write: %v", err)
	}
	c.Close()
}

// pair is a connected TCP pair on loopback (a stream as a pipe of the pool carries).
func pair(b *testing.B) (net.Conn, net.Conn) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer ln.Close()
	ch := make(chan net.Conn, 1)
	go func() { c, _ := ln.Accept(); ch <- c }()
	a, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		b.Fatal(err)
	}
	return a, <-ch
}

func benchCopy(b *testing.B, w io.Writer, r io.Reader) {
	chunk := make([]byte, 32<<10)
	b.SetBytes(int64(len(chunk)))
	done := make(chan struct{})
	go func() {
		buf := make([]byte, 64<<10)
		total := int64(b.N) * int64(len(chunk))
		for got := int64(0); got < total; {
			n, err := r.Read(buf)
			if err != nil {
				break
			}
			got += int64(n)
		}
		close(done)
	}()
	b.ResetTimer()
	for range b.N {
		if _, err := w.Write(chunk); err != nil {
			b.Fatal(err)
		}
	}
	<-done
}

// One stream, plain TCP on loopback: the baseline.
func BenchmarkPlain(b *testing.B) {
	a, c := pair(b)
	defer a.Close()
	defer c.Close()
	benchCopy(b, a, c)
}

// The same stream inside the layer.
func BenchmarkSealed(b *testing.B) {
	a, c := pair(b)
	defer a.Close()
	defer c.Close()
	got := serve(c, userKey)
	cl := Client(a, userKey, relayID, nil)
	if _, err := cl.Write([]byte{typeTCP}); err != nil {
		b.Fatal(err)
	}
	s := <-got
	if s.err != nil {
		b.Fatal(s.err)
	}
	benchCopy(b, cl, s.conn)
}
