package mimic

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// mailDialogue runs a decoy on one end of a pipe, writes input and returns all
// it answered until it closed (or wait passed).
func mailDialogue(t *testing.T, run func(net.Conn), input string, wait time.Duration) string {
	t.Helper()
	a, b := net.Pipe()
	go func() { run(a); a.Close() }()
	go func() { _, _ = io.WriteString(b, input) }()
	_ = b.SetReadDeadline(time.Now().Add(wait))
	out, _ := io.ReadAll(b)
	b.Close()
	return string(out)
}

func wantInOrder(t *testing.T, got string, want ...string) {
	t.Helper()
	rest := got
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Fatalf("missing %q in %q", w, got)
		}
		rest = rest[i+len(w):]
	}
}

// TestSMTPMatchesLivePostfix pins Postfix 3.6 (Ubuntu 22.04, submission with
// TLS required) answers.
func TestSMTPMatchesLivePostfix(t *testing.T) {
	smtp := func(c net.Conn) { runSMTP(c, "mail.example.org", false, true) }
	got := mailDialogue(t, smtp, "EHLO p\r\nRSET\r\nVRFY root\r\nEXPN root\r\nehlo\r\nGET / HTTP/1.1\r\nNOOP\r\n", 3*time.Second)
	wantInOrder(t, got,
		"220 mail.example.org ESMTP Postfix",
		"250-SIZE 10240000\r\n250-VRFY\r\n250-ETRN\r\n250-STARTTLS\r\n",
		"530 5.7.0 Must issue a STARTTLS command first\r\n", // RSET
		"530 5.7.0 Must issue a STARTTLS command first\r\n", // VRFY
		"502 5.5.2 Error: command not recognized\r\n",       // EXPN
		"501 Syntax: EHLO hostname\r\n",
		"221 2.7.0 Error: I can break rules, too. Goodbye.\r\n")
	if strings.Contains(got, "250 2.0.0 Ok") {
		t.Fatal("the session went on after an HTTP request")
	}
	// One reply for a line longer than line_length_limit; bad UTF-8.
	got = mailDialogue(t, smtp, strings.Repeat("X", 5000)+"\r\n\xff\xfe\r\nNOOP\r\n", 2*time.Second)
	if strings.Count(got, "502 ") != 1 || !strings.Contains(got, "500 5.5.2 Error: bad UTF-8 syntax\r\n250 2.0.0 Ok") {
		t.Fatalf("long line / UTF-8: %q", got)
	}
	// After 10 errors every reply waits a second.
	start := time.Now()
	got = mailDialogue(t, smtp, strings.Repeat("FOO\r\n", 11)+"NOOP\r\n", 5*time.Second)
	if !strings.HasSuffix(got, "250 2.0.0 Ok\r\n") || time.Since(start) < 2*time.Second {
		t.Fatalf("error sleep missing (%v): %q", time.Since(start), got)
	}
	// Inside TLS: AUTH PLAIN only; AUTH during a MAIL transaction.
	got = mailDialogue(t, func(c net.Conn) { runSMTP(c, "m", true, false) },
		"EHLO p\r\nMAIL FROM:<a@b.c>\r\nAUTH PLAIN AGEAYg==\r\nQUIT\r\n", 3*time.Second)
	wantInOrder(t, got, "250-AUTH PLAIN\r\n", "250 2.1.0 Ok\r\n", "503 5.5.1 Error: MAIL transaction in progress\r\n", "221 2.0.0 Bye")
}

// TestIMAPMatchesLiveDovecot pins Dovecot 2.3 (Ubuntu 22.04) imap-login.
func TestIMAPMatchesLiveDovecot(t *testing.T) {
	imap := func(c net.Conn) { runIMAP(c, false, true) }
	got := mailDialogue(t, imap, "a4 LOGIN user pass\r\na5 AUTHENTICATE PLAIN\r\n*\r\na6 SELECT INBOX\r\na7 FOO\r\na8 NOOP\r\n", 3*time.Second)
	wantInOrder(t, got,
		"* BAD [ALERT] Plaintext authentication not allowed without SSL/TLS, but your client did it anyway. If anyone was listening, the password was exposed.\r\n",
		"a4 NO [PRIVACYREQUIRED] Plaintext authentication disallowed on non-secure (SSL/TLS) connections.\r\n",
		"a5 NO [PRIVACYREQUIRED] Plaintext authentication disabled.\r\n",
		"* BAD Error in IMAP command received by server.\r\n",
		"a6 BAD Error in IMAP command received by server.\r\n",
		"* BYE Too many invalid IMAP commands.\r\n")
	if strings.Contains(got, "a7 BAD") || strings.Contains(got, "a8") {
		t.Fatalf("third bad command answered: %q", got)
	}
	// Literals get "+ OK"; a too long line ends the session.
	got = mailDialogue(t, imap, "a LOGIN {4}\r\nuser {4}\r\npass\r\n", 3*time.Second)
	wantInOrder(t, got, "+ OK\r\n", "+ OK\r\n", "a NO [PRIVACYREQUIRED]")
	got = mailDialogue(t, imap, "a "+strings.Repeat("X", 70000)+"\r\n", 3*time.Second)
	if !strings.HasSuffix(got, "* BYE Input buffer full, aborting\r\n") || strings.Contains(got, "XXXX") {
		t.Fatalf("long line: %q", got[:min(len(got), 300)])
	}
}
