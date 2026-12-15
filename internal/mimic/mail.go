package mimic

import (
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Mail-server dialogues for the smtp/smtps and imap/imaps mimics. An
// unauthenticated peer gets what a stock Ubuntu Postfix (submission port, TLS
// required) or Dovecot answers: the greeting, EHLO/CAPABILITY, the "must issue
// STARTTLS first" / "plaintext authentication disallowed" refusals, failed
// logins, QUIT/LOGOUT, error limits and the inactivity disconnect. The texts
// and limits were compared with a live Postfix 3.6 and Dovecot 2.3 on Ubuntu
// 22.04.

const (
	smtpIdleTimeout = 300 * time.Second // smtpd_timeout
	imapIdleTimeout = 180 * time.Second // imap-login's pre-login idle disconnect
	mailSessionMax  = 10 * time.Minute  // hard cap of one decoy dialogue
	smtpSoftErrors  = 10                // smtpd_soft_error_limit (then 1 s per reply)
	smtpHardErrors  = 20                // smtpd_hard_error_limit
	smtpLineLimit   = 2048              // line_length_limit: the rest of a longer line is dropped
	imapBadLimit    = 3                 // imap-login: "Too many invalid IMAP commands"
	imapLineLimit   = 4096              // imap-login's input buffer
	authFailDelay   = 2 * time.Second   // Dovecot auth_failure_delay / Postfix pause
)

// MailHost returns the host name a mail persona announces: the configured name if
// there is one, else the machine's host name (what Postfix's myhostname defaults to).
func MailHost(configured string) string {
	if configured != "" {
		return configured
	}
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		return h
	}
	return "localhost.localdomain"
}

