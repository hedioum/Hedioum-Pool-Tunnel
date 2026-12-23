package mimic

import (
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
)

// SSHMimic disguises the tunnel as SSH: an SSH-2.0 banner exchange followed by
// the securestream AEAD handshake. Unauthenticated peers are routed to a real
// sshd decoy. It wraps the (battle-tested) PerformServerHandshake.
type SSHMimic struct {
	Token string // the master key (legacy-hub grace and the default key set)
	// Keys, if set, lists every key that opens the server, the master first (users).
	Keys func() []string
	// MoreKeys, if set, is asked when a tunnel login matches no key: it may wait a little
	// (a relay syncing its users) and returns the keys to try once more.
	MoreKeys  func() []string
	Filter    *securestream.ReplayFilter
	DecoyAddr string
	// Banner returns the SSH banner to present; it should mirror the real decoy
	// sshd so a genuine SSH client routed to the decoy completes key exchange. If
	// nil or "", a synthesized banner is used.
	Banner func() string
	// Compat decides the grace for hubs of v0.11 and older (nil keeps it).
	Compat *Compat
	// Penalty scores the strangers handed to sshd per source (nil = none).
	Penalty *SSHPenalty
}

func (m *SSHMimic) Accept(conn net.Conn) (net.Conn, net.Conn, error) {
	if m.Penalty.Refused(conn.RemoteAddr()) {
		_, _ = conn.Write([]byte(sshPenaltyRefusal))
		conn.Close()
		return nil, nil, fmt.Errorf("%w: source penalized", ErrHandled)
	}
	banner := ""
	if m.Banner != nil {
		banner = m.Banner()
	}
	var keys []string
	if m.Keys != nil {
		keys = m.Keys()
	}
	return performServerHandshake(conn, m.Token, keys, m.Filter, banner, m.Compat, m.MoreKeys)
}

// ProxyDecoy bridges an unauthorized peer to the real sshd. Because our mimic
// already sent the peer an SSH banner, we consume the decoy's own banner first
// so the peer does not receive two banners (which would corrupt its SSH session).
func (m *SSHMimic) ProxyDecoy(replay net.Conn) {
	defer replay.Close()

	decoyConn, err := net.DialTimeout("tcp", m.DecoyAddr, 5*time.Second)
	if err != nil {
		return
	}
	defer decoyConn.Close()

	_ = ConsumeDecoyServerBanner(decoyConn)

	start := time.Now()
	var sent atomic.Int64
	errCh := make(chan error, 2)
	go func() { n, err := io.Copy(decoyConn, replay); sent.Store(n); errCh <- err }()
	go func() { _, err := io.Copy(replay, decoyConn); errCh <- err }()
	<-errCh
	replay.Close()
	decoyConn.Close()
	<-errCh
	m.Penalty.Record(replay.RemoteAddr(), sent.Load(), time.Since(start))
}

func (m *SSHMimic) Name() string { return "ssh" }

// SSHClient is the client side of the SSH mimic.
type SSHClient struct {
	Token string
}

func (c *SSHClient) Dial(conn net.Conn) (net.Conn, error) {
	return PerformClientHandshake(conn, c.Token)
}

func (c *SSHClient) Name() string { return "ssh" }
