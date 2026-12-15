package egress

// Active-prober regression suite: an unauthenticated peer plays scanner against
// every mimic family, the way the live prober does, and each answer must be the
// mimicked protocol's own. The core rule (audit D1/L2/L4): a mail or database port
// never answers with HTTP, and a TLS port never writes plaintext after a failed
// handshake.

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

const proberToken = "0123456789abcdef0123456789abcdef"

// proberListener starts one listener of type ty and returns its address.
func proberListener(t *testing.T, ty string) string {
	t.Helper()
	port := freeLoopbackPort(t)
	cfg := &config.AppConfig{Role: "foreign", AuthToken: proberToken, DecoyStyle: "apache", DecoyPort: 1}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	go startMimicListener(cfg, config.MimicListener{Type: ty, Port: port}, securestream.NewReplayFilter(0), certMgr)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	waitListening(t, addr)
	return addr
}

// exchange dials addr, sends payload (if any) and returns everything received
// within wait (or until the server closes).
func exchange(t *testing.T, addr string, payload []byte, wait time.Duration) []byte {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(payload) > 0 {
		if _, err := c.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	got, _ := io.ReadAll(c)
	return got
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	b[0] = 0x8f // never a TLS record type, never ASCII
	return b
}

// badHello is a TLS record header announcing a ClientHello whose body is broken.
var badHello = []byte{0x16, 0x03, 0x01, 0x00, 0x0a, 0x01, 0x00, 0x00, 0x06, 0x03, 0x03, 0, 0, 0, 0}

const plainGET = "GET / HTTP/1.1\r\nHost: probe.example\r\nUser-Agent: curl/8\r\n\r\n"

func noHTTP(t *testing.T, what string, got []byte) {
	t.Helper()
	if bytes.Contains(got, []byte("HTTP/")) {
		t.Fatalf("%s: a non-web port answered with HTTP: %q", what, got)
	}
}

// onlyAlert checks a failed TLS handshake got at most a TLS alert, nothing after.
func onlyAlert(t *testing.T, what string, got []byte) {
	t.Helper()
	if len(got) == 0 {
		return
	}
	if got[0] != 0x15 || len(got) != 7 {
		t.Fatalf("%s: expected a lone TLS alert or a close, got %q", what, got)
	}
}

func TestProberImplicitTLSPorts(t *testing.T) {
	for _, ty := range []string{"tls", "https-alt", "smtps", "imaps", "grafana", "cpanel", "directadmin"} {
		t.Run(ty, func(t *testing.T) {
			addr := proberListener(t, ty)
			onlyAlert(t, "garbage", exchange(t, addr, randomBytes(64), 2*time.Second))
			onlyAlert(t, "bad ClientHello", exchange(t, addr, badHello, 2*time.Second))
			onlyAlert(t, "ssh banner", exchange(t, addr, []byte("SSH-2.0-OpenSSH_9.6\r\n"), 2*time.Second))

			got := exchange(t, addr, []byte(plainGET), 2*time.Second)
			switch ty {
			case "tls", "https-alt":
				if !bytes.HasPrefix(got, []byte("HTTP/1.1 400 Bad Request\r\n")) || !bytes.Contains(got, []byte("speaking plain HTTP to an SSL-enabled server port")) ||
					!bytes.Contains(got, []byte("Server: Apache/2.4.")) || !bytes.Contains(got, []byte("Connection: close")) {
					t.Fatalf("plain HTTP on a web TLS port must get Apache's 400: %q", got)
				}
			case "grafana":
				if string(got) != "HTTP/1.0 400 Bad Request\r\n\r\nClient sent an HTTP request to an HTTPS server.\n" {
					t.Fatalf("plain HTTP on a Go server's TLS port must get Go's 400: %q", got)
				}
			default:
				if len(got) != 0 {
					t.Fatalf("plain HTTP on %s must be closed silently, got %q", ty, got)
				}
			}
		})
	}
}

// tlsProbe completes a real TLS handshake as a scanner and sends payload.
func tlsProbe(t *testing.T, addr string, payload []byte, wait time.Duration) []byte {
	t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(payload) > 0 {
		if _, err := c.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.SetReadDeadline(time.Now().Add(wait))
	var got []byte
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			return got
		}
	}
}

