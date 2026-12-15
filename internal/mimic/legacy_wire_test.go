package mimic

// Wire-compatibility pins. The functions below copy the v0.11.1 client and server
// handshakes (renamed; the MySQL greeting keeps the old layout with fixed bytes). Every mimic must keep working in
// both mixed pairs: an old hub against a new foreign, and a new hub against an old
// foreign. If one of these tests fails, the change broke the wire protocol.

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
	utls "github.com/refraction-networking/utls"
)

// ---- v0.11.1 client side ----

func legacyClientProveTLS(inner net.Conn, token string, certFP [32]byte) error {
	nonce := make([]byte, tlsNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	msg := make([]byte, 0, len(tlsAuthMagic)+tlsNonceLen+tlsMACLen)
	msg = append(msg, tlsAuthMagic...)
	msg = append(msg, nonce...)
	msg = append(msg, tlsAuthMAC(token, certFP, nonce, 'C')...)
	if _, err := inner.Write(msg); err != nil {
		return err
	}
	ack := make([]byte, tlsMACLen)
	if _, err := io.ReadFull(inner, ack); err != nil {
		return err
	}
	if !hmac.Equal(ack, tlsAuthMAC(token, certFP, nonce, 'S')) {
		return securestream.ErrAuth
	}
	return nil
}

func legacyTLSDial(conn net.Conn, token, sni string) (net.Conn, error) {
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	uconn := utls.UClient(conn, &utls.Config{ServerName: sni, InsecureSkipVerify: true}, utls.HelloChrome_Auto)
	if err := uconn.Handshake(); err != nil {
		return nil, fmt.Errorf("tls handshake: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	state := uconn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return nil, fmt.Errorf("no cert")
	}
	if err := legacyClientProveTLS(uconn, token, sha256.Sum256(state.PeerCertificates[0].Raw)); err != nil {
		return nil, err
	}
	return uconn, nil
}

func legacyClientPrologue(conn net.Conn, proto string) error {
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	defer conn.SetDeadline(time.Time{})
	switch proto {
	case "postgres":
		var msg [8]byte
		binary.BigEndian.PutUint32(msg[0:4], 8)
		binary.BigEndian.PutUint32(msg[4:8], pgSSLRequestCode)
		if _, err := conn.Write(msg[:]); err != nil {
			return err
		}
		var resp [1]byte
		if _, err := io.ReadFull(conn, resp[:]); err != nil {
			return err
		}
		if resp[0] != 'S' {
			return errNoStartTLS
		}
		return nil
	case "mysql":
		var hdr [4]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return err
		}
		plen := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
		if plen <= 0 || plen > 4096 {
			return errNoStartTLS
		}
		if _, err := io.ReadFull(conn, make([]byte, plen)); err != nil {
			return err
		}
		payload := make([]byte, 32)
		binary.LittleEndian.PutUint32(payload[0:4], 0x0108AA05)
		binary.LittleEndian.PutUint32(payload[4:8], 0x01000000)
		payload[8] = 0xff
		pkt := make([]byte, 4+len(payload))
		pkt[0] = byte(len(payload))
		pkt[3] = 1
		copy(pkt[4:], payload)
		_, err := conn.Write(pkt)
		return err
	case "smtp":
		if _, err := stReadLine(conn); err != nil {
			return err
		}
		if err := stWrite(conn, "EHLO hedioum"); err != nil {
			return err
		}
		for {
			l, err := stReadLine(conn)
			if err != nil {
				return err
			}
			if strings.HasPrefix(l, "250 ") {
				break
			}
		}
		if err := stWrite(conn, "STARTTLS"); err != nil {
			return err
		}
		_, err := stReadLine(conn)
		return err
	case "imap":
		if _, err := stReadLine(conn); err != nil {
			return err
		}
		if err := stWrite(conn, "a1 STARTTLS"); err != nil {
			return err
		}
		_, err := stReadLine(conn)
		return err
	}
	return errNoStartTLS
}

func legacySSHDial(conn net.Conn, token string) (net.Conn, error) {
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	defer conn.SetDeadline(time.Time{})
	br := bufio.NewReader(conn)
	if _, err := conn.Write([]byte(defaultSSHBanner)); err != nil {
		return nil, err
	}
	if _, err := br.ReadSlice('\n'); err != nil {
		return nil, err
	}
	return securestream.ClientHandshake(conn, br, token)
}

func legacyDial(proto string, conn net.Conn, token string) (net.Conn, error) {
	switch proto {
	case "ssh":
		return legacySSHDial(conn, token)
	case "tls", "imaps", "smtps":
		return legacyTLSDial(conn, token, "example")
	default:
		if err := legacyClientPrologue(conn, proto); err != nil {
			return nil, err
		}
		return legacyTLSDial(conn, token, "example")
	}
}

// ---- v0.11.1 server side ----

func legacyServerVerifyTLS(w io.Writer, r io.Reader, token string, certFP [32]byte) error {
	magic := make([]byte, len(tlsAuthMagic))
	if _, err := io.ReadFull(r, magic); err != nil {
		return securestream.ErrAuth
	}
	if !bytes.Equal(magic, []byte(tlsAuthMagic)) {
		return securestream.ErrAuth
	}
	body := make([]byte, tlsNonceLen+tlsMACLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return securestream.ErrAuth
	}
	nonce, mac := body[:tlsNonceLen], body[tlsNonceLen:]
	if !hmac.Equal(mac, tlsAuthMAC(token, certFP, nonce, 'C')) {
		return securestream.ErrAuth
	}
	_, err := w.Write(tlsAuthMAC(token, certFP, nonce, 'S'))
	return err
}

func legacyTLSAccept(conn net.Conn, token string, cert *tls.Certificate) (net.Conn, error) {
	tc := tls.Server(conn, &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"},
		Certificates: []tls.Certificate{*cert}})
	if err := tc.Handshake(); err != nil {
		return nil, err
	}
	if err := legacyServerVerifyTLS(tc, tc, token, sha256.Sum256(cert.Certificate[0])); err != nil {
		return nil, err
	}
	return tc, nil
}

