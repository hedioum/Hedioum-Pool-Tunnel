package mimic

import (
	"bytes"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
)

// TestHandshakeLargeTransferTCP drives several MB through the full mimic + bufio +
// securestream path, echoed back, to prove the shared bufio.Reader never loses or
// corrupts data — including AEAD frames larger than the bufio buffer.
func TestHandshakeLargeTransferTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const token = "large-transfer-secret"
	payload := make([]byte, 3*1024*1024+777)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}

	srvErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		sc, _, err := PerformServerHandshake(conn, token, securestream.NewReplayFilter(0), "")
		if err != nil {
			srvErr <- err
			return
		}
		got := make([]byte, len(payload))
		if _, err := io.ReadFull(sc, got); err != nil {
			srvErr <- err
			return
		}
		if !bytes.Equal(got, payload) {
			srvErr <- io.ErrUnexpectedEOF // signal mismatch
			return
		}
		_, err = sc.Write(got) // echo
		srvErr <- err
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	sc, err := PerformClientHandshake(conn, token)
	if err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	go func() { _, _ = io.Copy(sc, bytes.NewReader(payload)) }()

	echo := make([]byte, len(payload))
	if _, err := io.ReadFull(sc, echo); err != nil {
		t.Fatalf("client read echo: %v", err)
	}
	if !bytes.Equal(echo, payload) {
		t.Fatal("echoed payload mismatch")
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("server side: %v", err)
	}
}

// TestHandshakeRoundTripTCP verifies banner exchange + AEAD upgrade + data flow
// over a real TCP connection when both sides share the token.
func TestHandshakeRoundTripTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const token = "integration-shared-secret"
	filter := securestream.NewReplayFilter(0)
	srvErr := make(chan error, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		sc, _, err := PerformServerHandshake(conn, token, filter, "")
		if err != nil {
			srvErr <- err
			return
		}
		buf := make([]byte, 5)
		if _, err := io.ReadFull(sc, buf); err != nil {
			srvErr <- err
			return
		}
		_, err = sc.Write(buf) // echo
		srvErr <- err
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	sc, err := PerformClientHandshake(conn, token)
	if err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	if _, err := sc.Write([]byte("hello")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(sc, got); err != nil {
		t.Fatalf("client read: %v", err)
	}
	if string(got) != "hello" {
		t.Fatalf("echo mismatch: %q", got)
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("server side: %v", err)
	}
}

// TestWrongTokenRoutesToDecoy verifies the server returns ErrAuth for a bad token
// and the returned ReplayConn still carries the original client banner, so the
// decoy receives the exact bytes the peer sent.
func TestWrongTokenRoutesToDecoy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type result struct {
		err    error
		replay net.Conn
	}
	srvCh := make(chan result, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvCh <- result{err: err}
			return
		}
		_, replay, err := PerformServerHandshake(conn, "server-token", securestream.NewReplayFilter(0), "")
		srvCh <- result{err: err, replay: replay}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Client uses a different token; drive its handshake in the background since it
	// will block/timeout once the server stops reading.
	go PerformClientHandshake(conn, "client-token")

	select {
	case r := <-srvCh:
		if r.err != securestream.ErrAuth {
			t.Fatalf("expected ErrAuth, got %v", r.err)
		}
		if r.replay == nil {
			t.Fatal("expected a replay conn for the decoy")
		}
		r.replay.SetReadDeadline(time.Now().Add(2 * time.Second))
		head := make([]byte, 8)
		n, _ := io.ReadFull(r.replay, head)
		if !strings.HasPrefix(string(head[:n]), "SSH-2.0") {
			t.Fatalf("replay stream should start with the recorded SSH banner, got %q", head[:n])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server handshake did not return")
	}
}

// TestFetchRealSSHBanner verifies we read the decoy's banner line verbatim.
func TestFetchRealSSHBanner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const want = "SSH-2.0-OpenSSH_9.6p1 Ubuntu-3\r\n"
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		c.Write([]byte(want))
		time.Sleep(50 * time.Millisecond)
		c.Close()
	}()

	got, err := FetchRealSSHBanner(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("banner mismatch: got %q want %q", got, want)
	}
}

// TestServerPresentsMirroredBanner verifies the egress presents exactly the
// banner it was given, so it can byte-match the real sshd for decoy passthrough.
func TestServerPresentsMirroredBanner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	const banner = "SSH-2.0-OpenSSH_9.9p1 MirrorTest\r\n"
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		// Auth will fail (the client below sends nothing valid), but the banner is
		// presented before any authentication.
		PerformServerHandshake(conn, "tok", nil, banner)
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	got, err := readBannerConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	if got != banner {
		t.Fatalf("presented banner: got %q want %q", got, banner)
	}
}

// bannerOnlyDelay runs a banner-only probe (sends its banner after ours, then
// nothing) against an SSH mimic and returns when sshd's packet reached it.
func bannerOnlyDelay(t *testing.T, compat *Compat) time.Duration {
	t.Helper()
	return firstFlightDelay(t, compat, "SSH-2.0-OpenSSH_9.6\r\n")
}

// firstFlightDelay sends first after the mimic's banner and measures how long
// until the (fake) sshd behind it answers the replayed bytes.
func firstFlightDelay(t *testing.T, compat *Compat, first string) time.Duration {
	t.Helper()
	sshd, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshd.Close()
	go func() {
		c, err := sshd.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = c.Write([]byte(defaultSSHBanner))
		if _, err := c.Read(make([]byte, 256)); err != nil { // the replayed client bytes
			return
		}
		_, _ = c.Write([]byte("KEXINIT-FROM-SSHD"))
		time.Sleep(2 * time.Second)
	}()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m := &SSHMimic{Token: "0123456789abcdef0123456789abcdef", DecoyAddr: sshd.Addr().String(),
		Banner: func() string { return defaultSSHBanner }, Compat: compat}
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		if _, replay, err := m.Accept(c); err != nil {
			m.ProxyDecoy(replay)
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := readBannerConn(c); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := c.Write([]byte(first)); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil {
		t.Fatalf("no packet from sshd: %v", err)
	}
	if string(buf[:n]) != "KEXINIT-FROM-SSHD" {
		t.Fatalf("got %q", buf[:n])
	}
	return time.Since(start)
}

// TestBannerOnlyProbeReachesSSHDQuickly: with no older hub left (Compat off, or
// auto a week after the last one), a banner-only probe gets sshd's KEXINIT at
// once, as from a real sshd; while older hubs may dial it gets it after the
// grace (3-8 s), never later.
func TestBannerOnlyProbeReachesSSHDQuickly(t *testing.T) {
	if d := bannerOnlyDelay(t, NewCompat("off", "")); d > 200*time.Millisecond {
		t.Fatalf("without the legacy grace sshd's packet arrived after %v", d)
	}
	if d := bannerOnlyDelay(t, nil); d < graceWaitMin || d > graceWaitMin+1500*time.Millisecond {
		t.Fatalf("with the legacy grace sshd's packet arrived after %v", d)
	}
}

// TestNonSSHFirstBytesReachSSHDAtOnce: bytes that cannot start an SSH banner
// (no hub sends them) go to sshd as they arrive, even during the legacy grace,
// not after the 8 s handshake timeout waiting for a line end.
func TestNonSSHFirstBytesReachSSHDAtOnce(t *testing.T) {
	for _, first := range []string{"\x01\x02\x03 garbage without a line end", "GET / HTTP/1.0\r\n\r\n"} {
		if d := firstFlightDelay(t, nil, first); d > 500*time.Millisecond {
			t.Fatalf("%q: sshd's answer arrived after %v", first, d)
		}
	}
}
