package mimic

import (
	"crypto/tls"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

// accept runs server.Accept on one connection and dials it with client: the key the
// server saw, or the server's error.
func acceptOnce(t *testing.T, server ServerMimic, client ClientMimic) (string, error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	type result struct {
		key string
		err error
	}
	done := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer c.Close()
		authed, replay, err := server.Accept(c)
		if err != nil {
			if replay != nil {
				replay.Close()
			}
			done <- result{err: err}
			return
		}
		buf := make([]byte, 2)
		if _, err := io.ReadFull(authed, buf); err == nil {
			_, _ = authed.Write(buf)
		}
		done <- result{key: KeyOf(authed)}
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if authed, err := client.Dial(conn); err == nil {
		if _, err := authed.Write([]byte("hi")); err == nil {
			_, _ = io.ReadFull(authed, make([]byte, 2))
		}
	}
	conn.Close()
	select {
	case r := <-done:
		return r.key, r.err
	case <-time.After(15 * time.Second):
		t.Fatal("server did not finish")
	}
	return "", nil
}

// A login whose key the server does not know yet gets one more try with the keys
// MoreKeys returns (a relay that synced meanwhile), on the SSH, TLS and STARTTLS paths.
func TestMoreKeysOpenTheServer(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	keys := func() []string { return []string{keyMaster} }
	for _, learns := range []bool{true, false} {
		var asked atomic.Int32
		more := func() []string {
			asked.Add(1)
			if !learns {
				return nil
			}
			return []string{keyMaster, keyAli}
		}
		newTLS := func() *TLSMimic {
			return &TLSMimic{Token: keyMaster, Keys: keys, MoreKeys: more, Filter: securestream.NewReplayFilter(0),
				GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
		}
		kinds := []struct {
			name   string
			server ServerMimic
			client ClientMimic
		}{
			{"ssh", &SSHMimic{Token: keyMaster, Keys: keys, MoreKeys: more, Filter: securestream.NewReplayFilter(0)}, &SSHClient{Token: keyAli}},
			{"tls", newTLS(), &TLSClient{Token: keyAli, ServerName: "example"}},
			{"smtp", &StartTLSMimic{Proto: "smtp", Host: "example", Seed: keyMaster, TLS: newTLS()},
				&StartTLSClient{Proto: "smtp", TLS: &TLSClient{Token: keyAli, ServerName: "example"}}},
		}
		for _, k := range kinds {
			before := asked.Load()
			key, err := acceptOnce(t, k.server, k.client)
			if asked.Load() != before+1 {
				t.Errorf("%s: MoreKeys asked %d times", k.name, asked.Load()-before)
			}
			switch {
			case learns && (err != nil || key != keyAli):
				t.Errorf("%s: the new key did not open the server: %q %v", k.name, key, err)
			case !learns && err == nil:
				t.Errorf("%s: a key nobody knows opened the server", k.name)
			}
		}
		// The master never needs a second try.
		before := asked.Load()
		if key, err := acceptOnce(t, newTLS(), &TLSClient{Token: keyMaster, ServerName: "example"}); err != nil || key != keyMaster || asked.Load() != before {
			t.Errorf("master: %q %v, asked %d", key, err, asked.Load()-before)
		}
	}
}

// A web client on a TLS port is not a tunnel login: it goes to the decoy without
// waiting for keys.
func TestMoreKeysNotForStrangers(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	m := &TLSMimic{Token: keyMaster, MoreKeys: func() []string { asked.Add(1); return nil },
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_, replay, err := m.Accept(c)
		if replay != nil {
			replay.Close()
		}
		done <- err
	}()
	c, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: example\r\n\r\n")
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a web client authenticated")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not hand the web client on")
	}
	if asked.Load() != 0 {
		t.Error("a web client made the server wait for keys")
	}
}

// On imaps (server-first, no grace for old hubs) a hello with no mark the server knows
// goes to the decoy before any login, so MoreKeys is never asked: Unmarked is told instead (a relay then
// asks for new keys). A known key is not reported.
func TestUnmarkedOnMailPorts(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	var unmarked, asked atomic.Int32
	newIMAPS := func() *TLSMimic {
		m := &TLSMimic{Token: keyMaster, Keys: func() []string { return []string{keyMaster} },
			MoreKeys: func() []string { asked.Add(1); return nil }, Unmarked: func() { unmarked.Add(1) },
			Filter:         securestream.NewReplayFilter(0),
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
		m.GreetAfter, m.Decoy = MailGreetAfter, IMAPSDecoy
		m.Compat = NewCompat("off", "") // no grace for old hubs: unmarked goes straight on
		return m
	}
	if _, err := acceptOnce(t, newIMAPS(), &TLSClient{Token: keyAli, ServerName: "example"}); err == nil {
		t.Fatal("an unknown key opened imaps")
	}
	if unmarked.Load() != 1 || asked.Load() != 0 {
		t.Fatalf("unknown key: unmarked %d, asked %d", unmarked.Load(), asked.Load())
	}
	if key, err := acceptOnce(t, newIMAPS(), &TLSClient{Token: keyMaster, ServerName: "example"}); err != nil || key != keyMaster || unmarked.Load() != 1 {
		t.Fatalf("master: %q %v, unmarked %d", key, err, unmarked.Load())
	}
}
