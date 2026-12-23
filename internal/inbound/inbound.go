// Package inbound runs the camouflage side of a server: the mimic listeners, the
// persona's decoys, the certificate, the front proxy and PROXY protocol, and the
// handshake that tells a tunnel peer from a stranger. A foreign (internal/egress) and
// a relay (internal/relay) share it; each decides what an authenticated pipe carries
// through the OnPipe hook.
package inbound

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/proxyproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

// Pipe is a connection that proved a key.
type Pipe struct {
	Conn     net.Conn // authenticated and decrypted; mimic.KeyOf names the key
	Raw      net.Conn // the accepted TCP connection below (keep-alive goes here)
	ClientIP string   // the peer, from the PROXY header when the listener takes one
	Label    string   // the listener type (ssh, tls, imaps, ...)
}

// Server is one daemon's inbound side. Cfg.AuthToken is the server's own seed: it
// shapes the persona, the decoys and the certificate name, and opens the server as
// its master key. Two servers with different seeds look like different machines.
type Server struct {
	Cfg *config.AppConfig
	// Keys lists every key that opens the server, the master first (nil: only the
	// master; an empty list also falls back to the master inside the mimics).
	Keys    func() []string
	Filter  *securestream.ReplayFilter
	CertMgr *tlscert.CertManager
	// Compat decides the grace for hubs of v0.11 and older (nil keeps it on).
	Compat *mimic.Compat
	// Authed lists the sources that authenticated recently: their pending
	// connections are evicted last and the SSH mimic never penalizes them.
	Authed *netx.TrustSet
	// OnPipe takes an authenticated connection; it owns Conn from then on.
	OnPipe func(Pipe)
	// MoreKeys, if set, is asked when a well-formed tunnel login matches no key (see
	// mimic.TLSMimic.MoreKeys): a relay waits briefly for its foreigns' new keys then.
	MoreKeys func() []string
	// OnUnmarked, if set, is told when a server-first TLS port (smtps, imaps) hands an
	// unmarked hello to the decoy (see mimic.TLSMimic.Unmarked).
	OnUnmarked func()

	penaltyOnce sync.Once
	penalty     *mimic.SSHPenalty

	lnMu      sync.Mutex
	listeners []net.Listener
}

// track remembers a listener Start opened, for Close.
func (s *Server) track(ln net.Listener) {
	s.lnMu.Lock()
	s.listeners = append(s.listeners, ln)
	s.lnMu.Unlock()
}

// Close stops the listeners Start opened (open pipes stay up).
func (s *Server) Close() {
	s.lnMu.Lock()
	defer s.lnMu.Unlock()
	for _, ln := range s.listeners {
		ln.Close()
	}
	s.listeners = nil
}

// PreAuthBudget is each listener's budget of connections that have not
// authenticated yet (handshake, auth, decoy dialogue). Above it a new connection
// evicts an old one of the heaviest source (netx.PreAuth); it is never refused,
// so holding many idle connections cannot lock a hub out of a port.
const PreAuthBudget = 1024

// NewPreAuth is a listener's pre-auth budget, trusting the sources in authed.
func NewPreAuth(authed *netx.TrustSet) *netx.PreAuth {
	return netx.NewPreAuth(PreAuthBudget, authed)
}

// SSHDExemptDropIn is the drop-in that exempts loopback from sshd's per-source
// penalties (sysutil.ExemptLoopbackFromSSHDPenalties). When it is in place, the SSH
// mimic scores strangers per source itself.
var SSHDExemptDropIn = "/etc/ssh/sshd_config.d/00-hedioum-decoy.conf"

// ProxyHeaderTimeout bounds how long a connection from the front proxy may take to
// send its PROXY header.
const ProxyHeaderTimeout = 5 * time.Second

// proxiedBindRetries x proxiedBindBackoff is how long a front-proxied listener keeps
// trying to bind its local port.
const (
	proxiedBindRetries = 10
	proxiedBindBackoff = 500 * time.Millisecond
)

// SetPenalty shares one per-source SSH penalty table between servers (nil makes
// the server build its own from Authed on first use).
// Call it before Start.
func (s *Server) SetPenalty(p *mimic.SSHPenalty) { s.penaltyOnce.Do(func() { s.penalty = p }) }

