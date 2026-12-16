package mimic

import (
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

const (
	keyMaster   = "00112233445566778899aabbccddeeff"
	keyAli      = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	keyBita     = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	keyStranger = "ffffffffffffffffffffffffffffffff"
)

// Every key in the set opens the server, the server learns which one was used, and a
// key outside the set is a stranger, on the SSH, TLS, implicit-TLS mail and STARTTLS
// paths alike.
func TestUserKeysOpenTheServer(t *testing.T) {
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "example")
	if err != nil {
		t.Fatal(err)
	}
	keys := func() []string { return []string{keyMaster, keyAli, keyBita} }
	newTLS := func() *TLSMimic {
		return &TLSMimic{Token: keyMaster, Keys: keys, Filter: securestream.NewReplayFilter(0),
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	}
	imaps := newTLS()
	imaps.GreetAfter = MailGreetAfter
	imaps.Decoy = IMAPSDecoy
	kinds := []struct {
		name   string
		server ServerMimic
		client func(key string) ClientMimic
	}{
		{"ssh", &SSHMimic{Token: keyMaster, Keys: keys, Filter: securestream.NewReplayFilter(0)},
			func(k string) ClientMimic { return &SSHClient{Token: k} }},
		{"tls", newTLS(), func(k string) ClientMimic { return &TLSClient{Token: k, ServerName: "example"} }},
		{"imaps", imaps, func(k string) ClientMimic { return &TLSClient{Token: k, ServerName: "example"} }},
		{"smtp", &StartTLSMimic{Proto: "smtp", Host: "example", Seed: keyMaster, TLS: newTLS()},
			func(k string) ClientMimic {
				return &StartTLSClient{Proto: "smtp", TLS: &TLSClient{Token: k, ServerName: "example"}}
			}},
	}
	for _, kind := range kinds {
		for _, key := range []string{keyMaster, keyAli, keyBita, keyStranger} {
			t.Run(kind.name+"/"+key[:4], func(t *testing.T) {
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
					authed, replay, err := kind.server.Accept(c)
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
				authed, cerr := kind.client(key).Dial(conn)
				if cerr == nil {
					if _, err := authed.Write([]byte("hi")); err == nil {
						_, cerr = io.ReadFull(authed, make([]byte, 2))
					} else {
						cerr = err
					}
				}
				conn.Close()
				var r result
				select {
				case r = <-done:
				case <-time.After(15 * time.Second):
					t.Fatal("server did not finish")
				}
				if key == keyStranger {
					if r.err == nil || cerr == nil {
						t.Fatalf("a stranger's key opened the server (server key %q, client err %v)", r.key, cerr)
					}
					return
				}
				if r.err != nil || cerr != nil {
					t.Fatalf("server %v, client %v", r.err, cerr)
				}
				if r.key != key {
					t.Fatalf("server saw key %q, want %q", r.key, key)
				}
			})
		}
	}
}

// With no key set the master alone opens the server, as before users existed.
func TestNoUserKeysIsMasterOnly(t *testing.T) {
	m := &TLSMimic{Token: keyMaster}
	if k := m.keys(); len(k) != 1 || k[0] != keyMaster {
		t.Fatalf("keys = %v", k)
	}
	m.Keys = func() []string { return nil }
	if k := m.keys(); len(k) != 1 || k[0] != keyMaster {
		t.Fatalf("an empty key set must fall back to the master: %v", k)
	}
}