func legacyServerPrologue(conn net.Conn, proto string) error {
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	defer conn.SetDeadline(time.Time{})
	switch proto {
	case "postgres":
		var buf [8]byte
		if _, err := io.ReadFull(conn, buf[:]); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(buf[0:4]) != 8 || binary.BigEndian.Uint32(buf[4:8]) != pgSSLRequestCode {
			return errNoStartTLS
		}
		_, err := conn.Write([]byte{'S'})
		return err
	case "mysql":
		// The v0.11.1 greeting layout (mysql_native_password).
		p := []byte{0x0a}
		p = append(p, "8.0.36"...)
		p = append(p, 0, 1, 2, 3, 4, 1, 2, 3, 4, 5, 6, 7, 8, 0, 0xff, 0xff, 0xff, 0x02, 0x00, 0xff, 0x81, 0x15)
		p = append(p, make([]byte, 10)...)
		p = append(p, []byte("abcdefghijkl")...)
		p = append(p, 0)
		p = append(p, "mysql_native_password"...)
		p = append(p, 0)
		pkt := append([]byte{byte(len(p)), byte(len(p) >> 8), byte(len(p) >> 16), 0}, p...)
		if _, err := conn.Write(pkt); err != nil {
			return err
		}
		var hdr [4]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return err
		}
		plen := int(hdr[0]) | int(hdr[1])<<8 | int(hdr[2])<<16
		if plen < 4 || plen > 4096 {
			return errNoStartTLS
		}
		payload := make([]byte, plen)
		if _, err := io.ReadFull(conn, payload); err != nil {
			return err
		}
		if binary.LittleEndian.Uint32(payload[0:4])&mysqlClientSSL == 0 {
			return errNoStartTLS
		}
		return nil
	case "smtp":
		if err := stWrite(conn, "220 mail ESMTP"); err != nil {
			return err
		}
		if _, err := stReadLine(conn); err != nil {
			return err
		}
		_ = stWrite(conn, "250-mail")
		_ = stWrite(conn, "250-STARTTLS")
		if err := stWrite(conn, "250 OK"); err != nil {
			return err
		}
		line, err := stReadLine(conn)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(line)), "STARTTLS") {
			return errNoStartTLS
		}
		return stWrite(conn, "220 2.0.0 Ready to start TLS")
	case "imap":
		if err := stWrite(conn, "* OK [CAPABILITY IMAP4rev1 STARTTLS] ready"); err != nil {
			return err
		}
		line, err := stReadLine(conn)
		if err != nil {
			return err
		}
		f := strings.Fields(line)
		if len(f) < 2 || strings.ToUpper(f[1]) != "STARTTLS" {
			return errNoStartTLS
		}
		return stWrite(conn, f[0]+" OK Begin TLS negotiation now")
	}
	return errNoStartTLS
}