func (s *Server) sshPenalty() *mimic.SSHPenalty {
	s.penaltyOnce.Do(func() {
		authed := s.Authed
		s.penalty = mimic.NewSSHPenalty(func(key string) bool { return authed != nil && authed.Has(key) })
	})
	return s.penalty
}

// sshPenaltyFor returns the per-source penalty table for an SSH mimic that forwards
// to decoy, when that decoy is the local sshd with the loopback exemption in place
// (it then cannot penalize by source itself).
func (s *Server) sshPenaltyFor(decoy string) *mimic.SSHPenalty {
	host, _, err := net.SplitHostPort(decoy)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil
	}
	if _, err := os.Stat(SSHDExemptDropIn); err != nil {
		return nil
	}
	return s.sshPenalty()
}

// Start builds, binds and serves every configured mimic listener, and the plaintext
// HTTP decoy when one is configured. It returns how many mimic listeners bound;
// zero is an error.
func (s *Server) Start() (int, error) {
	cfg := s.Cfg
	bound := 0
	for _, ml := range cfg.Mimics {
		m, err := s.BuildMimic(ml)
		if err != nil {
			slog.Error("failed to build mimic", "type", ml.Type, "err", err)
			continue
		}
		ln, addr, proxied, err := BindMimicListener(cfg, ml)
		if err != nil {
			slog.Error("failed to bind mimic listener", "type", ml.Type, "addr", addr, "err", err)
			continue
		}
		bound++
		s.track(ln)
		go s.ServeListener(ml, m, ln, addr, proxied, NewPreAuth(s.Authed))
	}
	if bound == 0 {
		return 0, fmt.Errorf("none of the %d mimic listeners could bind", len(cfg.Mimics))
	}
	// Plaintext :80 server: serves the ACME HTTP-01 challenge, redirects to HTTPS
	// when a domain is set, and otherwise answers with the persona's default page —
	// so the box looks like an ordinary web host to IP-reputation scanners. A bind
	// failure here is not fatal (a real web server may own :80).
	if cfg.HTTPDecoyPort > 0 {
		go s.startHTTPServer(cfg.HTTPDecoyPort, NewPreAuth(s.Authed))
	}
	return bound, nil
}

// CertName is the name in the self-signed certificate: the domain, else the
// first configured TLS server name, else the persona's default.
func CertName(cfg *config.AppConfig) string {
	if cfg.Domain != "" {
		return cfg.Domain
	}
	for _, ml := range cfg.Mimics {
		if ml.ServerName != "" {
			return ml.ServerName
		}
	}
	return ""
}

// startHTTPServer runs the plaintext :80 endpoint with the Apache-shaped
// responder: ACME HTTP-01 challenges, then either a 301 redirect to HTTPS (domain
// configured) or the persona's default site.
func (s *Server) startHTTPServer(port int, pre *netx.PreAuth) {
	cfg := s.Cfg
	addr := fmt.Sprintf(":%d", port)
	ln, err := netx.ListenPublic("tcp", addr)
	if err != nil {
		// Something already owns :80 (a real web server) — that is fine, leave it be.
		slog.Warn("HTTP :80 not served", "addr", addr, "err", err)
		return
	}
	s.track(ln)
	var acme http.Handler
	if s.CertMgr.ACMEConfigured() {
		acme = s.CertMgr.HTTPChallengeHandler(http.NotFoundHandler())
	}
	serve := DecoyProfile(cfg).HTTPPortHandler(cfg.DecoyStyle, cfg.Domain, acme)
	slog.Info("HTTP :80 active", "addr", addr, "style", cfg.DecoyStyle, "acme", s.CertMgr.ACMEConfigured())
	netx.AcceptLoop(ln, "http", func(c net.Conn) {
		release := pre.Admit(netx.SourceKey(PeerIP(c)), c)
		go func() {
			defer release()
			serve(c)
		}()
	})
}

