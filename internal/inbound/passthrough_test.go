package inbound

import (
	"crypto/tls"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
)

const tunnelSNI = "tunnel.example.test"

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
	go r.handle(&Server{}, server, f, "tls", func() { close(released) })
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