func legacySSHAccept(conn net.Conn, token string) (net.Conn, error) {
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	defer conn.SetDeadline(time.Time{})
	br := bufio.NewReader(conn)
	if _, err := conn.Write([]byte(defaultSSHBanner)); err != nil {
		return nil, err
	}
	b, err := br.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(string(b), "SSH-2.0") {
		return nil, errors.New("bad banner")
	}
	return securestream.ServerHandshake(conn, br, token, nil)
}

func legacyAccept(proto string, conn net.Conn, token string, cert *tls.Certificate) (net.Conn, error) {
	switch proto {
	case "ssh":
		return legacySSHAccept(conn, token)
	case "tls", "imaps", "smtps":
		return legacyTLSAccept(conn, token, cert)
	default:
		if err := legacyServerPrologue(conn, proto); err != nil {
			return nil, err
		}
		return legacyTLSAccept(conn, token, cert)
	}
}

// ---- current implementations ----

func newServerFor(proto, token string, cert *tls.Certificate) ServerMimic {
	return newServerWithCompat(proto, token, cert, nil)
}

func newServerWithCompat(proto, token string, cert *tls.Certificate, compat *Compat) ServerMimic {
	tm := &TLSMimic{
		Token:          token,
		Filter:         securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return cert, nil },
		Compat:         compat,
	}
	switch proto {
	case "ssh":
		return &SSHMimic{Token: token, Filter: securestream.NewReplayFilter(0), DecoyAddr: "127.0.0.1:1",
			Banner: func() string { return defaultSSHBanner }, Compat: compat}
	case "tls":
		return tm
	case "imaps":
		tm.GreetAfter, tm.Decoy = MailGreetAfter, IMAPSDecoy
		return tm
	case "smtps":
		tm.GreetAfter, tm.Decoy = MailGreetAfter, SMTPSDecoy("mail.example")
		return tm
	default:
		return &StartTLSMimic{Proto: proto, TLS: tm}
	}
}

func newClientFor(proto, token string) ClientMimic {
	switch proto {
	case "ssh":
		return &SSHClient{Token: token}
	case "tls", "imaps", "smtps":
		return &TLSClient{Token: token, ServerName: "example", Profile: HelloProfileFor(proto)}
	default:
		return &StartTLSClient{Proto: proto, TLS: &TLSClient{Token: token, ServerName: "example", Profile: HelloProfileFor(proto)}}
	}
}

// echoPair runs accept on the server side and dial on the client side of a real
// TCP connection, then checks data flows both ways through the authed conns.
func echoPair(t *testing.T, accept func(net.Conn) (net.Conn, error), dial func(net.Conn) (net.Conn, error)) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srvErr := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		defer c.Close()
		a, err := accept(c)
		if err != nil {
			srvErr <- fmt.Errorf("server accept: %w", err)
			return
		}
		buf := make([]byte, 6)
		if _, err := io.ReadFull(a, buf); err != nil {
			srvErr <- err
			return
		}
		_, err = a.Write(buf)
		srvErr <- err
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a, err := dial(c)
	if err != nil {
		t.Fatalf("client dial: %v (server: %v)", err, <-srvErr)
	}
	if _, err := a.Write([]byte("ping42")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 6)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(a, got); err != nil {
		t.Fatalf("client read: %v (server: %v)", err, <-srvErr)
	}
	if string(got) != "ping42" {
		t.Fatalf("echo mismatch %q", got)
	}
	if err := <-srvErr; err != nil {
		t.Fatal(err)
	}
}

