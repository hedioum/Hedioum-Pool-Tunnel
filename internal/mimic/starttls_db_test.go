package mimic

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// runProloguePair runs a server prologue and client prologue against each other over
// an in-memory pipe and returns both results.
func runProloguePair(proto string) (serverErr, clientErr error) {
	c, s := net.Pipe()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	_ = s.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan error, 1)
	go func() { done <- (&StartTLSMimic{Proto: proto, Host: "mail.example"}).serverPrologue(s) }()
	clientErr = clientStartTLSPrologue(c, proto)
	serverErr = <-done
	c.Close()
	s.Close()
	return
}

// TestPostgresPrologueRoundTrip: our client's SSLRequest and the server's 'S' reply
// interoperate.
func TestPostgresPrologueRoundTrip(t *testing.T) {
	se, ce := runProloguePair("postgres")
	if se != nil || ce != nil {
		t.Fatalf("postgres prologue failed: server=%v client=%v", se, ce)
	}
}

// TestMySQLPrologueRoundTrip: the server greeting + client SSL-request interoperate.
func TestMySQLPrologueRoundTrip(t *testing.T) {
	se, ce := runProloguePair("mysql")
	if se != nil || ce != nil {
		t.Fatalf("mysql prologue failed: server=%v client=%v", se, ce)
	}
}

// TestPostgresProbeRejected: a non-Postgres probe (e.g. an HTTP GET) is bounced to
// the decoy, not accepted as a client.
func TestPostgresProbeRejected(t *testing.T) {
	c, s := net.Pipe()
	_ = s.SetDeadline(time.Now().Add(3 * time.Second))
	go func() {
		_, _ = c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
	}()
	err := (&StartTLSMimic{Proto: "postgres", Host: "mail.example"}).serverPrologue(s)
	c.Close()
	s.Close()
	if !errors.Is(err, errNoStartTLS) {
		t.Fatalf("HTTP probe should be rejected as non-Postgres, got %v", err)
	}
}

// TestMySQLGreetingShape: the greeting is a well-formed v10 packet — correct length
// header, protocol 10, version string, and CLIENT_SSL advertised.
func TestMySQLGreetingShape(t *testing.T) {
	g := buildMySQLGreeting("seed", 1)
	wantVersion, _ := mysqlProfile("seed")
	if len(g) < 4 {
		t.Fatal("greeting too short")
	}
	plen := int(g[0]) | int(g[1])<<8 | int(g[2])<<16
	if plen != len(g)-4 {
		t.Fatalf("length header %d != payload %d", plen, len(g)-4)
	}
	if g[3] != 0 {
		t.Fatalf("greeting sequence must be 0, got %d", g[3])
	}
	if g[4] != 0x0a {
		t.Fatalf("protocol version must be 10, got %d", g[4])
	}
	// version string starts at g[5], NUL-terminated
	end := 5
	for end < len(g) && g[end] != 0x00 {
		end++
	}
	if string(g[5:end]) != wantVersion {
		t.Fatalf("version = %q, want %q", g[5:end], wantVersion)
	}
	// capability lower is 2 bytes after: version NUL + 4 tid + 8 salt + 1 filler
	capLowOff := end + 1 + 4 + 8 + 1
	capLow := binary.LittleEndian.Uint16(g[capLowOff : capLowOff+2])
	if uint32(capLow)&mysqlClientSSL == 0 {
		t.Fatalf("greeting must advertise CLIENT_SSL, caps lower = %#x", capLow)
	}
}

// TestDBMatchesLiveServers pins PostgreSQL 14 and MySQL 8.0 (Ubuntu 22.04)
// answers to odd first packets.
func TestDBMatchesLiveServers(t *testing.T) {
	pg := func(in []byte) []byte {
		a, b := net.Pipe()
		go func() { _ = serverPostgresPrologue(a); a.Close() }()
		go func() { _, _ = b.Write(in) }()
		_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
		out, _ := io.ReadAll(b)
		b.Close()
		return out
	}
	startup := func(proto uint32) []byte {
		st := []byte("user\x00postgres\x00database\x00postgres\x00\x00")
		m := binary.BigEndian.AppendUint32(nil, uint32(len(st)+8))
		m = binary.BigEndian.AppendUint32(m, proto)
		return append(m, st...)
	}
	if got := pg(startup(2 << 16)); string(got) != "EFATAL:  unsupported frontend protocol 2.0: server supports 3.0 to 3.0\n\x00" {
		t.Fatalf("2.0: %q", got)
	}
	if got := pg(startup(9<<16 | 9)); !bytes.Contains(got, []byte("Munsupported frontend protocol 9.9: server supports 3.0 to 3.0\x00Fpostmaster.c\x00L2165\x00")) {
		t.Fatalf("9.9: %q", got)
	}
	got := pg(startup(3<<16 | 9999))
	if !bytes.HasPrefix(got, []byte("v\x00\x00\x00\x0c\x00\x03\x00\x00\x00\x00\x00\x00E")) || !bytes.Contains(got, []byte("no pg_hba.conf entry")) || !bytes.Contains(got, []byte("Fauth.c\x00L553\x00")) {
		t.Fatalf("3.9999: %q", got)
	}
	if got := pg([]byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x30}); !bytes.HasPrefix(got, []byte("G")) {
		t.Fatalf("GSSENC: %q", got)
	}

	my := func(in []byte, wait time.Duration) []byte {
		a, b := net.Pipe()
		go func() { _ = serverMySQLPrologue(a, "seed", 1); a.Close() }()
		_ = b.SetReadDeadline(time.Now().Add(wait))
		var hdr [4]byte
		if _, err := io.ReadFull(b, hdr[:]); err != nil { // greeting
			t.Fatal(err)
		}
		if _, err := io.ReadFull(b, make([]byte, int(hdr[0])|int(hdr[1])<<8)); err != nil {
			t.Fatal(err)
		}
		if in != nil {
			go func() { _, _ = b.Write(in) }()
		}
		out, _ := io.ReadAll(b)
		b.Close()
		return out
	}
	if got := my([]byte("\x47\x45\x54\x20/ HTTP/1.0\r\n\r\n"), 3*time.Second); !bytes.Contains(got, []byte("\xff\x84\x04#08S01Got packets out of order")) {
		t.Fatalf("garbage: %q", got)
	}
	if testing.Short() {
		return
	}
	if got := my(nil, 15*time.Second); !bytes.Contains(got, []byte("\xff\x87\x04#08S01Got timeout reading communication packets")) {
		t.Fatalf("silent: %q", got)
	}
}
