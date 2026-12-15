package mimic

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"time"
)

// errNoStartTLS means the peer did not perform the expected STARTTLS handshake
// (e.g. a probe speaking a different protocol).
var errNoStartTLS = errors.New("mimic: peer did not request STARTTLS")

// STARTTLS mimics (SMTP, IMAP, PostgreSQL, MySQL): a short plaintext protocol
// prologue that upgrades to TLS, after which the TLS mimic (real TLS +
// channel-bound token auth) takes over. So on the wire the link looks like a mail
// or database server negotiating TLS, with no domain required.
//
// A peer that is not the tunnel client is answered in the mimicked protocol at
// every stage: before TLS by the protocol dialogue itself (mail.go,
// starttls_db.go), after TLS by the same protocol inside TLS. It never gets an
// HTTP page.

const starttlsTimeout = 8 * time.Second // client side: the whole prologue

// StartTLSMimic is the server side; it wraps a TLSMimic for the post-STARTTLS half.
type StartTLSMimic struct {
	Proto string // "smtp" | "imap" | "postgres" | "mysql"
	TLS   *TLSMimic
	// Host is the name the mail persona announces (see MailHost); "" = MailHost("").
	Host string
	// Seed makes the MySQL greeting per-install (version, connection ids).
	Seed string

	threads atomic.Uint32 // MySQL connection id counter
}

func (m *StartTLSMimic) host() string {
	if m.Host != "" {
		return m.Host
	}
	return MailHost("")
}

// Accept runs the plaintext prologue (answering a non-client in the protocol and
// closing), then the TLS mimic.
func (m *StartTLSMimic) Accept(conn net.Conn) (net.Conn, net.Conn, error) {
	if err := m.serverPrologue(conn); err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("%w: %v", ErrHandled, err)
	}
	return m.TLS.accept(conn, m.onSilent) // TLS handshake + channel auth begins on conn
}

// ProxyDecoy answers an unauthenticated peer inside TLS in the mimicked protocol
// (or forwards it to a configured backend).
func (m *StartTLSMimic) ProxyDecoy(replay net.Conn) {
	if m.TLS.DecoyAddr != "" {
		m.TLS.ProxyDecoy(replay)
		return
	}
	defer replay.Close()
	switch m.Proto {
	case "smtp":
		runSMTP(replay, m.host(), true, false)
	case "imap":
		runIMAP(replay, true, false)
	case "postgres":
		postgresInTLS(replay)
	case "mysql":
		mysqlInTLS(replay)
	}
}

// StartTLSSilence is how long the real server waits for the first command after
// the TLS handshake before it gives up on a silent client: Postfix's
// smtpd_timeout, Dovecot's pre-login idle time, PostgreSQL's
// authentication_timeout, MySQL's connect_timeout.
func StartTLSSilence(proto string) time.Duration {
	switch proto {
	case "smtp":
		return smtpIdleTimeout
	case "imap":
		return imapIdleTimeout
	case "postgres":
		return pgAuthTimeout
	case "mysql":
		return mysqlConnTimeout
	}
	return 0
}

// onSilent answers a peer that completed STARTTLS + TLS and then sent nothing.
func (m *StartTLSMimic) onSilent(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	switch m.Proto {
	case "smtp":
		_ = stWrite(conn, "421 4.4.2 "+m.host()+" Error: timeout exceeded")
	case "imap":
		_ = stWrite(conn, "* BYE Disconnected for inactivity.")
	}
}

func (m *StartTLSMimic) Name() string { return m.Proto }

// StartTLSClient is the client side; it wraps a TLSClient.
type StartTLSClient struct {
	Proto string
	TLS   *TLSClient
}

func (c *StartTLSClient) Dial(conn net.Conn) (net.Conn, error) {
	if err := clientStartTLSPrologue(conn, c.Proto); err != nil {
		return nil, err
	}
	return c.TLS.Dial(conn)
}

func (c *StartTLSClient) Name() string { return c.Proto }

// --- prologue exchanges (line-based, byte-by-byte so the TLS ClientHello that
// follows STARTTLS is never over-read) ---

func stReadLine(conn net.Conn) (string, error) {
	var b []byte
	buf := make([]byte, 1)
	for i := 0; i < 2048; i++ {
		if _, err := conn.Read(buf); err != nil {
			return "", err
		}
		b = append(b, buf[0])
		if buf[0] == '\n' {
			break
		}
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func stWrite(conn net.Conn, line string) error {
	_, err := conn.Write([]byte(line + "\r\n"))
	return err
}

// serverPrologue runs the plaintext part. It returns nil when the peer asked for
// TLS and the handshake follows; otherwise the peer has been answered in the
// protocol (or the protocol's own silence) and the caller closes.
func (m *StartTLSMimic) serverPrologue(conn net.Conn) error {
	defer conn.SetDeadline(time.Time{})
	switch m.Proto {
	case "postgres":
		return serverPostgresPrologue(conn)
	case "mysql":
		return serverMySQLPrologue(conn, m.Seed, m.threads.Add(1))
	case "smtp":
		if !runSMTP(conn, m.host(), false, true) {
			return errNoStartTLS
		}
		return nil
	case "imap":
		if !runIMAP(conn, false, true) {
			return errNoStartTLS
		}
		return nil
	default:
		return errNoStartTLS
	}
}

func clientStartTLSPrologue(conn net.Conn, proto string) error {
	_ = conn.SetDeadline(time.Now().Add(starttlsTimeout))
	defer conn.SetDeadline(time.Time{})

	switch proto {
	case "postgres":
		return clientPostgresPrologue(conn)
	case "mysql":
		return clientMySQLPrologue(conn)
	case "smtp":
		if _, err := stReadLine(conn); err != nil { // 220 greeting
			return err
		}
		// A mail client without a resolvable name greets with its address literal
		// (Thunderbird does this), which names nothing and matches the source IP
		// an observer already sees.
		if err := stWrite(conn, "EHLO "+ehloAddressLiteral(conn)); err != nil {
			return err
		}
		for { // read 250 lines until the final one ("250 " with a space)
			l, err := stReadLine(conn)
			if err != nil {
				return err
			}
			if strings.HasPrefix(l, "250 ") {
				break
			}
			if !strings.HasPrefix(l, "250-") {
				return fmt.Errorf("smtp: unexpected EHLO reply %q", l)
			}
		}
		if err := stWrite(conn, "STARTTLS"); err != nil {
			return err
		}
		l, err := stReadLine(conn) // 220 ready
		if err == nil && !strings.HasPrefix(l, "220") {
			return fmt.Errorf("smtp: STARTTLS refused: %q", l)
		}
		return err

	case "imap":
		if _, err := stReadLine(conn); err != nil { // * OK greeting
			return err
		}
		if err := stWrite(conn, "a1 STARTTLS"); err != nil {
			return err
		}
		l, err := stReadLine(conn) // a1 OK
		if err == nil && !strings.HasPrefix(l, "a1 OK") {
			return fmt.Errorf("imap: STARTTLS refused: %q", l)
		}
		return err

	default:
		return errNoStartTLS
	}
}

// ehloAddressLiteral returns the RFC 5321 address literal of the connection's
// local address: "[192.0.2.1]" or "[IPv6:2001:db8::1]".
func ehloAddressLiteral(conn net.Conn) string {
	ip := net.IPv4(127, 0, 0, 1)
	if a, ok := conn.LocalAddr().(*net.TCPAddr); ok && a.IP != nil {
		ip = a.IP
	}
	if ip4 := ip.To4(); ip4 != nil {
		return "[" + ip4.String() + "]"
	}
	return "[IPv6:" + ip.String() + "]"
}
