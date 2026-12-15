package mimic

import (
	"bytes"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// apacheExchange serves one connection of the Apache decoy, sends req and
// returns what came back within wait, and whether the server closed.
func apacheExchange(t *testing.T, req string, wait time.Duration) (string, bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	site := NewDecoyProfile("apache-real").site("apache")
	go func() {
		c, err := ln.Accept()
		if err == nil {
			serveApache(c, site)
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	var out bytes.Buffer
	_, err = io.Copy(&out, c)
	closed := err == nil // EOF: the server closed
	return out.String(), closed
}

// TestApacheMatchesLiveApache pins the answers of a live Apache 2.4.52 on
// Ubuntu 22.04 to the same requests.
func TestApacheMatchesLiveApache(t *testing.T) {
	site := NewDecoyProfile("apache-real").site("apache")
	etag := site.etag
	cases := []struct {
		name, req string
		want      []string // substrings, in order
		not       []string
		closed    bool
	}{
		{"If-None-Match", "GET / HTTP/1.1\r\nHost: web01\r\nIf-None-Match: " + etag + "\r\n\r\n",
			[]string{"HTTP/1.1 304 Not Modified\r\n", "Last-Modified: ", "ETag: " + etag + "\r\nAccept-Ranges: bytes\r\n\r\n"},
			[]string{"Content-Length", "Content-Type", "Connection"}, false},
		{"If-Modified-Since", "GET / HTTP/1.1\r\nHost: web01\r\nIf-Modified-Since: " + site.lastModified + "\r\n\r\n",
			[]string{"HTTP/1.1 304 Not Modified\r\n"}, nil, false},
		{"Range", "GET / HTTP/1.1\r\nHost: web01\r\nRange: bytes=0-99\r\n\r\n",
			[]string{"HTTP/1.1 206 Partial Content\r\n", "Accept-Ranges: bytes\r\nContent-Length: 100\r\nVary: Accept-Encoding\r\nContent-Range: bytes 0-99/", "Content-Type: text/html\r\n\r\n<!DOCTYPE"},
			nil, false},
		{"plain GET has no keep-alive headers", "GET / HTTP/1.1\r\nHost: web01\r\n\r\n",
			[]string{"HTTP/1.1 200 OK\r\n", "Vary: Accept-Encoding\r\nContent-Type: text/html\r\n\r\n"}, []string{"Keep-Alive", "Connection"}, false},
		{"Expect 100", "POST / HTTP/1.1\r\nHost: web01\r\nExpect: 100-continue\r\nContent-Length: 3\r\n\r\n",
			[]string{"HTTP/1.1 100 Continue\r\n\r\n"}, []string{"200 OK"}, false},
		{"501", "BLAH / HTTP/1.1\r\nHost: web01\r\n\r\n",
			[]string{"HTTP/1.1 501 Not Implemented\r\n", "Allow: GET,POST,OPTIONS,HEAD\r\nContent-Length: ", "Connection: close\r\n"}, nil, true},
		{"OPTIONS *", "OPTIONS * HTTP/1.1\r\nHost: web01\r\n\r\n",
			[]string{"HTTP/1.1 200 OK\r\n", "Content-Length: 0\r\n\r\n"}, []string{"Allow", "Content-Type"}, false},
		{"double slash", "GET // HTTP/1.1\r\nHost: web01\r\n\r\n", []string{"HTTP/1.1 200 OK\r\n"}, nil, false},
		{"dot dot", "GET /../etc HTTP/1.1\r\nHost: web01\r\n\r\n",
			[]string{"HTTP/1.1 400 Bad Request\r\n", "Server at web01 Port "}, nil, true},
		{"icons", "GET /icons/ HTTP/1.1\r\nHost: web01\r\n\r\n", []string{"HTTP/1.1 403 Forbidden\r\n"}, nil, false},
		{"URI 9000", "GET /" + strings.Repeat("a", 9000) + " HTTP/1.1\r\nHost: web01\r\n\r\n",
			[]string{"HTTP/1.1 414 Request-URI Too Long\r\n", "Connection: close\r\n", "The requested URL's length exceeds the capacity\nlimit for this server.<br />\n</p>", "Server at 127.0.0.1 Port"}, nil, true},
		{"header 9000", "GET / HTTP/1.1\r\nHost: web01\r\nX-A: " + strings.Repeat("a", 9000) + "\r\n\r\n",
			[]string{"HTTP/1.1 400 Bad Request\r\n", "Size of a request header field exceeds server limit.</p>"}, nil, true},
		{"no Host names the local address", "GET / HTTP/1.1\r\n\r\n",
			[]string{"HTTP/1.1 400 Bad Request\r\n", "Server at 127.0.0.1 Port "}, nil, true},
		{"HTTP/0.9", "GET /\r\n", nil, []string{"HTTP"}, true},
		{"garbage line", "\x01\x02\x03 garbage\r\n\r\n", []string{"HTTP/1.1 400 Bad Request\r\n", "Server at 127.0.0.1 Port "}, nil, true},
		{"asked keep-alive", "GET /x HTTP/1.1\r\nHost: web01\r\nConnection: keep-alive\r\n\r\n",
			[]string{"HTTP/1.1 404 Not Found\r\n", "Keep-Alive: timeout=5, max=100\r\nConnection: Keep-Alive\r\nContent-Type"}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, closed := apacheExchange(t, c.req, 1500*time.Millisecond)
			rest := got
			for _, w := range c.want {
				i := strings.Index(rest, w)
				if i < 0 {
					t.Fatalf("missing %q in %q", w, got)
				}
				rest = rest[i+len(w):]
			}
			for _, n := range c.not {
				if strings.Contains(got, n) {
					t.Fatalf("unexpected %q in %q", n, got)
				}
			}
			if closed != c.closed {
				t.Fatalf("closed = %v, want %v: %q", closed, c.closed, got)
			}
		})
	}
}

// TestApacheGarbageWithoutLineIsDropped: bytes that never form a request line
// get no answer (Apache closes at its header timeout without a 400 or 408).
func TestApacheGarbageWithoutLineIsDropped(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	site := NewDecoyProfile("x").site("apache")
	c1, c2 := net.Pipe()
	done := make(chan struct{})
	go func() { serveApache(c1, site); close(done) }()
	go func() { _, _ = c2.Write([]byte("\x01\x02\x03 random bytes, no line end")) }()
	_ = c2.SetReadDeadline(time.Now().Add(30 * time.Second))
	b, _ := io.ReadAll(c2)
	<-done
	if len(b) != 0 {
		t.Fatalf("garbage was answered: %q", b)
	}
}

func TestApacheGzipOSByte(t *testing.T) {
	got, _ := apacheExchange(t, "GET / HTTP/1.1\r\nHost: web01\r\nAccept-Encoding: gzip\r\nConnection: close\r\n\r\n", 2*time.Second)
	i := strings.Index(got, "\r\n\r\n")
	if i < 0 || len(got) < i+14 || got[i+4] != 0x1f || got[i+4+9] != 3 {
		t.Fatalf("gzip header not zlib/Unix: %q", got[i:min(len(got), i+20)])
	}
}