// DecoyProfile is the per-install identity of the web and mail decoys.
func DecoyProfile(cfg *config.AppConfig) mimic.DecoyProfile {
	return mimic.NewDecoyProfile(cfg.AuthToken).WithHost(cfg.Domain)
}

// personaHost is the server name the decoys announce (Apache's ServerName,
// Postfix's myhostname).
func personaHost(cfg *config.AppConfig) string {
	return mimic.MailHost(CertName(cfg))
}

// PeerIP is the address of c's peer without the port.
func PeerIP(c net.Conn) string {
	h, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return h
}

// BindMimicListener binds one mimic's port. Dual-stack listen (":port") so a peer
// can reach us over IPv4 or IPv6. A listener behind a front proxy binds its local
// port on the proxy-facing address instead (cfg.FrontProxy; SSH is never proxied,
// there is no SNI to route on).
func BindMimicListener(cfg *config.AppConfig, ml config.MimicListener) (net.Listener, string, bool, error) {
	listenAddr := fmt.Sprintf(":%d", ml.Port)
	local, proxied := cfg.FrontProxyLocal(ml.Type)
	if proxied {
		listenAddr = net.JoinHostPort(cfg.FrontProxyBind(), strconv.Itoa(local))
	}
	listener, err := netx.ListenPublic("tcp", listenAddr)
	// A local port behind the proxy can be held for a moment by an outgoing loopback
	// connection that took it as its source port: retry briefly before giving up.
	for i := 0; err != nil && proxied && i < proxiedBindRetries; i++ {
		time.Sleep(proxiedBindBackoff)
		listener, err = netx.ListenPublic("tcp", listenAddr)
	}
	return listener, listenAddr, proxied, err
}

// ServeListener accepts connections of one mimic listener.
func (s *Server) ServeListener(ml config.MimicListener, m mimic.ServerMimic, listener net.Listener, listenAddr string, proxied bool, pre *netx.PreAuth) {
	cfg := s.Cfg
	// Behind a front proxy that sends the PROXY protocol, take the real client address
	// from its header and drop anything that did not come through the proxy.
	requireProxy := proxied && cfg.ProxyProtocol
	if sm, ok := m.(*mimic.SSHMimic); ok && proxied && !requireProxy {
		// Every peer, the hub included, arrives from the forwarder's address:
		// scoring it would refuse the hub's pipes along with the scanners.
		sm.Penalty = nil
	}
	// Native SNI pass-through (opt-in): only on a listener that owns its public port.
	var router *sniRouter
	if !proxied {
		router = newSNIRouter(cfg, ml.Type, m)
	}
	slog.Info("mimic listener active", "type", ml.Type, "addr", listenAddr, "proxy_protocol", requireProxy, "sni_passthrough", router != nil)

	netx.AcceptLoop(listener, ml.Type, func(conn net.Conn) {
		// Behind a proxy without the PROXY protocol every peer is the proxy itself:
		// they all count as one source there.
		key := netx.SourceKey(PeerIP(conn))
		if proxied && !requireProxy {
			key = ""
		}
		release := pre.Admit(key, conn)
		switch {
		case requireProxy:
			go func(conn net.Conn) {
				c, err := proxyproto.Accept(conn, ProxyHeaderTimeout)
				if err != nil {
					release()
					slog.Debug("dropped a connection without a PROXY header", "type", ml.Type, "err", err)
					conn.Close()
					return
				}
				s.HandleConn(c, conn, m, ml.Type, release)
			}(conn)
		case router != nil:
			go router.handle(s, conn, m, ml.Type, release)
		default:
			go s.HandleConn(conn, conn, m, ml.Type, release)
		}
	})
}

