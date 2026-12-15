package egress

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

const tunnelSNI = "tunnel.example.test"

// startPassthroughListener runs a tls mimic listener whose SNI pass-through table is
// routes, and returns its address and the fingerprint of Hedioum's certificate.
func startPassthroughListener(t *testing.T, routes map[string]string) (string, [32]byte) {
	t.Helper()
	port := freeLoopbackPort(t)
	ml := config.MimicListener{Type: "tls", Port: port, ServerName: tunnelSNI}
	cfg := &config.AppConfig{Role: "foreign", AuthToken: frontProxyToken, DecoyStyle: "apache",
		Mimics: []config.MimicListener{ml}, SNIPassthrough: map[string]map[string]string{"tls": routes}}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", tunnelSNI)
	if err != nil {
		t.Fatal(err)
	}
	go startMimicListener(cfg, ml, securestream.NewReplayFilter(0), certMgr)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	waitListening(t, addr)
	return addr, certMgr.SelfSignedFingerprint()
}

// startTLSBackend runs a TLS echo server (the "other service") with its own certificate.
func startTLSBackend(t *testing.T) (string, [32]byte) {
	t.Helper()
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "panel.example.test")
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := tlscert.LeafFingerprint(&cert)
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return l.Addr().String(), fp
}

// dialTLS connects with crypto/tls and returns the conn and the served cert fingerprint.
func dialTLS(t *testing.T, addr, sni string) (*tls.Conn, [32]byte) {
	t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", addr, &tls.Config{ServerName: sni, InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("dial %s (SNI %q): %v", addr, sni, err)
	}
	return c, sha256.Sum256(c.ConnectionState().PeerCertificates[0].Raw)
}

func TestSNIRouterBackendFor(t *testing.T) {
	r := &sniRouter{
		routes: map[string]string{"panel.example.test": "127.0.0.1:1", "*": "127.0.0.1:2"},
		tunnel: map[string]bool{tunnelSNI: true, "real.example.test": true},
	}
	for sni, want := range map[string]string{
		"panel.example.test": "127.0.0.1:1", "PANEL.example.test": "127.0.0.1:1",
		"other.example.test": "127.0.0.1:2",
		tunnelSNI:            "", "Tunnel.Example.Test": "", "real.example.test": "", "": "",
	} {
		if got := r.backendFor(sni); got != want {
			t.Errorf("backendFor(%q) = %q, want %q", sni, got, want)
		}
	}
	delete(r.routes, "*")
	if r.backendFor("other.example.test") != "" {
		t.Error("without * an unlisted SNI stays with Hedioum")
	}
}

// A listed SNI reaches the backend: the client sees the backend's certificate and data
// flows both ways.
func TestPassthroughSplicesListedSNI(t *testing.T) {
	be, beFP := startTLSBackend(t)
	addr, ownFP := startPassthroughListener(t, map[string]string{"panel.example.test": be})
	c, fp := dialTLS(t, addr, "panel.example.test")
	defer c.Close()
	if fp != beFP || fp == ownFP {
		t.Fatal("a listed SNI must get the backend's certificate")
	}
	if _, err := c.Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != "ping\n" {
		t.Fatalf("echo through the splice: %q %v", line, err)
	}
}

// The backend receives the client's bytes exactly as sent, ClientHello included.
func TestPassthroughForwardsHelloUnchanged(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan []byte, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		b, _ := io.ReadAll(c)
		got <- b
	}()
	addr, _ := startPassthroughListener(t, map[string]string{"*": l.Addr().String()})
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	rec := &writeRecorder{Conn: raw}
	_ = rec.SetDeadline(time.Now().Add(1500 * time.Millisecond))
	_ = tls.Client(rec, &tls.Config{ServerName: "any.example.test", InsecureSkipVerify: true}).Handshake() // no ServerHello comes
	select {
	case b := <-got:
		if sent := rec.bytes(); len(sent) == 0 || !bytes.Equal(b, sent) {
			t.Fatalf("backend got %d bytes, client sent %d; they must be identical", len(b), len(sent))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the backend received nothing")
	}
}

type writeRecorder struct {
	net.Conn
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *writeRecorder) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf.Write(p)
	w.mu.Unlock()
	return w.Conn.Write(p)
}

func (w *writeRecorder) bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.buf.Bytes()...)
}