// mailLine reads one command line with the idle and session deadlines. It
// reads byte by byte, so nothing after the line (a TLS ClientHello after
// STARTTLS) is consumed. A line longer than limit is an error when abort is
// set (imap-login), else the rest of it is read and dropped (Postfix).
func mailLine(conn net.Conn, end time.Time, idle time.Duration, limit int, abort bool) (string, error) {
	d := time.Now().Add(idle)
	if end.Before(d) {
		d = end
	}
	_ = conn.SetReadDeadline(d)
	var b []byte
	buf := make([]byte, 1)
	for n := 0; n < 1<<20; n++ {
		if _, err := conn.Read(buf); err != nil {
			return "", err
		}
		if buf[0] == '\n' {
			break
		}
		if len(b) < limit {
			b = append(b, buf[0])
		} else if abort {
			return "", errInputFull
		}
	}
	return strings.TrimRight(string(b), "\r"), nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func verbArg(line string) (string, string) {
	line = strings.TrimSpace(line)
	verb, arg, _ := strings.Cut(line, " ")
	return strings.ToUpper(verb), strings.TrimSpace(arg)
}

// smtpGreeting is the Postfix banner of the persona.
func smtpGreeting(host string) string {
	return "220 " + host + " ESMTP Postfix" + hostInfo().postfixTag()
}

// runSMTP plays Postfix on conn. inTLS is true on smtps and after STARTTLS. It
// returns true only when the peer issued STARTTLS (before TLS) and was told to
// start the handshake; in every other case the dialogue is over.
func runSMTP(conn net.Conn, host string, inTLS, greet bool) bool {
	end := time.Now().Add(mailSessionMax)
	w := func(lines ...string) error {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		for _, l := range lines {
			if err := stWrite(conn, l); err != nil {
				return err
			}
		}
		return nil
	}
	if greet && w(smtpGreeting(host)) != nil {
		return false
	}
	errs, helo, mail := 0, false, false
	for {
		line, err := mailLine(conn, end, smtpIdleTimeout, smtpLineLimit, false)
		if err != nil {
			if isTimeout(err) {
				_ = w("421 4.4.2 " + host + " Error: timeout exceeded")
			}
			return false
		}
		verb, arg := verbArg(line)
		var reply []string
		switch {
		case !utf8.ValidString(line):
			reply = []string{"500 5.5.2 Error: bad UTF-8 syntax"}
		case verb == "GET" || verb == "POST" || verb == "CONNECT":
			// smtpd_forbidden_commands: a web client on the mail port.
			_ = w("221 2.7.0 Error: I can break rules, too. Goodbye.")
			return false
		case verb == "EHLO":
			if arg == "" {
				reply = []string{"501 Syntax: EHLO hostname"}
				break
			}
			helo = true
			reply = []string{"250-" + host, "250-PIPELINING", "250-SIZE 10240000", "250-VRFY", "250-ETRN"}
			if inTLS {
				reply = append(reply, "250-AUTH PLAIN")
			} else {
				reply = append(reply, "250-STARTTLS")
			}
			reply = append(reply, "250-ENHANCEDSTATUSCODES", "250-8BITMIME", "250-DSN", "250-SMTPUTF8", "250 CHUNKING")
		case verb == "HELO":
			if arg == "" {
				reply = []string{"501 Syntax: HELO hostname"}
				break
			}
			helo = true
			reply = []string{"250 " + host}
		case verb == "STARTTLS":
			switch {
			case inTLS:
				reply = []string{"554 5.5.1 Error: TLS already active"}
			case arg != "":
				reply = []string{"501 5.5.4 Syntax: STARTTLS"}
			default:
				return w("220 2.0.0 Ready to start TLS") == nil
			}
		case verb == "NOOP":
			reply = []string{"250 2.0.0 Ok"}
		case verb == "QUIT":
			smtpErrorSleep(errs)
			_ = w("221 2.0.0 Bye")
			return false
		case verb == "RSET" || verb == "VRFY" || verb == "MAIL" || verb == "RCPT" || verb == "DATA" ||
			verb == "AUTH" || verb == "BDAT" || verb == "ETRN":
			// The submission port requires TLS for everything but EHLO, HELO,
			// STARTTLS, NOOP and QUIT (smtpd_tls_security_level=encrypt).
			switch {
			case !inTLS:
				reply = []string{"530 5.7.0 Must issue a STARTTLS command first"}
			case verb == "RSET":
				mail = false
				reply = []string{"250 2.0.0 Ok"}
			case verb == "VRFY":
				reply = []string{"252 2.0.0 " + arg}
			case !helo:
				reply = []string{"503 5.5.1 Error: send HELO/EHLO first"}
			case verb == "AUTH" && mail:
				reply = []string{"503 5.5.1 Error: MAIL transaction in progress"}
			case verb == "AUTH":
				smtpErrorSleep(errs)
				if !smtpAuth(conn, arg, end, w) {
					return false
				}
				errs++
				continue
			case verb == "MAIL":
				mail = true
				reply = []string{"250 2.1.0 Ok"}
			case verb == "RCPT" && !mail:
				reply = []string{"503 5.5.1 Error: need MAIL command"}
			case verb == "RCPT":
				rcpt := arg
				if len(arg) >= 3 && strings.EqualFold(arg[:3], "TO:") {
					rcpt = strings.TrimSpace(arg[3:])
				}
				reply = []string{"554 5.7.1 " + rcpt + ": Relay access denied"}
			case verb == "DATA" && !mail:
				reply = []string{"503 5.5.1 Error: need RCPT command"}
			case verb == "DATA":
				reply = []string{"554 5.5.1 Error: no valid recipients"}
			default:
				reply = []string{"502 5.5.2 Error: command not recognized"}
			}
		case verb == "":
			reply = []string{"500 5.5.2 Error: bad syntax"}
		default:
			reply = []string{"502 5.5.2 Error: command not recognized"}
		}
		smtpErrorSleep(errs)
		if c := reply[len(reply)-1][0]; c == '4' || c == '5' {
			errs++
		}
		if errs >= smtpHardErrors {
			_ = w("421 4.7.0 " + host + " Error: too many errors")
			return false
		}
		if w(reply...) != nil {
			return false
		}
	}
}

// smtpErrorSleep is Postfix's smtpd_error_sleep_time: once a session has
// reached smtpd_soft_error_limit errors, every reply waits a second.
func smtpErrorSleep(errs int) {
	if errs >= smtpSoftErrors {
		time.Sleep(time.Second)
	}
}

// smtpAuth answers AUTH inside TLS: the SASL prompts, then a failed login after
// Postfix's pause. It returns false when the dialogue ended (I/O error).
func smtpAuth(conn net.Conn, arg string, end time.Time, w func(...string) error) bool {
	mech, ir, _ := strings.Cut(arg, " ")
	switch strings.ToUpper(mech) {
	case "PLAIN":
		if ir == "" {
			if w("334 ") != nil {
				return false
			}
			if _, err := mailLine(conn, end, smtpIdleTimeout, smtpLineLimit, false); err != nil {
				return false
			}
		}
	default:
		return w("535 5.7.8 Error: authentication failed: Invalid authentication mechanism") == nil
	}
	time.Sleep(authFailDelay)
	return w("535 5.7.8 Error: authentication failed: authentication failure") == nil
}

const (
	imapCapsPlain = "IMAP4rev1 SASL-IR LOGIN-REFERRALS ID ENABLE IDLE LITERAL+ STARTTLS LOGINDISABLED"
	imapCapsTLS   = "IMAP4rev1 SASL-IR LOGIN-REFERRALS ID ENABLE IDLE LITERAL+ AUTH=PLAIN"
)

// imapGreeting is the Dovecot banner before (plain) or on (imaps) TLS.
func imapGreeting(inTLS bool) string {
	caps := imapCapsPlain
	if inTLS {
		caps = imapCapsTLS
	}
	return "* OK [CAPABILITY " + caps + "] Dovecot" + hostInfo().dovecotTag() + " ready."
}

// errInputFull is a command line longer than imap-login's input buffer.
var errInputFull = errors.New("input buffer full")

// imapCommand reads one command, following literals: "{N}" at the end of a
// line gets the "+ OK" continuation ("{N+}" none), then N bytes and the rest of
// the command are read. The result has the literals inline.
func imapCommand(conn net.Conn, end time.Time, w func(...string) error) (string, error) {
	var cmd strings.Builder
	for {
		line, err := mailLine(conn, end, imapIdleTimeout, imapLineLimit, true)
		if err != nil {
			return "", err
		}
		cmd.WriteString(line)
		n, sync, ok := imapLiteral(line)
		if !ok {
			return cmd.String(), nil
		}
		if cmd.Len()+n > imapLineLimit {
			return "", errInputFull
		}
		if sync && w("+ OK") != nil {
			return "", io.ErrClosedPipe
		}
		buf := make([]byte, n)
		_ = conn.SetReadDeadline(time.Now().Add(imapIdleTimeout))
		if _, err := io.ReadFull(conn, buf); err != nil {
			return "", err
		}
		cmd.WriteString(" ")
		cmd.Write(buf)
	}
}

// imapLiteral parses a literal announcement "{N}" or "{N+}" at the end of line.
func imapLiteral(line string) (n int, sync, ok bool) {
	if !strings.HasSuffix(line, "}") {
		return 0, false, false
	}
	i := strings.LastIndexByte(line, '{')
	if i < 0 {
		return 0, false, false
	}
	num := line[i+1 : len(line)-1]
	sync = !strings.HasSuffix(num, "+")
	num = strings.TrimSuffix(num, "+")
	n, err := strconv.Atoi(num)
	if err != nil || n < 0 {
		return 0, false, false
	}
	return n, sync, true
}

// runIMAP plays Dovecot's pre-login state on conn. It returns true only when the
// peer issued STARTTLS (before TLS) and was told to begin the handshake.
func runIMAP(conn net.Conn, inTLS, greet bool) bool {
	end := time.Now().Add(mailSessionMax)
	w := func(lines ...string) error {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		for _, l := range lines {
			if err := stWrite(conn, l); err != nil {
				return err
			}
		}
		return nil
	}
	if greet && w(imapGreeting(inTLS)) != nil {
		return false
	}
	caps := imapCapsPlain
	if inTLS {
		caps = imapCapsTLS
	}
	bad := 0
	for {
		line, err := imapCommand(conn, end, w)
		if err != nil {
			switch {
			case errors.Is(err, errInputFull):
				_ = w("* BYE Input buffer full, aborting")
			case isTimeout(err):
				_ = w("* BYE Disconnected for inactivity.")
			}
			return false
		}
		f := strings.Fields(line)
		var reply []string
		tag, cmd := "*", ""
		if len(f) >= 1 {
			tag = f[0]
		}
		if len(f) >= 2 {
			cmd = strings.ToUpper(f[1])
		}
		switch cmd {
		case "CAPABILITY":
			reply = []string{"* CAPABILITY " + caps, tag + " OK Pre-login capabilities listed, post-login capabilities have more."}
		case "NOOP":
			reply = []string{tag + " OK NOOP completed."}
		case "LOGOUT":
			_ = w("* BYE Logging out", tag+" OK Logout completed.")
			return false
		case "ID":
			reply = []string{`* ID ("name" "Dovecot")`, tag + " OK ID completed."}
		case "STARTTLS":
			if !inTLS {
				return w(tag+" OK Begin TLS negotiation now.") == nil
			}
			reply = []string{tag + " BAD TLS is already active."}
			bad++
		case "LOGIN":
			if !inTLS {
				reply = []string{"* BAD [ALERT] Plaintext authentication not allowed without SSL/TLS, but your client did it anyway. If anyone was listening, the password was exposed.",
					tag + " NO [PRIVACYREQUIRED] Plaintext authentication disallowed on non-secure (SSL/TLS) connections."}
				break
			}
			time.Sleep(authFailDelay)
			reply = []string{tag + " NO [AUTHENTICATIONFAILED] Authentication failed."}
		case "AUTHENTICATE":
			if !inTLS {
				reply = []string{tag + " NO [PRIVACYREQUIRED] Plaintext authentication disabled."}
				break
			}
			if len(f) == 3 {
				// SASL without an initial response: one continuation, then fail.
				if w("+ ") != nil {
					return false
				}
				if _, err := mailLine(conn, end, imapIdleTimeout, imapLineLimit, true); err != nil {
					return false
				}
			}
			time.Sleep(authFailDelay)
			reply = []string{tag + " NO [AUTHENTICATIONFAILED] Authentication failed."}
		default:
			bad++
			reply = []string{tag + " BAD Error in IMAP command received by server."}
		}
		if bad >= imapBadLimit {
			// imap-login drops the client at its third invalid command, in
			// place of the BAD reply.
			_ = w("* BYE Too many invalid IMAP commands.")
			return false
		}
		if w(reply...) != nil {
			return false
		}
	}
}

// MailGreetAfter is the silence after the TLS handshake after which an
// implicit-TLS mail port (smtps, imaps) greets the peer.
const MailGreetAfter = time.Second

// SMTPSDecoy returns the decoy of an implicit-TLS submission port: the Postfix
// greeting and dialogue inside TLS.
func SMTPSDecoy(host string) func(net.Conn) {
	return func(c net.Conn) {
		defer c.Close()
		runSMTP(c, host, true, true)
	}
}

// IMAPSDecoy is the decoy of an implicit-TLS IMAP port: the Dovecot greeting
// and pre-login dialogue inside TLS.
func IMAPSDecoy(c net.Conn) {
	defer c.Close()
	runIMAP(c, true, true)
}