// BuildMimic constructs the server-side camouflage for a listener.
func (s *Server) BuildMimic(ml config.MimicListener) (mimic.ServerMimic, error) {
	cfg := s.Cfg
	// Per-install decoy identity (server version / date / ETag), seeded from the
	// secret token so the web decoy is not byte-identical across the fleet.
	decoy := DecoyProfile(cfg)
	host := personaHost(cfg)
	tlsMimic := func(d func(net.Conn)) *mimic.TLSMimic {
		return &mimic.TLSMimic{
			Token:          cfg.AuthToken,
			Keys:           s.Keys,
			MoreKeys:       s.MoreKeys,
			Unmarked:       s.OnUnmarked,
			Filter:         s.Filter,
			GetCertificate: s.CertMgr.GetCertificate,
			NextProtos:     s.CertMgr.NextProtos(),
			ExtraALPN:      s.CertMgr.ALPNFor,
			DecoyAddr:      ml.Decoy, // "" -> built-in persona decoy
			Decoy:          d,
			Compat:         s.Compat,
		}
	}
	switch ml.Type {
	case "tls", "https-alt":
		// Implicit TLS web ports: the persona's web site, and Apache's answer to
		// plain HTTP sent to a TLS port. These present the real (ACME) cert when a
		// domain is configured.
		t := tlsMimic(decoy.WebDecoyFor(cfg.DecoyStyle))
		t.PlainHTTP = decoy.PlainHTTPFor(cfg.DecoyStyle)
		return t, nil
	case "smtps":
		// Implicit-TLS submission (465): Postfix greets right after the handshake.
		t := tlsMimic(mimic.SMTPSDecoy(host))
		t.GreetAfter = mimic.MailGreetAfter
		return t, nil
	case "imaps":
		// Implicit-TLS IMAP (993): Dovecot greets right after the handshake.
		t := tlsMimic(mimic.IMAPSDecoy)
		t.GreetAfter = mimic.MailGreetAfter
		return t, nil
	case "docker", "grafana", "prometheus":
		// Go programs in real life (registry :5000, Grafana :3000, Prometheus :9090):
		// their decoy pages, and Go's own answer to plain HTTP on a TLS port.
		d := map[string]func(net.Conn){
			"docker": mimic.ServeDockerRegistry, "grafana": mimic.ServeGrafana, "prometheus": mimic.ServePrometheus,
		}[ml.Type]
		t := tlsMimic(d)
		t.PlainHTTP = mimic.ServeGoPlainHTTPOnTLS
		return t, nil
	case "cpanel", "whm", "webmail":
		// cpsrvd panel personas on :2083 / :2087 / :2096 — implicit TLS; an unauthorized
		// probe gets the matching cPanel/WHM/Webmail login (same cpsrvd template).
		cpsrvdDecoy := map[string]func(net.Conn){
			"cpanel": mimic.ServeCPanel, "whm": mimic.ServeWHM, "webmail": mimic.ServeWebmail,
		}[ml.Type]
		return tlsMimic(cpsrvdDecoy), nil
	case "directadmin":
		// The DirectAdmin panel persona on :2222. It presents the real (ACME) cert
		// when a domain is configured — exactly like a well-run panel with a hostname
		// certificate — and falls back to self-signed otherwise (also authentic for a
		// default DirectAdmin install). The decoy for unauthorized probes is the
		// DirectAdmin login; an operator running a real panel can set ml.Decoy to
		// proxy to it for perfect fidelity.
		return tlsMimic(mimic.ServeDirectAdminPanel), nil
	case "smtp", "imap", "postgres", "mysql":
		// STARTTLS family: a plaintext protocol prologue upgrades to the same TLS
		// mimic. smtp/imap look like a mail server negotiating STARTTLS; postgres/
		// mysql look like a database negotiating SSL, then TLS. Non-clients are
		// answered in that protocol before and after TLS.
		t := tlsMimic(nil)
		t.AuthTimeout = mimic.StartTLSSilence(ml.Type)
		return &mimic.StartTLSMimic{Proto: ml.Type, Host: host, Seed: cfg.AuthToken, TLS: t}, nil
	default: // "ssh"
		sshDecoy := ml.Decoy
		if sshDecoy == "" {
			sshDecoy = fmt.Sprintf("127.0.0.1:%d", cfg.DecoyPort)
		}
		// Mirror the real sshd banner so a genuine SSH client routed to the decoy
		// completes key exchange; kept fresh across boot races / sshd upgrades.
		banner := newDecoyBannerMirror(sshDecoy)
		return &mimic.SSHMimic{Token: cfg.AuthToken, Keys: s.Keys, MoreKeys: s.MoreKeys, Filter: s.Filter, DecoyAddr: sshDecoy, Banner: banner.get, Compat: s.Compat,
			Penalty: s.sshPenaltyFor(sshDecoy)}, nil
	}
}

