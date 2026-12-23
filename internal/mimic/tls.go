package mimic

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	utls "github.com/refraction-networking/utls"
)

// ErrHandled reports that Accept already answered an unauthenticated peer in the
// mimicked protocol and closed the connection; there is no replay to forward.
var ErrHandled = errors.New("mimic: unauthenticated peer answered and closed")

const (
	tlsHandshakeTimeout = 300 * time.Second // Apache Timeout, Postfix smtpd_starttls_timeout
	// defaultAuthTimeout bounds the wait for the first application data after the
	// handshake (Apache's RequestReadTimeout header=20). A silent peer is then
	// closed, as a web server closes an idle connection.
	defaultAuthTimeout = 20 * time.Second
)

// TLSMimic disguises the tunnel as an HTTPS server: a real TLS handshake provides
// the single crypto layer, and a channel-bound token auth (tlsauth.go) proves the
// peer without sending the token and without a second encryption layer. The
// certificate is chosen per-handshake by GetCertificate — a real Let's Encrypt cert
// (ACME) when a domain is configured, otherwise self-signed. The auth binds to the
// certificate actually served on THIS handshake, so ACME renewal (which rotates the
// cert) never breaks authentication.
//
// A peer that is not the tunnel client is handled by stage: a failed handshake
// gets the TLS alert (if any) and a close, or PlainHTTP when it sent plain HTTP;
// after the handshake, a non-tunnel first record goes to the persona decoy, and a
// silent peer is closed after AuthTimeout (or greeted, see GreetAfter).
type TLSMimic struct {
	Token string // the master key (legacy-hub grace and the default key set)
	// Keys, if set, lists every key that opens the server, the master first (users).
	Keys func() []string
	// MoreKeys, if set, is asked when a well-formed tunnel auth matches no key: it may
	// wait a little (a relay syncing its users) and returns the keys to check once more.
	MoreKeys func() []string
	// Unmarked, if set, is told when a server-first port (GreetAfter) hands a hello
	// with no mark it knows to the decoy at once: a client with a key the server does
	// not know yet, or a stranger. A relay asks for new keys then, without waiting.
	Unmarked func()
	Filter   *securestream.ReplayFilter
	// GetCertificate selects the server certificate for each ClientHello (required).
	GetCertificate func(*tls.ClientHelloInfo) (*tls.Certificate, error)
	// NextProtos is the ALPN list every handshake may select (nil -> http/1.1).
	NextProtos []string
	// ExtraALPN, if set, adds protocols for one hello (acme-tls/1 while an ACME
	// order runs, so TLS-ALPN-01 validation works without offering it otherwise).
	ExtraALPN func(*tls.ClientHelloInfo) []string
	DecoyAddr string         // web backend for unauth peers; "" uses Decoy/built-in
	Decoy     func(net.Conn) // built-in decoy writer; nil -> ServeWebDecoy (Apache)
	// PlainHTTP answers a peer that sent a plain HTTP request instead of a TLS
	// ClientHello; prefix holds the bytes already read. nil = close silently (what
	// a mail or database server's TLS port does).
	PlainHTTP func(conn net.Conn, prefix []byte)
	// GreetAfter, for server-first protocols on implicit TLS (smtps, imaps): when
	// the peer sends nothing this long after the handshake, it is handed to Decoy
	// at once, which greets like the mail server. The tunnel client sends its auth
	// in the same flight as its TLS Finished, so it is never this late.
	GreetAfter time.Duration
	// AuthTimeout bounds the wait for the first application data (0 = 20 s).
	AuthTimeout time.Duration
	// Compat decides the grace for hubs of v0.11 and older (nil keeps it).
	Compat *Compat
}

// keys lists the keys that open the server, the master first.
func (m *TLSMimic) keys() []string {
	if m.Keys != nil {
		if k := m.Keys(); len(k) > 0 {
			return k
		}
	}
	return []string{m.Token}
}