func TestProberWebDecoyIsApache(t *testing.T) {
	addr := proberListener(t, "tls")
	cases := []struct{ req, status string }{
		{"GET / HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n", "HTTP/1.1 200 OK"},
		{"GET /nonexistent HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n", "HTTP/1.1 404 Not Found"},
		{"BLAH / HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n", "HTTP/1.1 501 Not Implemented"},
		{"PUT / HTTP/1.1\r\nHost: h\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", "HTTP/1.1 405 Method Not Allowed"},
		{"GET /.htaccess HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n", "HTTP/1.1 403 Forbidden"},
		{"OPTIONS * HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n", "HTTP/1.1 200 OK"},
		{"GET / HTTP/1.1\r\nConnection: close\r\n\r\n", "HTTP/1.1 400 Bad Request"},
		{"HEDIOTLS" + strings.Repeat("\x01", 48) + "\r\n\r\n", "HTTP/1.1 400 Bad Request"}, // wrong token
	}
	for _, c := range cases {
		got := tlsProbe(t, addr, []byte(c.req), 3*time.Second)
		if !bytes.HasPrefix(got, []byte(c.status+"\r\n")) {
			t.Fatalf("%q: want %s, got %q", c.req, c.status, got)
		}
		if !bytes.Contains(got, []byte("\r\nServer: Apache/2.4.")) {
			t.Fatalf("%q: missing the Apache Server header: %q", c.req, got)
		}
	}
	// A wrong token without a line end waits like Apache does for the rest of a
	// request line: nothing within a few seconds, the connection still open.
	if got := tlsProbe(t, addr, []byte("HEDIOTLS"+strings.Repeat("\x01", 48)), 2*time.Second); len(got) != 0 {
		t.Fatalf("an unterminated request line must not be answered at once: %q", got)
	}
	// HEAD carries the headers of GET but no body.
	got := tlsProbe(t, addr, []byte("HEAD / HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n"), 3*time.Second)
	if !bytes.HasPrefix(got, []byte("HTTP/1.1 200 OK\r\n")) || !bytes.HasSuffix(got, []byte("\r\n\r\n")) {
		t.Fatalf("HEAD must have no body: %q", got)
	}
	// Keep-alive: two requests on one connection. Apache announces Keep-Alive
	// only to a client that asked for it.
	got = tlsProbe(t, addr, []byte("GET /a HTTP/1.1\r\nHost: h\r\n\r\nGET / HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n"), 3*time.Second)
	if bytes.Count(got, []byte("HTTP/1.1 ")) != 2 || bytes.Contains(got, []byte("Keep-Alive")) {
		t.Fatalf("keep-alive not served like Apache: %q", got)
	}
	got = tlsProbe(t, addr, []byte("GET /a HTTP/1.1\r\nHost: h\r\nConnection: keep-alive\r\n\r\nGET / HTTP/1.1\r\nHost: h\r\nConnection: close\r\n\r\n"), 3*time.Second)
	if bytes.Count(got, []byte("HTTP/1.1 ")) != 2 || !bytes.Contains(got, []byte("Keep-Alive: timeout=5, max=100\r\nConnection: Keep-Alive")) {
		t.Fatalf("asked keep-alive not announced like Apache: %q", got)
	}
}

// silentGreeting dials addr with TLS, stays silent and returns the first bytes
// and how long after the handshake they came.
func silentGreeting(t *testing.T, addr string) ([]byte, time.Duration) {
	t.Helper()
	c, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	start := time.Now()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 256)
	n, _ := c.Read(buf)
	return buf[:n], time.Since(start)
}

