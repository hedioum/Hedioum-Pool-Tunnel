package mimic

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	utls "github.com/refraction-networking/utls"
)

const markToken = "0123456789abcdef0123456789abcdef"

// imapsGreetDelay connects to an imaps-style TLS mimic, finishes TLS, sends
// nothing and returns how long the greeting took.
func imapsGreetDelay(t *testing.T, addr string, prep func(u *utls.UConn)) time.Duration {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	u := utls.UClient(c, &utls.Config{ServerName: "x.example", InsecureSkipVerify: true}, utls.HelloFirefox_Auto)
	if prep != nil {
		prep(u)
	}
	if err := u.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	start := time.Now()
	_ = u.SetReadDeadline(time.Now().Add(30 * time.Second))
	if _, err := bufio.NewReader(u).ReadString('\n'); err != nil {
		t.Fatalf("no greeting: %v", err)
	}
	return time.Since(start)
}

// TestCopiedMarkIsAStranger: an observer who recorded a hub's ClientHello and
// sends its own hello with the copied random and session ID (its own key
// shares, no token) is greeted at once, like any stranger, not held as a hub.
func TestCopiedMarkIsAStranger(t *testing.T) {
	tm, ln := newTLSServer(t, markToken)
	tm.GreetAfter, tm.Decoy = MailGreetAfter, IMAPSDecoy
	tm.Compat = NewCompat("off", "")
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				if _, replay, err := tm.Accept(conn); err != nil && replay != nil {
					tm.ProxyDecoy(replay)
				}
			}()
		}
	}()
	// What an observer records from a real hub.
	hub := utls.UClient(nil, &utls.Config{ServerName: "x.example", InsecureSkipVerify: true}, utls.HelloFirefox_Auto)
	if err := markHello(hub, markToken, false); err != nil {
		t.Fatal(err)
	}
	rnd := append([]byte(nil), hub.HandshakeState.Hello.Random...)
	sid := append([]byte(nil), hub.HandshakeState.Hello.SessionId...)

	d := imapsGreetDelay(t, ln.Addr().String(), func(u *utls.UConn) {
		if err := u.BuildHandshakeState(); err != nil {
			t.Fatal(err)
		}
		u.HandshakeState.Hello.Random = rnd
		u.HandshakeState.Hello.SessionId = sid
		if err := u.MarshalClientHello(); err != nil {
			t.Fatal(err)
		}
	})
	if d > 2*time.Second {
		t.Fatalf("a peer with a copied mark was held like a hub for %v before the greeting", d)
	}
}

// capturedHello returns the bytes a current hub sends as its first flight.
func capturedHello(t *testing.T, token string) []byte {
	t.Helper()
	a, b := net.Pipe()
	got := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 8192)
		_ = b.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, _ := io.ReadAtLeast(b, buf, 64)
		got <- buf[:n]
		b.Close()
	}()
	c := &TLSClient{Token: token, ServerName: "example", Profile: HelloMail}
	go func() { _, _ = c.Dial(a) }()
	raw := <-got
	a.Close()
	return raw
}

// TestReplayedMarkedHelloIsUnmarked: the random of every marked hello is
// remembered; the same hello again counts as unmarked.
func TestReplayedMarkedHelloIsUnmarked(t *testing.T) {
	m := &TLSMimic{Token: markToken, Filter: securestream.NewReplayFilter(0)}
	raw := capturedHello(t, markToken)
	if !m.markedHello(raw) {
		t.Fatal("a hub's hello is not marked")
	}
	if m.markedHello(raw) {
		t.Fatal("a replayed marked hello was taken as marked")
	}
	if !m.markedHello(capturedHello(t, markToken)) {
		t.Fatal("a fresh hello after a replay is not marked")
	}
}

// TestShortTokenSendsNoMark: a legacy short token is not used for the mark (it
// could be searched offline from one hello).
func TestShortTokenSendsNoMark(t *testing.T) {
	if ok, _ := helloIsMarked(capturedHello(t, "0123456789abcdef"), "0123456789abcdef"); ok {
		t.Fatal("a hub with a short token marked its hello")
	}
}