func (m *TLSMimic) Accept(conn net.Conn) (net.Conn, net.Conn, error) {
	return m.accept(conn, nil)
}

// accept runs the handshake and the auth. onSilent, if set, answers a peer that
// sent nothing after the handshake (the STARTTLS mimics' timeout replies).
func (m *TLSMimic) accept(conn net.Conn, onSilent func(net.Conn)) (net.Conn, net.Conn, error) {
	_ = conn.SetDeadline(time.Now().Add(tlsHandshakeTimeout))

	// Capture the fingerprint of the leaf certificate actually served on this
	// handshake, so the channel-bound auth binds to it (works for self-signed AND
	// rotating ACME certs alike).
	var servedFP [32]byte
	var haveFP bool
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: m.nextProtos(),
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			c, err := m.GetCertificate(hello)
			if err == nil && c != nil && len(c.Certificate) > 0 {
				servedFP = sha256.Sum256(c.Certificate[0])
				haveFP = true
			}
			return c, err
		},
	}
	if m.ExtraALPN != nil {
		base := cfg
		cfg = base.Clone()
		cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			extra := m.ExtraALPN(hello)
			if len(extra) == 0 {
				return nil, nil
			}
			c := base.Clone()
			c.NextProtos = append(append([]string(nil), base.NextProtos...), extra...)
			return c, nil
		}
	}
	// Record what the TLS layer reads before the handshake completes, so a plain
	// HTTP request can be answered with the bytes it already sent.
	raw := &RecorderConn{Conn: conn, recording: true}
	tlsConn := tls.Server(raw, cfg)
	if err := tlsConn.Handshake(); err != nil {
		m.handshakeFailed(conn, raw.ReadBuf.Bytes(), err)
		return nil, nil, fmt.Errorf("%w: tls handshake: %v", ErrHandled, err)
	}
	// A current tunnel client marks its ClientHello (hellomark.go). A marked
	// hello seen before is a replay: it counts as unmarked.
	marked := m.markedHello(raw.ReadBuf.Bytes())
	raw.Stop()
	_ = conn.SetDeadline(time.Time{})

	// Record the decrypted inner bytes so a non-client can be replayed to the decoy;
	// read the channel-bound auth through the recorder.
	rec := &RecorderConn{Conn: tlsConn, recording: true}
	if !haveFP {
		return nil, buildReplayConn(tlsConn, rec), securestream.ErrAuth
	}

	// Decide on the first bytes, not on a timer, wherever the client lets us.
	wait := m.authTimeout()
	if m.GreetAfter > 0 && !marked {
		// A server-first protocol (smtps, imaps): the real server greets at once.
		// Only hubs of v0.11 or older (no mark) may need a moment first (Compat).
		if !m.Compat.Grace() {
			if m.Unmarked != nil {
				m.Unmarked()
			}
			replay := tapLegacy(buildReplayConn(tlsConn, rec), m.Compat, false, func(b []byte) bool {
				return isTLSClientAuth(b, m.Token, servedFP) &&
					(m.Filter == nil || m.Filter.Accept(b[len(tlsAuthMagic):len(tlsAuthMagic)+tlsNonceLen]))
			})
			return nil, replay, securestream.ErrAuth // decoy greets now
		}
		wait = m.greetAfter(conn)
	}
	_ = tlsConn.SetReadDeadline(time.Now().Add(wait))
	first := make([]byte, len(tlsAuthMagic)+tlsNonceLen+tlsMACLen)
	n, err := rec.Read(first)
	if n == 0 {
		_ = tlsConn.SetReadDeadline(time.Time{})
		switch {
		case isTimeout(err) && m.GreetAfter > 0:
			return nil, buildReplayConn(tlsConn, rec), securestream.ErrAuth // decoy greets
		case isTimeout(err) && onSilent != nil:
			onSilent(tlsConn)
		default:
			tlsConn.Close()
		}
		return nil, nil, fmt.Errorf("%w: silent peer", ErrHandled)
	}
	if k := min(n, len(tlsAuthMagic)); string(first[:k]) != tlsAuthMagic[:k] {
		// Not the tunnel: the decoy answers these bytes now.
		_ = tlsConn.SetReadDeadline(time.Time{})
		return nil, buildReplayConn(tlsConn, rec), securestream.ErrAuth
	}
	_ = tlsConn.SetReadDeadline(time.Now().Add(m.authTimeout()))
	key, err := serverVerifyTLSKeys(tlsConn, io.MultiReader(bytes.NewReader(first[:n]), rec), m.keys(), servedFP, m.Filter, m.MoreKeys)
	_ = tlsConn.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, buildReplayConn(tlsConn, rec), err // ErrAuth -> decoy
	}
	rec.Stop()
	if !marked && key == m.Token {
		m.Compat.SawLegacy()
	}
	return withKey(rec, key), nil, nil // yamux runs directly over the TLS conn (single crypto layer)
}