func TestProberMailImplicitTLSGreets(t *testing.T) {
	// No older hubs left: Postfix and Dovecot greet at once, as the real ones do.
	compat = mimic.NewCompat("off", "")
	t.Cleanup(func() { compat = nil })
	for ty, greet := range map[string]string{"smtps": "220 ", "imaps": "* OK [CAPABILITY "} {
		t.Run(ty, func(t *testing.T) {
			addr := proberListener(t, ty)
			got, d := silentGreeting(t, addr)
			if !bytes.HasPrefix(got, []byte(greet)) {
				t.Fatalf("silent client: want the %s greeting, got %q", ty, got)
			}
			if d > 300*time.Millisecond {
				t.Fatalf("greeting took %v", d)
			}
			// Any other first record: greeting, then the protocol's own reply.
			for _, p := range []string{plainGET, "HEDIOTLS" + strings.Repeat("\x02", 48)} {
				got := tlsProbe(t, addr, []byte(p), 2500*time.Millisecond)
				noHTTP(t, ty+" "+p[:8], got)
				if !bytes.HasPrefix(got, []byte(greet)) {
					t.Fatalf("%s: want the greeting first, got %q", ty, got)
				}
			}
		})
	}
}

func TestProberSMTPDialogue(t *testing.T) {
	addr := proberListener(t, "smtp")
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	read := func() string {
		var out []string
		for {
			l, err := readLine(c)
			if err != nil {
				t.Fatalf("read: %v (so far %q)", err, out)
			}
			out = append(out, l)
			if len(l) < 4 || l[3] != '-' {
				return strings.Join(out, "|")
			}
		}
	}
	if g := read(); !strings.HasPrefix(g, "220 ") || !strings.Contains(g, "ESMTP Postfix") {
		t.Fatalf("greeting %q", g)
	}
	for _, step := range []struct{ cmd, want string }{
		{"EHLO probe.example.org", "250-STARTTLS"},
		{"MAIL FROM:<a@example.org>", "530 5.7.0 Must issue a STARTTLS command first"},
		{"NOOP", "250 2.0.0 Ok"},
		{"HELP", "502 5.5.2 Error: command not recognized"},
		{"QUIT", "221 2.0.0 Bye"},
	} {
		if _, err := c.Write([]byte(step.cmd + "\r\n")); err != nil {
			t.Fatal(err)
		}
		if got := read(); !strings.Contains(got, step.want) {
			t.Fatalf("%s: got %q, want %q", step.cmd, got, step.want)
		}
	}
	if n, _ := c.Read(make([]byte, 1)); n != 0 {
		t.Fatal("the server must close after QUIT")
	}
	// Garbage before STARTTLS is answered as SMTP, never HTTP.
	noHTTP(t, "smtp garbage", exchange(t, addr, append(randomBytes(64), '\r', '\n'), 1500*time.Millisecond))
	noHTTP(t, "smtp plain http", exchange(t, addr, []byte(plainGET), 1500*time.Millisecond))
}

func readLine(c net.Conn) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for {
		if _, err := c.Read(one); err != nil {
			return string(b), err
		}
		if one[0] == '\n' {
			return strings.TrimRight(string(b), "\r"), nil
		}
		b = append(b, one[0])
	}
}