var wireProtos = []string{"ssh", "tls", "imaps", "smtps", "smtp", "imap", "postgres", "mysql"}

func TestWireCompatLegacyClientNewServer(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdef0123456789abcdef"
	for _, proto := range wireProtos {
		t.Run(proto, func(t *testing.T) {
			srv := newServerFor(proto, token, &cert)
			echoPair(t,
				func(c net.Conn) (net.Conn, error) {
					a, _, err := srv.Accept(c)
					return a, err
				},
				func(c net.Conn) (net.Conn, error) { return legacyDial(proto, c, token) })
		})
	}
}

func TestWireCompatNewClientLegacyServer(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdef0123456789abcdef"
	for _, proto := range wireProtos {
		t.Run(proto, func(t *testing.T) {
			cli := newClientFor(proto, token)
			echoPair(t,
				func(c net.Conn) (net.Conn, error) { return legacyAccept(proto, c, token, &cert) },
				cli.Dial)
		})
	}
}

// TestNewClientNeedsNoGrace: a current hub authenticates on every mimic with
// the legacy grace off (it is recognized from its first flight), and does not
// count as an older hub.
func TestNewClientNeedsNoGrace(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdef0123456789abcdef"
	compat := NewCompat("auto", "")
	compat.lastLegacy = time.Now().Add(-30 * 24 * time.Hour) // no old hub for a month
	for _, proto := range wireProtos {
		t.Run(proto, func(t *testing.T) {
			srv := newServerWithCompat(proto, token, &cert, compat)
			cli := newClientFor(proto, token)
			echoPair(t,
				func(c net.Conn) (net.Conn, error) {
					a, _, err := srv.Accept(c)
					return a, err
				},
				cli.Dial)
		})
	}
	if compat.Grace() {
		t.Fatal("a current hub was counted as an older one")
	}
	// An older hub on a port that needs no grace (web TLS) brings the grace back.
	srv := newServerWithCompat("tls", token, &cert, compat)
	echoPair(t,
		func(c net.Conn) (net.Conn, error) {
			a, _, err := srv.Accept(c)
			return a, err
		},
		func(c net.Conn) (net.Conn, error) { return legacyDial("tls", c, token) })
	if !compat.Grace() {
		t.Fatal("an older hub did not restore the grace")
	}
}

// TestHelloMarkOnEveryProfile: the mark survives each ClientHello profile and
// is refused for another token.
func TestHelloMarkOnEveryProfile(t *testing.T) {
	for _, p := range []HelloProfile{HelloBrowser, HelloMail, HelloDatabase} {
		a, b := net.Pipe()
		got := make(chan []byte, 1)
		go func() {
			buf := make([]byte, 8192)
			_ = b.SetReadDeadline(time.Now().Add(5 * time.Second))
			n, _ := io.ReadAtLeast(b, buf, 64)
			got <- buf[:n]
			b.Close()
		}()
		c := &TLSClient{Token: "tok-A-0123456789abcdef0123456789", ServerName: "example", Profile: p}
		go func() { _, _ = c.Dial(a) }()
		raw := <-got
		a.Close()
		if ok, _ := helloIsMarked(raw, c.Token); !ok {
			t.Fatalf("profile %v: hello not marked", p)
		}
		if ok, _ := helloIsMarked(raw, "another-token-0123456789abcdef01"); ok {
			t.Fatalf("profile %v: mark accepted for another token", p)
		}
	}
}

