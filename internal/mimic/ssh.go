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

	// Bounds of the legacy grace (see Compat and graceWait).
	graceWaitMin     = 3 * time.Second
	graceWaitMax     = 8 * time.Second
	graceWaitDefault = 3 * time.Second
)

// errSilentAfterBanner marks a peer that sent its banner and then nothing.
var errSilentAfterBanner = errors.New("ssh: no data after the client banner")

// graceWait is how long a server waits for an older hub's first record before
// treating a silent peer as a stranger: four round trips or two retransmission
// timeouts (a lost segment is resent after one RTO), whichever is longer, kept
// between 3 and 8 s (with 2 s, 2 of 150 old smtps dials at 300 ms RTT and 3 %
// loss went to the decoy: a client whose handshake needed a retransmission
// keeps a backed-off retransmission timer; with 3 s none of 1200 did).
func graceWait(conn net.Conn) time.Duration {
	rtt, rto, ok := tcpTimers(conn)
	if !ok {
		return graceWaitDefault
	}
	w := 4 * rtt
	if 2*rto > w {
		w = 2 * rto
	}
	w += 300 * time.Millisecond
	if w < graceWaitMin {
		w = graceWaitMin
	}
	if w > graceWaitMax {
		w = graceWaitMax
	}
	return w
}

// looksLikeKexInit reports whether b starts an SSH binary packet carrying
// SSH_MSG_KEXINIT (uint32 length, padding length, message 20).
func looksLikeKexInit(b []byte) bool {
	if len(b) < 6 {
		return false
	}
	n := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	return n >= 16 && n <= 35000 && b[4] >= 4 && uint32(b[4]) < n && b[5] == 20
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

// CloseWrite half-closes the underlying connection when it can.
func (r *ReplayConn) CloseWrite() error {
	if cw, ok := r.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return errors.New("mimic: connection cannot half-close")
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
//
// The banner, the salt and the auth frame leave in one write, before the
// server's banner is read: the bytes on the stream are the same as before, but a
// current server sees the salt in the client's first flight and needs no timer
// to tell the tunnel from a banner-only probe (see Compat).
func PerformClientHandshake(conn net.Conn, token string) (net.Conn, error) {
	if err := conn.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return nil, err
	}
	defer conn.SetDeadline(time.Time{})

	cork := &corkConn{Conn: conn, corked: true}
	if _, err := cork.Write([]byte(GetDynamicSSHBanner())); err != nil {
		return nil, fmt.Errorf("failed to write client banner: %w", err)
	}
	// A single bufio.Reader is shared with the secure handshake so any bytes read
	// past the banner are not lost. The first read flushes the corked writes and
	// consumes the server banner.
	br := bufio.NewReader(conn)
	r := &serverBannerFirst{br: br, cork: cork}

	sc, err := securestream.ClientHandshake(cork, r, token)
	if err != nil {
		if r.err != nil {
			return nil, r.err
		}
		return nil, fmt.Errorf("secure handshake failed: %w", err)
	}
	return sc, nil
}

// corkConn holds writes until Flush (or the first write after it), so several
// small writes leave as one segment.
type corkConn struct {
	net.Conn
	mu     sync.Mutex
	corked bool
	buf    []byte
}

func (c *corkConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	if c.corked {
		c.buf = append(c.buf, p...)
		c.mu.Unlock()
		return len(p), nil
	}
	c.mu.Unlock()
	return c.Conn.Write(p)
}

// Flush sends the held bytes and turns corking off.
func (c *corkConn) Flush() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.corked {
		return nil
	}
	c.corked = false
	buf := c.buf
	c.buf = nil
	_, err := c.Conn.Write(buf)
	return err
}

// serverBannerFirst flushes the client's first flight on the first Read, then
// reads and checks the server banner before handing out the bytes after it.
type serverBannerFirst struct {
	br   *bufio.Reader
	cork *corkConn
	done bool
	err  error
}

func (r *serverBannerFirst) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		if err := r.cork.Flush(); err != nil {
			r.err = fmt.Errorf("failed to write client banner: %w", err)
			return 0, r.err
		}
		line, err := readBannerBuffered(r.br)
		if err != nil {
			r.err = fmt.Errorf("failed to read server banner: %w", err)
			return 0, r.err
		}
		if !strings.HasPrefix(line, "SSH-") {
			r.err = errors.New("failed to read server banner: not an SSH banner")
			return 0, r.err
		}
	}
	if r.err != nil {
		return 0, r.err
	}
	return r.br.Read(p)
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
	return performServerHandshake(conn, expectedToken, nil, filter, serverBanner, nil)
}

