package mimic

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// serveOnce runs a raw net.Conn decoy against an in-memory pipe and returns the
// full response bytes.
func serveOnce(t *testing.T, serve func(net.Conn)) []byte {
	t.Helper()
	c, s := net.Pipe()
	go func() {
		defer s.Close()
		serve(s)
	}()
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	if _, err := c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(c)
	return got
}

func TestServeWebDecoy(t *testing.T) {
	got := serveOnce(t, ServeWebDecoy)
	for _, want := range []string{
		"HTTP/1.1 200 OK", "Server: Apache/2.4.", "It works", "Apache2 Ubuntu Default Page",
		"ETag: \"", "Last-Modified: ", "Accept-Ranges: bytes", "GMT",
	} {
		if !bytes.Contains(got, []byte(want)) {
			t.Fatalf("apache decoy missing %q in: %q", want, got)
		}
	}
	// HTTP dates must end in GMT, never "UTC" (a real tell).
	if bytes.Contains(got, []byte(" UTC\r\n")) {
		t.Fatalf("decoy leaked a UTC date (should be GMT): %q", got)
	}
}

// TestServeDirectAdminWeb verifies the DirectAdmin web-port default: the exact
// 47-byte body, the Apache/2 signature, and a real static-file header set.
func TestServeDirectAdminWeb(t *testing.T) {
	p := NewDecoyProfile("some-token")
	got := serveOnce(t, p.ServeDirectAdminWeb)
	for _, want := range []string{
		"HTTP/1.1 200 OK", "Server: Apache/2\r\n", "Vary: User-Agent", "Accept-Ranges: bytes",
		"ETag: \"2f-", "Last-Modified: ", "Content-Length: 47",
		"<html>webserver is functioning normally</html>",
	} {
		if !bytes.Contains(got, []byte(want)) {
			t.Fatalf("DA web decoy missing %q in: %q", want, got)
		}
	}
}

// TestWebDecoyFor maps persona styles to the right site.
func TestWebDecoyFor(t *testing.T) {
	p := NewDecoyProfile("tok")
	if got := serveOnce(t, p.WebDecoyFor("directadmin")); !bytes.Contains(got, []byte(daWebDefault)) {
		t.Fatalf("directadmin style should serve the DirectAdmin web default: %q", got)
	}
	for _, style := range []string{"apache", ""} {
		if got := serveOnce(t, p.WebDecoyFor(style)); !bytes.Contains(got, []byte("It works")) {
			t.Fatalf("style %q should serve the Apache default page: %q", style, got)
		}
	}
}

// TestDecoyProfileDeterministicAndUnique: same token -> identical profile (stable per
// server); different tokens -> different aggregate identity (no fleet-wide signature);
// values stay realistic.
func TestDecoyProfileDeterministicAndUnique(t *testing.T) {
	a1 := NewDecoyProfile("token-A")
	a2 := NewDecoyProfile("token-A")
	if a1 != a2 {
		t.Fatalf("same token must yield the same profile: %+v vs %+v", a1, a2)
	}

	// Across several tokens, the (server, lastModified, etag) tuples must not collapse
	// to one value.
	seen := map[DecoyProfile]int{}
	for _, tok := range []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"} {
		seen[NewDecoyProfile(tok)]++
	}
	if len(seen) < 5 {
		t.Fatalf("profiles not diverse enough across tokens: only %d distinct of 8", len(seen))
	}

	// Realism: the Server string is the host's Apache (or, off a known
	// distribution, a genuine Apache-on-Ubuntu version); the Last-Modified is a
	// valid HTTP-date ending in GMT.
	p := NewDecoyProfile("realism")
	ok := p.apacheServer == hostInfo().apacheServer()
	for _, v := range apacheVersions {
		if p.apacheServer == v {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("apacheServer %q is not a known realistic version", p.apacheServer)
	}
	if _, err := time.Parse(http.TimeFormat, p.lastModified); err != nil {
		t.Fatalf("lastModified %q is not a valid HTTP date: %v", p.lastModified, err)
	}
}

// TestHTTPPortHandler (D12/L3): the :80 site is the same Apache responder, with a
// certbot-style 301 when a domain is set and HTTP-01 answers for ACME.
func TestHTTPPortHandler(t *testing.T) {
	p := NewDecoyProfile("tok").WithHost("example.org")
	acme := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Path[len("/.well-known/acme-challenge/"):]
		if tok != "abc" {
			http.Error(w, "acme/autocert: certificate cache miss", http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, "token-"+tok)
	})
	req := func(serve func(net.Conn), raw string) string {
		c, s := net.Pipe()
		go func() { defer s.Close(); serve(s) }()
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		_, _ = c.Write([]byte(raw))
		got, _ := io.ReadAll(c)
		return string(got)
	}
	redir := p.HTTPPortHandler("apache", "example.org", acme)
	got := req(redir, "GET /a?b=1 HTTP/1.1\r\nHost: example.org\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(got, "HTTP/1.1 301 Moved Permanently\r\n") || !strings.Contains(got, "\r\nLocation: https://example.org/a?b=1\r\n") ||
		!strings.Contains(got, "Server: Apache/2.4.") {
		t.Fatalf("redirect: %q", got)
	}
	got = req(redir, "GET /.well-known/acme-challenge/abc HTTP/1.1\r\nHost: example.org\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(got, "HTTP/1.1 200 OK\r\n") || !strings.HasSuffix(got, "token-abc") {
		t.Fatalf("acme: %q", got)
	}
	got = req(redir, "GET /.well-known/acme-challenge/unknown HTTP/1.1\r\nHost: example.org\r\nConnection: close\r\n\r\n")
	if !strings.HasPrefix(got, "HTTP/1.1 404 Not Found\r\n") || strings.Contains(got, "autocert") || !strings.Contains(got, "<address>") {
		t.Fatalf("unknown acme token must get Apache's 404: %q", got)
	}
	site := p.HTTPPortHandler("apache", "", nil)
	if got := req(site, "GET /missing HTTP/1.1\r\nHost: 192.0.2.1\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 404 Not Found\r\n") ||
		!strings.Contains(got, "<address>"+p.apacheServer+" Server at 192.0.2.1 Port") {
		t.Fatalf("404: %q", got)
	}
	if got := req(site, "\x16\x03\x01\x00\x10garbage\r\n\r\n"); !strings.HasPrefix(got, "HTTP/1.1 400 Bad Request\r\n") || !strings.Contains(got, "Connection: close") {
		t.Fatalf("garbage: %q", got)
	}
	// gzip for a gzip client, with Apache's -gzip ETag suffix.
	if got := req(site, "GET / HTTP/1.1\r\nHost: h\r\nAccept-Encoding: gzip, deflate\r\nConnection: close\r\n\r\n"); !strings.Contains(got, "Content-Encoding: gzip") || !strings.Contains(got, `-gzip"`) {
		t.Fatalf("gzip: %q", got[:200])
	}
}

// TestETagIsApacheMTime: the ETag's second half is the Last-Modified moment in
// microseconds (hex), as Apache's default FileETag MTime Size produces.
func TestETagIsApacheMTime(t *testing.T) {
	p := NewDecoyProfile("some-token")
	lm, err := http.ParseTime(p.lastModified)
	if err != nil {
		t.Fatal(err)
	}
	us, err := strconv.ParseInt(p.etagSuffix, 16, 64)
	if err != nil {
		t.Fatal(err)
	}
	if d := us - lm.UnixMicro(); d < 0 || d >= 1000000 {
		t.Fatalf("etag mtime %d is not within the Last-Modified second %d", us, lm.UnixMicro())
	}
}
