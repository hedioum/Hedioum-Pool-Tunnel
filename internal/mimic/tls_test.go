package mimic

import (
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

func newTLSServer(t *testing.T, token string) (*TLSMimic, net.Listener) {
	t.Helper()
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &TLSMimic{
		Token:          token,
		Filter:         securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil },
	}
	return m, ln
}

// TestTLSMimicRoundTrip: uTLS client ↔ stdlib server, channel-bound auth, data echo.
func TestTLSMimicRoundTrip(t *testing.T) {
	const token = "tls-round-trip-secret"
	srv, ln := newTLSServer(t, token)
	defer ln.Close()

	srvErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		authed, _, err := srv.Accept(conn)
		if err != nil {
			srvErr <- err
			return
		}
		buf := make([]byte, 5)
		if _, err := io.ReadFull(authed, buf); err != nil {
			srvErr <- err
			return
		}
		_, err = authed.Write(buf)
		srvErr <- err
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cli := &TLSClient{Token: token, ServerName: "example"}
	authed, err := cli.Dial(conn)
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	if _, err := authed.Write([]byte("howdy")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(authed, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "howdy" {
		t.Fatalf("echo mismatch: %q", got)
	}
	if err := <-srvErr; err != nil {
		t.Fatalf("server side: %v", err)
	}
}

// TestTLSMimicALPNIsHTTP11 guards the ALPN fix: a client offering h2 + http/1.1 must
// negotiate http/1.1 (never h2), because the decoys speak HTTP/1.1 — negotiating h2
// left real browsers with an empty page (found in live testing).
func TestTLSMimicALPNIsHTTP11(t *testing.T) {
	srv, ln := newTLSServer(t, "server-token")
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if _, replay, err := srv.Accept(conn); err != nil {
			srv.ProxyDecoy(replay)
		}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true, ServerName: "example", NextProtos: []string{"h2", "http/1.1"}})
	if err := tc.Handshake(); err != nil {
		t.Fatalf("tls handshake: %v", err)
	}
	if got := tc.ConnectionState().NegotiatedProtocol; got != "http/1.1" {
		t.Fatalf("negotiated ALPN = %q, want http/1.1 (h2 breaks the decoy)", got)
	}
	if _, err := tc.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	tc.SetReadDeadline(time.Now().Add(4 * time.Second))
	got, _ := io.ReadAll(tc)
	if !bytes.Contains(got, []byte("200 OK")) {
		t.Fatalf("decoy did not respond over the negotiated protocol: %q", got)
	}
}

// TestTLSMimicWrongTokenToWebDecoy: a wrong token (or a browser) gets the web page.
func TestTLSMimicWebDecoy(t *testing.T) {
	srv, ln := newTLSServer(t, "server-token")
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if _, replay, err := srv.Accept(conn); err != nil {
			srv.ProxyDecoy(replay) // DecoyAddr == "" -> built-in page
		}
	}()

	// A "browser": real TLS (accept self-signed) then a plain HTTP GET.
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true, ServerName: "example"})
	if err := tc.Handshake(); err != nil {
		t.Fatalf("tls handshake: %v", err)
	}
	if _, err := tc.Write([]byte("GET / HTTP/1.1\r\nHost: example\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	tc.SetReadDeadline(time.Now().Add(4 * time.Second))
	// The Apache default page spans several KB / TLS records; drain until the
	// connection closes so the assertions don't race a partial first read.
	got, _ := io.ReadAll(tc)
	for _, want := range []string{"200 OK", "Server: Apache", "It works", "Apache2 Ubuntu Default Page"} {
		if !bytes.Contains(got, []byte(want)) {
			t.Fatalf("web decoy response missing %q: %q", want, got)
		}
	}
}

// TestTLSMimicExtraALPN: acme-tls/1 is selected only when ExtraALPN offers it for
// that hello (an ACME order is running); otherwise it is never negotiated.
func TestTLSMimicExtraALPN(t *testing.T) {
	for _, pending := range []bool{false, true} {
		srv, ln := newTLSServer(t, "alpn-secret")
		srv.ExtraALPN = func(h *tls.ClientHelloInfo) []string {
			if pending {
				return []string{"acme-tls/1"}
			}
			return nil
		}
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, replay, _ := srv.Accept(c)
			if replay != nil {
				replay.Close()
			}
		}()
		// The ACME validator offers only acme-tls/1; a prober may offer both.
		protos := []string{"acme-tls/1", "http/1.1"}
		if pending {
			protos = []string{"acme-tls/1"}
		}
		c, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true, NextProtos: protos})
		if err != nil {
			t.Fatal(err)
		}
		got := c.ConnectionState().NegotiatedProtocol
		c.Close()
		ln.Close()
		if pending && got != "acme-tls/1" {
			t.Fatalf("pending order: negotiated %q, want acme-tls/1", got)
		}
		if !pending && got != "http/1.1" {
			t.Fatalf("no order: negotiated %q, want http/1.1", got)
		}
	}
}

// TestHelloProfiles (D8): each profile authenticates, and the hello matches the
// client a user of that port runs: a browser offers h2 and GREASE, a mail
// client offers no ALPN and no GREASE, a Go database driver no ALPN.
func TestHelloProfiles(t *testing.T) {
	const token = "hello-profile-secret"
	isGrease := func(v uint16) bool { return v&0x0f0f == 0x0a0a }
	for _, p := range []HelloProfile{HelloBrowser, HelloMail, HelloDatabase} {
		srv, ln := newTLSServer(t, token)
		var hello *tls.ClientHelloInfo
		srv.ExtraALPN = func(h *tls.ClientHelloInfo) []string { hello = h; return nil }
		done := make(chan error, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				done <- err
				return
			}
			authed, _, err := srv.Accept(c)
			if authed != nil {
				authed.Close()
			}
			done <- err
		}()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (&TLSClient{Token: token, ServerName: "example", Profile: p}).Dial(c); err != nil {
			t.Fatalf("profile %d: %v", p, err)
		}
		if err := <-done; err != nil {
			t.Fatalf("profile %d: server: %v", p, err)
		}
		c.Close()
		ln.Close()
		grease := false
		for _, cs := range hello.CipherSuites {
			grease = grease || isGrease(cs)
		}
		switch p {
		case HelloBrowser:
			if !grease || !slices.Contains(hello.SupportedProtos, "h2") {
				t.Fatalf("browser hello: grease=%v alpn=%v", grease, hello.SupportedProtos)
			}
		case HelloMail, HelloDatabase:
			if grease || len(hello.SupportedProtos) != 0 {
				t.Fatalf("profile %d hello: grease=%v alpn=%v", p, grease, hello.SupportedProtos)
			}
		}
	}
	if HelloProfileFor("imaps") != HelloMail || HelloProfileFor("mysql") != HelloDatabase || HelloProfileFor("grafana") != HelloBrowser {
		t.Fatal("HelloProfileFor mapping")
	}
}