// The tunnel itself is unchanged: a real (uTLS Chrome) client with the tunnel SNI, and
// one without SNI, authenticate even with a catch-all route.
func TestPassthroughKeepsTunnel(t *testing.T) {
	be, _ := startTLSBackend(t)
	addr, _ := startPassthroughListener(t, map[string]string{"*": be})
	for _, sni := range []string{tunnelSNI, ""} {
		c, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		authed, err := (&mimic.TLSClient{Token: frontProxyToken, ServerName: sni}).Dial(c)
		if err != nil {
			t.Fatalf("tunnel with SNI %q: %v", sni, err)
		}
		authed.Close()
	}
}

// Token-less clients that are not routed away get Hedioum's own TLS and decoy, and so
// does a listed SNI whose backend is down. Plain HTTP gets the same answer as a
// listener without pass-through.
func TestPassthroughFallsBackToHedioum(t *testing.T) {
	dead := net.JoinHostPort("127.0.0.1", strconv.Itoa(freeLoopbackPort(t)))
	addr, ownFP := startPassthroughListener(t, map[string]string{"panel.example.test": dead})
	for _, sni := range []string{"panel.example.test", "unlisted.example.test", tunnelSNI} {
		c, fp := dialTLS(t, addr, sni)
		if fp != ownFP {
			t.Errorf("SNI %q must get Hedioum's certificate", sni)
		}
		_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		line, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || !strings.HasPrefix(line, "HTTP/1.") {
			t.Errorf("SNI %q: decoy answer %q %v", sni, line, err)
		}
		c.Close()
	}
	plain := startTLSListener(t, false, "", false)
	a := httpStatus(t, addr)
	b := httpStatus(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(plain)))
	if a == "" || a != b {
		t.Fatalf("plain HTTP on the port: %q with pass-through, %q without", a, b)
	}
}

func httpStatus(t *testing.T, addr string) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "GET / HTTP/1.0\r\n\r\n")
	line, _ := bufio.NewReader(c).ReadString('\n')
	return line
}

func TestPeekClientHello(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		_ = tls.Client(a, &tls.Config{ServerName: "peek.example.test", InsecureSkipVerify: true}).Handshake()
	}()
	sni, ok, prefix, _ := peekClientHello(b, 2*time.Second)
	if !ok || sni != "peek.example.test" || len(prefix) < 5 || prefix[0] != 0x16 {
		t.Fatalf("sni=%q ok=%v prefix=%d", sni, ok, len(prefix))
	}
	// Not TLS: not ok, and the bytes are kept for the replay.
	c, d := net.Pipe()
	defer c.Close()
	defer d.Close()
	go func() { _, _ = io.WriteString(c, "GET / HTTP/1.0\r\n\r\n") }()
	sni, ok, prefix, _ = peekClientHello(d, 2*time.Second)
	if ok || sni != "" || !strings.HasPrefix(string(prefix), "GET") {
		t.Fatalf("plain HTTP: sni=%q ok=%v prefix=%q", sni, ok, prefix)
	}
}

// fakeMimic records which path a connection took.
type fakeMimic struct{ decoy, accepted chan net.Conn }

func (f *fakeMimic) Accept(c net.Conn) (net.Conn, net.Conn, error) {
	f.accepted <- c
	return nil, c, securestream.ErrAuth
}
func (f *fakeMimic) ProxyDecoy(c net.Conn) { f.decoy <- c }
func (f *fakeMimic) Name() string          { return "fake" }

// A client that stalls inside its hello is closed once the mimic's own handshake
// deadline passes, as a TLS server does; it is never handed to a decoy (which
// would answer a TLS client in plaintext).
func TestPassthroughStalledHelloIsClosed(t *testing.T) {
	old := helloPeekTimeout
	helloPeekTimeout = 200 * time.Millisecond
	defer func() { helloPeekTimeout = old }()
	r := &sniRouter{routes: map[string]string{"*": "127.0.0.1:1"}, tunnel: map[string]bool{}}
	f := &fakeMimic{decoy: make(chan net.Conn, 1), accepted: make(chan net.Conn, 1)}
	client, server := net.Pipe()
	defer client.Close()
	released := make(chan struct{})
	go r.handle(server, f, "tls", func() { close(released) })
	go func() { _, _ = client.Write([]byte{0x16, 0x03, 0x01, 0x02, 0x00, 0x01}) }() // half a hello
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	if n, err := client.Read(make([]byte, 64)); err == nil {
		t.Fatalf("the stalled client got %d bytes instead of a close", n)
	}
	select {
	case <-f.decoy:
		t.Fatal("a stalled hello must not reach the decoy")
	case <-f.accepted:
		t.Fatal("a stalled hello must not reach the mimic handshake again")
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("the pre-auth slot was not released")
	}
}
