package mimic

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
)

const (
	defaultSSHBanner = "SSH-2.0-OpenSSH_8.9p1 Ubuntu-3ubuntu0.10\r\n"
	handshakeTimeout = 8 * time.Second

	// After the client banner, the tunnel client's salt follows about one round
	// trip later (it waits for our banner first). A peer that sends nothing for
	// several round trips is a banner-only probe: it is handed to the real sshd,
	// which sends its KEXINIT at once. The wait is derived from the kernel's RTT
	// estimate of the connection and kept within these bounds.
	firstPacketWaitMin     = 500 * time.Millisecond
	firstPacketWaitMax     = 3 * time.Second
	firstPacketWaitDefault = 2 * time.Second
)

// errSilentAfterBanner marks a peer that sent its banner and then nothing.
var errSilentAfterBanner = errors.New("ssh: no data after the client banner")

// firstPacketWait is how long the server waits for the first byte after the
// client banner before treating the peer as a banner-only probe.
func firstPacketWait(conn net.Conn) time.Duration {
	rtt, ok := tcpRTT(conn)
	if !ok {
		return firstPacketWaitDefault
	}
	w := 4*rtt + 300*time.Millisecond
	if w < firstPacketWaitMin {
		w = firstPacketWaitMin
	}
	if w > firstPacketWaitMax {
		w = firstPacketWaitMax
	}
	return w
}

// --- Connection Wrappers for Zero-Data-Loss Proxying ---

// RecorderConn intercepts and records all bytes read from the underlying
// connection so a failed handshake can be replayed verbatim to the decoy.
// Recording can be stopped once the peer is authenticated, so the successful
// path does not accumulate the entire session in memory.
type RecorderConn struct {
	net.Conn
	ReadBuf   bytes.Buffer
	recording bool
}

func (r *RecorderConn) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	if n > 0 && r.recording {
		r.ReadBuf.Write(p[:n])
	}
	return n, err
}

// Stop halts recording (and releases the recorded buffer). Called after a peer
// authenticates so the ongoing high-speed session is not buffered.
func (r *RecorderConn) Stop() {
	r.recording = false
	r.ReadBuf.Reset()
}

// ReplayConn wraps a net.Conn and an io.Reader to replay recorded bytes before
// continuing to read from the socket naturally.
type ReplayConn struct {
	net.Conn
	reader io.Reader
}

func (r *ReplayConn) Read(p []byte) (int, error) {
	return r.reader.Read(p)
}

// buildReplayConn combines the recorded buffer and the original socket into a
// seamless stream, so the decoy receives the exact bytes the scanner sent.
func buildReplayConn(conn net.Conn, rec *RecorderConn) net.Conn {
	replayReader := io.MultiReader(bytes.NewReader(rec.ReadBuf.Bytes()), conn)
	return &ReplayConn{Conn: conn, reader: replayReader}
}

// --- Banner Management ---

// GetDynamicSSHBanner returns the local OpenSSH client's version banner, read
// once per process (it used to fork `ssh -V` on every dial); falls back to a
// sane default.
func GetDynamicSSHBanner() string { return sshBannerOnce() }

var sshBannerOnce = sync.OnceValue(readSSHBanner)

func readSSHBanner() string {
	cmd := exec.Command("ssh", "-V")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil && stderr.Len() == 0 {
		return defaultSSHBanner
	}

	output := strings.TrimSpace(stderr.String())
	parts := strings.Split(output, ",")
	if len(parts) > 0 {
		return fmt.Sprintf("SSH-2.0-%s\r\n", strings.TrimSpace(parts[0]))
	}
	return defaultSSHBanner
}

// readBannerConn reads strictly byte-by-byte up to the newline, so it never
// over-reads past the banner. Used on the decoy path, where the bytes after the
// banner are piped raw and must NOT be swallowed by a buffer.
func readBannerConn(conn net.Conn) (string, error) {
	var banner []byte
	buf := make([]byte, 1)
	for i := 0; i < 255; i++ {
		_, err := conn.Read(buf)
		if err != nil {
			return "", err
		}
		banner = append(banner, buf[0])
		if buf[0] == '\n' {
			break
		}
	}
	return string(banner), nil
}

// readBannerBuffered reads the banner from a bufio.Reader. Over-reading past the
// banner is fine here: any buffered bytes (salt/first frame) stay in br and are
// consumed by the secure handshake that shares it. The bufio buffer bounds the
// banner length (a probe sending a huge line yields ErrBufferFull -> decoy).
func readBannerBuffered(br *bufio.Reader) (string, error) {
	line, err := br.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	return string(line), nil
}