// handshakeFailed answers a peer whose TLS handshake failed and closes it. Go's
// TLS stack has already sent an alert where one is due; a peer that sent plain
// HTTP (no alert sent: the record header was not TLS) gets the persona's answer.
func (m *TLSMimic) handshakeFailed(conn net.Conn, prefix []byte, err error) {
	var rhe tls.RecordHeaderError
	if m.PlainHTTP != nil && errors.As(err, &rhe) && rhe.Conn != nil && looksLikeHTTP(prefix) {
		_ = conn.SetDeadline(time.Time{})
		m.PlainHTTP(conn, prefix)
		return
	}
	conn.Close()
}

// markedHello reports whether the ClientHello in raw carries the mark for this
// mimic's token and its random was not seen before (a replayed hello counts as
// unmarked).
func (m *TLSMimic) markedHello(raw []byte) bool {
	marked, random := false, []byte(nil)
	for _, k := range m.keys() { // every key, so the time taken does not tell which matched
		if ok, r := helloIsMarked(raw, k); ok && !marked {
			marked, random = true, r
		}
	}
	if marked && m.Filter != nil && !m.Filter.Accept(append([]byte(helloMarkReplayPrefix), random...)) {
		return false
	}
	return marked
}

// greetAfter is the grace an older hub's auth record gets on a server-first
// port: it can trail the TLS Finished by a retransmission (see graceWait).
func (m *TLSMimic) greetAfter(conn net.Conn) time.Duration {
	if w := graceWait(conn); w > m.GreetAfter {
		return w
	}
	return m.GreetAfter
}

func (m *TLSMimic) authTimeout() time.Duration {
	if m.AuthTimeout > 0 {
		return m.AuthTimeout
	}
	return defaultAuthTimeout
}

func (m *TLSMimic) nextProtos() []string {
	if len(m.NextProtos) > 0 {
		return m.NextProtos
	}
	// Advertise HTTP/1.1 only: the built-in decoys speak HTTP/1.1, so negotiating h2
	// would leave a real browser/probe with an unparseable reply (empty page). The
	// tunnel client ignores ALPN (it sends the channel-bound auth, not HTTP).
	return []string{"http/1.1"}
}

// ProxyDecoy serves an unauthenticated peer (inside TLS) a believable response — a
// local backend if configured (e.g. a real DirectAdmin panel for pixel-perfect
// fidelity), otherwise the built-in Decoy (or the Apache default if none is set).
func (m *TLSMimic) ProxyDecoy(replay net.Conn) {
	defer replay.Close()
	if m.DecoyAddr != "" {
		if backend, err := net.DialTimeout("tcp", m.DecoyAddr, 5*time.Second); err == nil {
			defer backend.Close()
			errCh := make(chan error, 2)
			go func() { _, e := io.Copy(backend, replay); errCh <- e }()
			go func() { _, e := io.Copy(replay, backend); errCh <- e }()
			<-errCh
			return
		}
		// backend down: fall through to the built-in page so we still answer plausibly.
	}
	if m.Decoy != nil {
		m.Decoy(replay)
		return
	}
	ServeWebDecoy(replay)
}