func TestProberIMAPDialogue(t *testing.T) {
	addr := proberListener(t, "imap")
	got := string(exchange(t, addr, []byte("a1 CAPABILITY\r\na2 LOGIN x y\r\na3 FOO\r\na4 LOGOUT\r\n"), 2*time.Second))
	for _, want := range []string{
		"* OK [CAPABILITY IMAP4rev1", "Dovecot (Ubuntu) ready.",
		"a1 OK Pre-login capabilities listed",
		"a2 NO [PRIVACYREQUIRED] Plaintext authentication disallowed",
		"a3 BAD Error in IMAP command FOO: Unknown command.",
		"* BYE Logging out", "a4 OK Logout completed.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	noHTTP(t, "imap garbage", exchange(t, addr, randomBytes(64), 1500*time.Millisecond))
}

// After STARTTLS, a non-tunnel peer is answered in the same protocol inside TLS.
func TestProberSTARTTLSInsideTLS(t *testing.T) {
	addr := proberListener(t, "smtp")
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	for _, l := range []string{"", "EHLO x", "STARTTLS"} {
		if l != "" {
			_, _ = c.Write([]byte(l + "\r\n"))
		}
		for {
			s, err := readLine(c)
			if err != nil {
				t.Fatal(err)
			}
			if len(s) < 4 || s[3] != '-' {
				break
			}
		}
	}
	tc := tls.Client(c, &tls.Config{InsecureSkipVerify: true})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	_, _ = tc.Write([]byte("HEDIOTLS" + strings.Repeat("\x03", 48) + "\r\nEHLO y\r\nQUIT\r\n"))
	got, _ := io.ReadAll(tc)
	noHTTP(t, "smtp in TLS", got)
	if !bytes.Contains(got, []byte("250-AUTH PLAIN LOGIN")) || !bytes.Contains(got, []byte("221 2.0.0 Bye")) {
		t.Fatalf("SMTP inside TLS: %q", got)
	}
}

func TestProberPostgres(t *testing.T) {
	addr := proberListener(t, "postgres")
	// Garbage: closed silently ("invalid length of startup packet").
	if got := exchange(t, addr, randomBytes(64), 1500*time.Millisecond); len(got) != 0 {
		t.Fatalf("garbage must be closed silently, got %q", got)
	}
	noHTTP(t, "postgres plain http", exchange(t, addr, []byte(plainGET), 1500*time.Millisecond))
	// A cleartext login: FATAL 28000 no pg_hba.conf entry ... no encryption.
	params := "user\x00probe\x00database\x00db\x00\x00"
	msg := make([]byte, 8)
	binary.BigEndian.PutUint32(msg[0:4], uint32(8+len(params)))
	binary.BigEndian.PutUint32(msg[4:8], 196608)
	got := exchange(t, addr, append(msg, params...), 1500*time.Millisecond)
	if len(got) == 0 || got[0] != 'E' || !bytes.Contains(got, []byte("C28000\x00")) || !bytes.Contains(got, []byte("no pg_hba.conf entry")) {
		t.Fatalf("cleartext startup: %q", got)
	}
}

func TestProberMySQL(t *testing.T) {
	addr := proberListener(t, "mysql")
	got := exchange(t, addr, []byte{0x05, 0x00, 0x00, 0x01, 1, 2, 3, 4, 5}, 1500*time.Millisecond)
	if len(got) < 5 || got[4] != 0x0a || !bytes.Contains(got, []byte("caching_sha2_password\x00")) {
		t.Fatalf("greeting: %q", got)
	}
	if !bytes.Contains(got, []byte{0xff, 0x13, 0x04, '#', '0', '8', 'S', '0', '1'}) || !bytes.Contains(got, []byte("Bad handshake")) {
		t.Fatalf("a malformed handshake must get ERR 1043: %q", got)
	}
	noHTTP(t, "mysql plain http", exchange(t, addr, []byte(plainGET), 1500*time.Millisecond))
}

// The web decoy and mimic flavors must keep accepting the real tunnel client.
func TestProberTypesStillAuthenticate(t *testing.T) {
	for _, ty := range []string{"tls", "smtps", "imaps", "smtp", "imap", "postgres", "mysql", "grafana"} {
		t.Run(ty, func(t *testing.T) {
			addr := proberListener(t, ty)
			c, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var cli mimic.ClientMimic = &mimic.TLSClient{Token: proberToken, ServerName: "example"}
			switch ty {
			case "smtp", "imap", "postgres", "mysql":
				cli = &mimic.StartTLSClient{Proto: ty, TLS: &mimic.TLSClient{Token: proberToken, ServerName: "example"}}
			}
			if _, err := cli.Dial(c); err != nil {
				t.Fatalf("tunnel client rejected: %v", err)
			}
		})
	}
}

// TestMailGreetingDuringLegacyGrace: while hubs of v0.11 or older may dial, a
// silent client is greeted after the grace (3-8 s), never later.
func TestMailGreetingDuringLegacyGrace(t *testing.T) {
	compat = mimic.NewCompat("on", "")
	t.Cleanup(func() { compat = nil })
	addr := proberListener(t, "imaps")
	got, d := silentGreeting(t, addr)
	if !bytes.HasPrefix(got, []byte("* OK ")) || d < 3*time.Second || d > 4500*time.Millisecond {
		t.Fatalf("greeting %q after %v", got, d)
	}
}
