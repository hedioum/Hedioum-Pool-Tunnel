package mimic

import (
	"errors"
	"net"
	"os"
	"strings"
	"time"
)

// Mail-server dialogues for the smtp/smtps and imap/imaps mimics. An
// unauthenticated peer gets what a stock Ubuntu Postfix (submission port, TLS
// required) or Dovecot answers: the greeting, EHLO/CAPABILITY, the "must issue
// STARTTLS first" / "plaintext authentication disallowed" refusals, failed
// logins, QUIT/LOGOUT, error limits and the inactivity disconnect. The texts
// follow the Postfix and Dovecot sources; they were not byte-compared with a
// live capture.

const (
	mailIdleTimeout = 60 * time.Second // per command (Postfix/Dovecot use longer; capped for fd use)
	mailSessionMax  = 10 * time.Minute // hard cap of one decoy dialogue
	smtpHardErrors  = 20               // smtpd_hard_error_limit
	imapBadLimit    = 10               // Dovecot: "Too many invalid IMAP commands"
	authFailDelay   = 2 * time.Second  // Dovecot auth_failure_delay / Postfix pause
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

// mailLine reads one command line with the per-command and session deadlines.
func mailLine(conn net.Conn, end time.Time) (string, error) {
	d := time.Now().Add(mailIdleTimeout)
	if end.Before(d) {
		d = end
	}
	_ = conn.SetReadDeadline(d)
	return stReadLine(conn)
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
		line, err := mailLine(conn, end)
		if err != nil {
			if isTimeout(err) {
				_ = w("421 4.4.2 " + host + " Error: timeout exceeded")
			}
			return false
		}
		verb, arg := verbArg(line)
		var reply []string
		switch verb {
		case "EHLO":
			if arg == "" {
				reply = []string{"501 5.5.4 Syntax: EHLO hostname"}
				break
			}
			helo = true
			reply = []string{"250-" + host, "250-PIPELINING", "250-SIZE 10240000", "250-ETRN"}
			if inTLS {
				reply = append(reply, "250-AUTH PLAIN LOGIN")
			} else {
				reply = append(reply, "250-STARTTLS")
			}
			reply = append(reply, "250-ENHANCEDSTATUSCODES", "250-8BITMIME", "250-DSN", "250-SMTPUTF8", "250 CHUNKING")
		case "HELO":
			if arg == "" {
				reply = []string{"501 Syntax: HELO hostname"}
				break
			}
			helo = true
			reply = []string{"250 " + host}
		case "STARTTLS":
			switch {
			case inTLS:
				reply = []string{"554 5.5.1 Error: TLS already active"}
			case arg != "":
				reply = []string{"501 5.5.4 Syntax: STARTTLS"}
			default:
				return w("220 2.0.0 Ready to start TLS") == nil
			}
		case "NOOP", "RSET":
			mail = mail && verb != "RSET"
			reply = []string{"250 2.0.0 Ok"}
		case "QUIT":
			_ = w("221 2.0.0 Bye")
			return false
		case "VRFY":
			reply = []string{"502 5.5.1 VRFY command is disabled"}
		case "MAIL", "RCPT", "DATA", "AUTH", "BDAT", "ETRN":
			switch {
			case !inTLS:
				reply = []string{"530 5.7.0 Must issue a STARTTLS command first"}
			case !helo:
				reply = []string{"503 5.5.1 Error: send HELO/EHLO first"}
			case verb == "AUTH":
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
		case "":
			reply = []string{"500 5.5.2 Error: bad syntax"}
		default:
			reply = []string{"502 5.5.2 Error: command not recognized"}
		}
		if strings.HasPrefix(reply[len(reply)-1], "5") {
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

// smtpAuth answers AUTH inside TLS: the SASL prompts, then a failed login after
// Postfix's pause. It returns false when the dialogue ended (I/O error).
func smtpAuth(conn net.Conn, arg string, end time.Time, w func(...string) error) bool {
	mech, ir, _ := strings.Cut(arg, " ")
	switch strings.ToUpper(mech) {
	case "LOGIN":
		prompts := []string{"334 VXNlcm5hbWU6", "334 UGFzc3dvcmQ6"}
		if ir != "" {
			prompts = prompts[1:]
		}
		for _, p := range prompts {
			if w(p) != nil {
				return false
			}
			if _, err := mailLine(conn, end); err != nil {
				return false
			}
		}
	case "PLAIN":
		if ir == "" {
			if w("334 ") != nil {
				return false
			}
			if _, err := mailLine(conn, end); err != nil {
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
		line, err := mailLine(conn, end)
		if err != nil {
			if isTimeout(err) {
				_ = w("* BYE Disconnected for inactivity.")
			}
			return false
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			bad++
			tag := "*"
			if len(f) == 1 {
				tag = f[0]
			}
			if w(tag+" BAD Error in IMAP command received by server.") != nil {
				return false
			}
		} else {
			tag, cmd := f[0], strings.ToUpper(f[1])
			var reply []string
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
				if inTLS {
					reply = []string{tag + " BAD TLS is already active."}
					bad++
					break
				}
				return w(tag+" OK Begin TLS negotiation now.") == nil
			case "LOGIN", "AUTHENTICATE":
				if !inTLS {
					reply = []string{tag + " NO [PRIVACYREQUIRED] Plaintext authentication disallowed on non-secure (SSL/TLS) connections."}
					break
				}
				if cmd == "AUTHENTICATE" && len(f) == 3 {
					// SASL without an initial response: one continuation, then fail.
					if w("+ ") != nil {
						return false
					}
					if _, err := mailLine(conn, end); err != nil {
						return false
					}
				}
				time.Sleep(authFailDelay)
				reply = []string{tag + " NO [AUTHENTICATIONFAILED] Authentication failed."}
			default:
				bad++
				reply = []string{tag + " BAD Error in IMAP command " + cmd + ": Unknown command."}
			}
			if w(reply...) != nil {
				return false
			}
		}
		if bad >= imapBadLimit {
			_ = w("* BYE Too many invalid IMAP commands.")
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