// FetchRealSSHBanner connects to the decoy sshd and returns its exact banner
// line. The egress presents this same banner to peers so that a real SSH client
// routed to the decoy still completes key exchange: SSH binds the server banner
// into the KEX hash, so a mismatched mimic banner would break admin logins
// (both password and key auth) on the public port.
func FetchRealSSHBanner(addr string) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return "", err
	}
	return readBannerConn(conn)
}

// ConsumeDecoyServerBanner reads and discards the SSH banner from the decoy so a
// scanner proxied to it does not receive two banners.
func ConsumeDecoyServerBanner(conn net.Conn) error {
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	defer conn.SetReadDeadline(time.Time{})
	_, err := readBannerConn(conn)
	return err
}

// --- Handshake Execution ---

// PerformClientHandshake exchanges SSH banners for camouflage and then upgrades
// the connection to an authenticated ChaCha20-Poly1305 stream. The token is the
// pre-shared secret and is never transmitted in the clear.
func PerformClientHandshake(conn net.Conn, token string) (net.Conn, error) {
	if err := conn.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return nil, err
	}
	defer conn.SetDeadline(time.Time{})

	// 1. Exchange banners (camouflage layer). A single bufio.Reader is shared with
	// the secure handshake so any bytes read past the banner are not lost.
	br := bufio.NewReader(conn)
	if _, err := conn.Write([]byte(GetDynamicSSHBanner())); err != nil {
		return nil, fmt.Errorf("failed to write client banner: %w", err)
	}
	if _, err := readBannerBuffered(br); err != nil {
		return nil, fmt.Errorf("failed to read server banner: %w", err)
	}

	// 2. Upgrade to the authenticated, encrypted transport (reads via br).
	sc, err := securestream.ClientHandshake(conn, br, token)
	if err != nil {
		return nil, fmt.Errorf("secure handshake failed: %w", err)
	}
	return sc, nil
}

// PerformServerHandshake exchanges banners, then authenticates the peer over the
// encrypted transport. On success it returns the SecureConn. On any failure it
// returns a ReplayConn carrying the exact bytes the peer sent, so the caller can
// route the (likely scanner/probe) connection to the SSH decoy. filter provides
// replay protection and may be nil.
// serverBanner is the banner to present; when empty a synthesized banner is used.
// For transparent decoy passthrough it should be the real sshd banner (see
// FetchRealSSHBanner).
func PerformServerHandshake(conn net.Conn, expectedToken string, filter *securestream.ReplayFilter, serverBanner string) (secure net.Conn, replay net.Conn, err error) {
	if err := conn.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return nil, conn, err
	}
	defer conn.SetDeadline(time.Time{})

	if serverBanner == "" {
		serverBanner = GetDynamicSSHBanner()
	}
	wait := firstPacketWait(conn)

	// Record everything read from the client (for decoy replay on failure), and
	// read through a single bufio.Reader shared with the secure handshake.
	rec := &RecorderConn{Conn: conn, recording: true}
	br := bufio.NewReader(rec)

	// 1. Send our banner, then read + validate the client banner.
	if _, err := conn.Write([]byte(serverBanner)); err != nil {
		return nil, buildReplayConn(conn, rec), fmt.Errorf("failed to write server banner: %w", err)
	}
	clientBanner, err := readBannerBuffered(br)
	if err != nil {
		return nil, buildReplayConn(conn, rec), fmt.Errorf("failed to read client banner: %w", err)
	}
	if !strings.HasPrefix(clientBanner, "SSH-2.0") {
		return nil, buildReplayConn(conn, rec), errors.New("invalid protocol banner signature")
	}
	if br.Buffered() == 0 {
		_ = conn.SetReadDeadline(time.Now().Add(wait))
		_, err := br.Peek(1)
		_ = conn.SetReadDeadline(time.Now().Add(handshakeTimeout))
		if err != nil {
			// A real SSH client waits for the server's KEXINIT; let sshd send it now.
			// The recorder holds only the banner, which the decoy replays to sshd.
			return nil, buildReplayConn(conn, rec), errSilentAfterBanner
		}
	}

	// 2. Authenticate over the encrypted transport (writes to conn, reads via br).
	// A wrong PSK (or a probe not speaking our protocol) fails the AEAD tag -> decoy.
	sc, err := securestream.ServerHandshake(conn, br, expectedToken, filter)
	if err != nil {
		return nil, buildReplayConn(conn, rec), err
	}

	// 3. Authenticated: stop recording so the session is not buffered.
	rec.Stop()
	return sc, nil, nil
}