// TestOldHubRestoresExpiredGrace: a week after the last older hub the grace is
// gone and such a hub is sent to the decoy. Its auth bytes, seen on the way to
// the decoy, bring the grace back, so its next dial succeeds.
func TestOldHubRestoresExpiredGrace(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdef0123456789abcdef"
	// A decoy sshd that sends a banner and reads whatever comes.
	sshd, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshd.Close()
	go func() {
		for {
			c, err := sshd.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte(defaultSSHBanner))
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()
	for _, proto := range []string{"ssh", "imaps", "smtps"} {
		t.Run(proto, func(t *testing.T) {
			compat := NewCompat("auto", "")
			compat.lastLegacy = time.Now().Add(-30 * 24 * time.Hour)
			srv := newServerWithCompat(proto, token, &cert, compat)
			if m, ok := srv.(*SSHMimic); ok {
				m.DecoyAddr = sshd.Addr().String()
			}
			serve := func(c net.Conn) (net.Conn, error) {
				a, replay, err := srv.Accept(c)
				if err != nil && replay != nil {
					go srv.ProxyDecoy(replay)
					return nil, err
				}
				return a, err
			}
			// First dial: sent to the decoy.
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			firstAuthed := make(chan bool, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					firstAuthed <- false
					return
				}
				_, err = serve(c)
				firstAuthed <- err == nil
			}()
			c, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			_ = c.SetDeadline(time.Now().Add(3 * time.Second))
			if a, err := legacyDial(proto, c, token); err == nil {
				// The dial itself may pass on bytes it misreads; the tunnel must not work.
				_, _ = a.Write([]byte("x"))
			}
			// The old hub closes with the rest of the greeting unread, which
			// sends a reset. Over a real path the foreign has read the auth a
			// round trip before that; on loopback, wait a moment to keep that order.
			time.Sleep(300 * time.Millisecond)
			c.Close()
			ln.Close()
			if <-firstAuthed {
				// On a loaded machine the server may read the old hub's salt
				// together with its banner: it then authenticates at once and
				// there is no grace to restore.
				t.Skip("the first dial authenticated (salt read with the banner)")
			}
			deadline := time.Now().Add(3 * time.Second)
			for !compat.Grace() && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if !compat.Grace() {
				t.Fatal("the old hub's auth on the decoy path did not restore the grace")
			}
			// Second dial: works.
			echoPair(t,
				func(c net.Conn) (net.Conn, error) { return serve(c) },
				func(c net.Conn) (net.Conn, error) { return legacyDial(proto, c, token) })
		})
	}
}

// recordingConn keeps every byte written through it.
type recordingConn struct {
	net.Conn
	mu  sync.Mutex
	out []byte
}

func (r *recordingConn) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.out = append(r.out, p...)
	r.mu.Unlock()
	return r.Conn.Write(p)
}

// TestResentOldLoginKeepsGraceClosed: a recorded login of an old hub, resent
// after the grace ended (banner, pause, rest, as an old hub sends it), must not
// re-open the grace: its salt was accepted before, so the replay filter refuses it.
func TestResentOldLoginKeepsGraceClosed(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	sshd, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshd.Close()
	go func() {
		for {
			c, err := sshd.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = c.Write([]byte(defaultSSHBanner))
				_, _ = io.Copy(io.Discard, c)
			}()
		}
	}()
	compat := NewCompat("auto", "")
	srv := newServerWithCompat("ssh", token, nil, compat).(*SSHMimic)
	srv.DecoyAddr = sshd.Addr().String()
	serve := func(c net.Conn) (net.Conn, error) {
		a, replay, err := srv.Accept(c)
		if err != nil && replay != nil {
			go srv.ProxyDecoy(replay)
		}
		return a, err
	}

	// 1. The old hub logs in while the grace is on; an observer records it.
	var rec *recordingConn
	echoPair(t, serve, func(c net.Conn) (net.Conn, error) {
		rec = &recordingConn{Conn: c}
		return legacyDial("ssh", rec, token)
	})
	rec.mu.Lock()
	recorded := append([]byte(nil), rec.out...)
	rec.mu.Unlock()
	nl := bytes.IndexByte(recorded, '\n')
	if nl < 0 || len(recorded) < nl+1+securestream.SaltSize {
		t.Fatalf("recorded login too short: %d bytes", len(recorded))
	}

	// 2. A month later the grace is gone; the observer resends the login.
	compat.mu.Lock()
	compat.lastLegacy = time.Now().Add(-30 * 24 * time.Hour)
	compat.mu.Unlock()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _ = serve(c)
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
	_, _ = c.Write(recorded[:nl+1])
	time.Sleep(200 * time.Millisecond)
	_, _ = c.Write(recorded[nl+1:])
	time.Sleep(500 * time.Millisecond)
	if compat.Grace() {
		t.Fatal("a resent old-hub login re-opened the grace")
	}
}