// errRealSSHClient marks a peer whose first packet is an SSH KEXINIT: a real SSH
// client, handed to sshd at once.
var errRealSSHClient = errors.New("ssh: real SSH client (KEXINIT)")

// keys lists every key that opens the server (nil = only expectedToken, the master).
func performServerHandshake(conn net.Conn, expectedToken string, keys []string, filter *securestream.ReplayFilter, serverBanner string, compat *Compat, more ...func() []string) (secure net.Conn, replay net.Conn, err error) {
	if len(keys) == 0 {
		keys = []string{expectedToken}
	}
	if err := conn.SetDeadline(time.Now().Add(handshakeTimeout)); err != nil {
		return nil, conn, err
	}
	defer conn.SetDeadline(time.Time{})

	if serverBanner == "" {
		serverBanner = GetDynamicSSHBanner()
	}

	// Record everything read from the client (for decoy replay on failure), and
	// read through a single bufio.Reader shared with the secure handshake.
	rec := &RecorderConn{Conn: conn, recording: true}
	br := bufio.NewReader(rec)

	// 1. Send our banner, then read + validate the client banner.
	if _, err := conn.Write([]byte(serverBanner)); err != nil {
		return nil, buildReplayConn(conn, rec), fmt.Errorf("failed to write server banner: %w", err)
	}
	// Every hub starts with "SSH-". Anything else goes to sshd as soon as it
	// arrives, rather than after the handshake timeout waiting for a line end.
	if _, err := br.Peek(1); err != nil {
		return nil, buildReplayConn(conn, rec), fmt.Errorf("failed to read client banner: %w", err)
	}
	if head, _ := br.Peek(min(br.Buffered(), 4)); !strings.HasPrefix("SSH-", string(head)) {
		return nil, buildReplayConn(conn, rec), errors.New("invalid protocol banner signature")
	}
	clientBanner, err := readBannerBuffered(br)
	if err != nil {
		return nil, buildReplayConn(conn, rec), fmt.Errorf("failed to read client banner: %w", err)
	}
	if !strings.HasPrefix(clientBanner, "SSH-2.0") {
		return nil, buildReplayConn(conn, rec), errors.New("invalid protocol banner signature")
	}
	// A current hub sends its salt in the same flight as its banner. Nothing
	// after the banner means a stranger, unless hubs of v0.11 or older may still
	// dial (Compat): their salt trails the banner by a round trip, so they get a
	// grace period first.
	legacy := false
	if br.Buffered() == 0 {
		if !compat.Grace() {
			// sshd sends its KEXINIT right after the banner exchange; hand over now.
			replay := tapLegacy(buildReplayConn(conn, rec), compat, true, func(b []byte) bool {
				// A valid login whose salt was never accepted: a resent
				// (recorded) login must not re-open the grace.
				return securestream.IsClientAuth(expectedToken, b) &&
					(filter == nil || filter.Accept(b[:securestream.SaltSize]))
			})
			return nil, replay, errSilentAfterBanner
		}
		_ = conn.SetReadDeadline(time.Now().Add(graceWait(conn)))
		_, err := br.Peek(1)
		_ = conn.SetReadDeadline(time.Now().Add(handshakeTimeout))
		if err != nil {
			return nil, buildReplayConn(conn, rec), errSilentAfterBanner
		}
		legacy = true
	}
	// A real SSH client's first packet is its KEXINIT: let sshd answer it now
	// rather than after the tunnel handshake fails.
	if head, err := br.Peek(6); err == nil && looksLikeKexInit(head) {
		return nil, buildReplayConn(conn, rec), errRealSSHClient
	}

	// 2. Authenticate over the encrypted transport (writes to conn, reads via br).
	// A wrong PSK (or a probe not speaking our protocol) fails the AEAD tag -> decoy.
	var moreKeys func() []string
	if len(more) > 0 {
		moreKeys = more[0]
	}
	sc, key, err := securestream.ServerHandshakeMoreKeys(conn, br, keys, filter, moreKeys)
	if err != nil {
		return nil, buildReplayConn(conn, rec), err
	}

	// 3. Authenticated: stop recording so the session is not buffered.
	rec.Stop()
	if legacy && key == expectedToken {
		compat.SawLegacy()
	}
	return withKey(sc, key), nil, nil
}