func (m *TLSMimic) Name() string { return "tls" }

// TLSClient is the client side of the TLS mimic. It uses uTLS to present a real
// browser's ClientHello (defeating JA3 fingerprinting) and pins the server cert
// TOFU (warn-only; the token auth is the real gate).
type TLSClient struct {
	Token      string
	ServerName string    // SNI
	Pin        *[32]byte // if set, warn on mismatch
	SavePin    func([32]byte)
	Seen       func([]*x509.Certificate) // if set, gets the chain the server presented
	// Profile picks the ClientHello: the client a real user of that port
	// would run. Empty is a browser (web ports and panels).
	Profile HelloProfile
}

// HelloProfile names a ClientHello family.
type HelloProfile int

const (
	// HelloBrowser is Chrome: web ports, panels, dashboards.
	HelloBrowser HelloProfile = iota
	// HelloMail is Thunderbird (NSS, the Firefox stack) without ALPN, as a
	// mail client sends after STARTTLS or on 465/993.
	HelloMail
	// HelloDatabase is Go's crypto/tls hello, as a Go database driver sends
	// after SSLRequest / the MySQL SSL switch.
	HelloDatabase
)

// HelloProfileFor returns the ClientHello family for a mimic type.
func HelloProfileFor(mimicType string) HelloProfile {
	t, _ := LookupType(mimicType)
	return t.Hello
}

// uclient builds the uTLS client of a profile.
func (p HelloProfile) uclient(conn net.Conn, cfg *utls.Config) (*utls.UConn, error) {
	switch p {
	case HelloMail:
		spec, err := utls.UTLSIdToSpec(utls.HelloFirefox_Auto)
		if err != nil {
			return nil, err
		}
		exts := spec.Extensions[:0]
		for _, e := range spec.Extensions {
			if _, alpn := e.(*utls.ALPNExtension); !alpn {
				exts = append(exts, e)
			}
		}
		spec.Extensions = exts
		u := utls.UClient(conn, cfg, utls.HelloCustom)
		if err := u.ApplyPreset(&spec); err != nil {
			return nil, err
		}
		return u, nil
	case HelloDatabase:
		return utls.UClient(conn, cfg, utls.HelloGolang), nil
	}
	return utls.UClient(conn, cfg, utls.HelloChrome_Auto), nil
}

func (c *TLSClient) Dial(conn net.Conn) (net.Conn, error) {
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	cfg := &utls.Config{ServerName: c.ServerName, InsecureSkipVerify: true}
	uconn, err := c.Profile.uclient(conn, cfg)
	if err != nil {
		return nil, fmt.Errorf("tls hello: %w", err)
	}
	if err := markHello(uconn, c.Token, c.Profile == HelloDatabase); err != nil {
		return nil, fmt.Errorf("tls hello: %w", err)
	}
	if err := uconn.Handshake(); err != nil {
		return nil, fmt.Errorf("tls handshake: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})

	state := uconn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return nil, fmt.Errorf("tls: server presented no certificate")
	}
	certFP := sha256.Sum256(state.PeerCertificates[0].Raw)
	if c.Seen != nil {
		c.Seen(state.PeerCertificates)
	}

	if c.Pin != nil && *c.Pin != certFP {
		slog.Warn("TLS cert fingerprint changed (possible MITM); token auth still applies", "server", c.ServerName)
	} else if c.Pin == nil && c.SavePin != nil {
		c.SavePin(certFP) // TOFU: remember on first connect
	}

	if err := clientProveTLS(uconn, c.Token, certFP); err != nil {
		return nil, err
	}
	return uconn, nil
}

func (c *TLSClient) Name() string { return "tls" }