// decoyBannerMirror holds the real sshd banner and keeps it up to date. SSH binds
// the server banner into its key-exchange hash, so the server must present the
// exact banner the decoy sshd will use, or admin logins through the decoy break.
type decoyBannerMirror struct {
	v atomic.Value // string
}

func newDecoyBannerMirror(addr string) *decoyBannerMirror {
	m := &decoyBannerMirror{}
	m.v.Store("")
	// Best-effort synchronous first fetch so the common case (sshd already up) has
	// the banner ready before we accept connections.
	if b, err := mimic.FetchRealSSHBanner(addr); err == nil && b != "" {
		m.v.Store(b)
		slog.Info("mirroring decoy SSH banner")
	} else {
		slog.Warn("decoy SSH banner not available yet; retrying in background", "decoy", addr)
	}
	go m.refreshLoop(addr)
	return m
}

// get returns the current mirrored banner ("" -> the handshake will synthesize one).
func (m *decoyBannerMirror) get() string {
	s, _ := m.v.Load().(string)
	return s
}

func (m *decoyBannerMirror) refreshLoop(addr string) {
	// Retry quickly until we have a banner (covers sshd coming up after us on boot).
	for m.get() == "" {
		time.Sleep(3 * time.Second)
		if b, err := mimic.FetchRealSSHBanner(addr); err == nil && b != "" {
			m.v.Store(b)
			slog.Info("mirroring decoy SSH banner")
			break
		}
	}
	// Then refresh slowly to follow sshd restarts/upgrades.
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		if b, err := mimic.FetchRealSSHBanner(addr); err == nil && b != "" {
			m.v.Store(b)
		}
	}
}

// HandleConn runs the mimic handshake, diverts unauthorized probes to the mimic's
// decoy, or hands the authenticated pipe to OnPipe. label is the configured listener
// type (ssh/tls/smtp/imap/smtps/imaps); it is used for logging so implicit-TLS
// variants are distinguished from plain tls, which share the same underlying mimic
// and Name(). release frees the pre-auth slot; it is called once the peer
// authenticates, is handed to the real sshd, or the decoy dialogue ends. raw is the
// accepted TCP connection under conn (which may carry a PROXY header or a peeked
// prefix).
func (s *Server) HandleConn(conn, raw net.Conn, m mimic.ServerMimic, label string, release func()) {
	defer release()
	clientIP, _, _ := net.SplitHostPort(conn.RemoteAddr().String())

	// 1. Camouflage + authenticate. On failure we receive a replay conn carrying
	// the exact bytes the peer sent, to forward to the decoy backend.
	secureConn, replayConn, err := m.Accept(conn)
	if err != nil {
		// A wrong credential, a replayed handshake, or a probe not speaking our
		// protocol. Route it to the decoy so the port looks like a real service
		// (no ban, uniform behavior).
		slog.Debug("unauthorized peer", "client_ip", clientIP, "mimic", label, "err", err)
		if replayConn == nil {
			return // already answered in the protocol and closed
		}
		if _, ok := m.(*mimic.SSHMimic); ok {
			release() // the real sshd applies its own limits (MaxStartups)
		}
		m.ProxyDecoy(replayConn)
		return
	}
	release()
	s.OnPipe(Pipe{Conn: secureConn, Raw: raw, ClientIP: clientIP, Label: label})
}

// Trust marks clientIP's source as one that authenticated: its pending connections
// are evicted last.
func (s *Server) Trust(clientIP string) {
	if s.Authed != nil {
		s.Authed.Add(netx.SourceKey(clientIP))
	}
}

// KeepTrusted renews the trust of key every so often while session lives (trust
// lasts an hour), so a peer with long-lived pipes stays exempt from eviction and
// from the SSH penalty, not only for an hour after it logged in.
func KeepTrusted(session *yamux.Session, trust *netx.TrustSet, key string, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-session.CloseChan():
			return
		case <-t.C:
			trust.Add(key)
		}
	}
}
