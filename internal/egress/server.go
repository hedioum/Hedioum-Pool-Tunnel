package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/proxyproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

const (
	dialTimeout = 10 * time.Second

	egressIPv4 = "ipv4"
	egressIPv6 = "ipv6"
	egressDual = "dual"
)

const tlsCertDir = "/etc/hedioum/tls"

// Egress dial policy, set once at StartForeignDaemon. Default is IPv4-only egress
// so a misconfiguration can never leak the server's IPv6 identity.
var (
	egressMode   = egressIPv4
	egressBindIP net.IP // optional source IP to bind

	// dialControl, when set, adjusts outgoing sockets before they connect. Only the
	// e2e build sets it (see dialcontrol_e2e.go); it is nil in every release.
	dialControl func(network, address string, c syscall.RawConn) error
)

// replayJournalPath keeps the replay filter across restarts (systemd's
// StateDirectory=hedioum).
var replayJournalPath = "/var/lib/hedioum/replay"

// legacyHubPath keeps when a hub of v0.11 or older last authenticated, so the
// grace for such hubs ends a week later even across restarts (mimic.Compat).
var legacyHubPath = "/var/lib/hedioum/legacy-hub"

// trustRefresh is how often a living pipe renews its source's trust (which
// lasts an hour), so a hub with long-lived pipes stays exempt from eviction
// and from the SSH penalty, not only for an hour after it logged in.
var trustRefresh = 10 * time.Minute

func keepTrusted(session *yamux.Session, key string) {
	t := time.NewTicker(trustRefresh)
	defer t.Stop()
	for {
		select {
		case <-session.CloseChan():
			return
		case <-t.C:
			authedSources.Add(key)
		}
	}
}

// sshdExemptDropIn is the drop-in that exempts loopback from sshd's
// per-source penalties (sysutil.ExemptLoopbackFromSSHDPenalties). When it is
// in place, the SSH mimic scores strangers per source itself.
var sshdExemptDropIn = "/etc/ssh/sshd_config.d/00-hedioum-decoy.conf"

var sshPenalty = mimic.NewSSHPenalty(func(key string) bool { return authedSources.Has(key) })

// sshPenaltyFor returns the per-source penalty table for an SSH mimic that
// forwards to decoy, when that decoy is the local sshd with the loopback
// exemption in place (it then cannot penalize by source itself).
func sshPenaltyFor(decoy string) *mimic.SSHPenalty {
	host, _, err := net.SplitHostPort(decoy)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil
	}
	if _, err := os.Stat(sshdExemptDropIn); err != nil {
		return nil
	}
	return sshPenalty
}

// MarkFreshInstall records that this foreign was set up with a new token, so no
// hub of v0.11 or older can be using it: legacy_hubs "auto" then starts without
// the grace for old hubs.
func MarkFreshInstall() error { return mimic.MarkNoLegacyHubs(legacyHubPath) }

// compat is the process's legacy-hub state, shared by all listeners.
var compat *mimic.Compat

// preAuthBudget is each listener's budget of connections that have not
// authenticated yet (handshake, auth, decoy dialogue). Above it a new connection
// evicts an old one of the heaviest source (netx.PreAuth); it is never refused,
// so holding many idle connections cannot lock a hub out of a port.
const preAuthBudget = 1024

// authedSources lists the sources that authenticated recently, across every
// listener: their pending connections are evicted last.
var authedSources = netx.NewTrustSet()

func newPreAuth() *netx.PreAuth { return netx.NewPreAuth(preAuthBudget, authedSources) }

// StartForeignDaemon boots the egress: one camouflage listener per configured
// mimic (SSH, TLS, ...), all feeding the same tunnel core. It returns an error,
// without blocking, when not a single mimic listener could bind, so the service
// fails visibly instead of running with no listener.
func StartForeignDaemon(cfg *config.AppConfig) error {
	// Apply the egress dial policy (how we reach the open internet).
	if cfg.EgressIPMode != "" {
		egressMode = cfg.EgressIPMode
	}
	if cfg.EgressBindIP != "" {
		egressBindIP = net.ParseIP(cfg.EgressBindIP)
	}
	if err := configureUpstream(cfg); err != nil {
		return err
	}
	if egressUpstream != "" {
		slog.Info("egress hands traffic to a SOCKS5 upstream (egress_bind_ip no longer applies)", "upstream", egressUpstream, "names", egressUpstreamNames)
	}
	slog.Info("egress starting", "egress_mode", egressMode, "mimics", len(cfg.Mimics), "decoy_style", cfg.DecoyStyle, "domain", cfg.Domain)

	// One certificate manager for the whole daemon: a real Let's Encrypt cert (ACME)
	// when a domain is configured, otherwise self-signed. Shared by all TLS-family
	// listeners so there is a single ACME account/cache.
	certMgr, err := tlscert.NewCertManager(tlsCertDir, cfg.Domain, cfg.ACMEEmail, certName(cfg))
	if err != nil {
		return fmt.Errorf("certificate manager: %w", err)
	}

	// One replay filter is shared across listeners (SSH salts and TLS nonces are
	// distinct high-entropy values). It is journaled to disk so a restart does not
	// forget the salts of the last 24 h.
	replayFilter, err := securestream.OpenReplayFilter(replayJournalPath, 0)
	if err != nil {
		slog.Warn("replay journal unavailable; replay protection is in memory only until the next restart", "path", replayJournalPath, "err", err)
	}

	// The decoys name the host's own Apache/MySQL versions; look them up before
	// the first probe arrives.
	apacheVer, mysqlVer := mimic.DetectHost()
	slog.Info("decoy software versions", "apache", apacheVer, "mysql", mysqlVer)

	masterKey = cfg.AuthToken
	userList, err := config.LoadUsers()
	if err == nil {
		err = config.ValidateUsers(masterKey, userList)
	}
	if err != nil {
		// The owner and the hubs still get in; the users wait for a usable file.
		slog.Error("the users file cannot be used; only the owner's key works until it is fixed", "path", config.UsersPath(), "err", err)
		userList = nil
	}
	accounts = users.New(masterKey, userList, usagePath())
	stopAccounts := make(chan struct{})
	accountsDone := make(chan struct{})
	go func() { accounts.Run(stopAccounts); close(accountsDone) }()
	go watchUsers(config.UsersPath())
	startRelays(cfg)
	if len(userList) > 0 {
		slog.Info("users with keys of their own", "count", len(userList))
	}

	compat = mimic.NewCompat(cfg.LegacyHubs, legacyHubPath)
	slog.Info("grace for hubs of v0.11 and older", "legacy_hubs", cfg.LegacyHubs, "active", compat.Grace())

	bound := 0
	for _, ml := range cfg.Mimics {
		m, err := buildServerMimic(cfg, ml, replayFilter, certMgr)
		if err != nil {
			slog.Error("failed to build mimic", "type", ml.Type, "err", err)
			continue
		}
		ln, addr, proxied, err := bindMimicListener(cfg, ml)
		if err != nil {
			slog.Error("failed to bind mimic listener", "type", ml.Type, "addr", addr, "err", err)
			continue
		}
		bound++
		go serveMimicListener(cfg, ml, m, ln, addr, proxied, newPreAuth())
	}
	if bound == 0 {
		return fmt.Errorf("none of the %d mimic listeners could bind", len(cfg.Mimics))
	}

	// Plaintext :80 server: serves the ACME HTTP-01 challenge, redirects to HTTPS
	// when a domain is set, and otherwise answers with the persona's default page —
	// so the box looks like an ordinary web host to IP-reputation scanners. A bind
	// failure here is not fatal (a real web server may own :80).
	if cfg.HTTPDecoyPort > 0 {
		go startHTTPServer(cfg.HTTPDecoyPort, certMgr, cfg, newPreAuth())
	}

	sysutil.WaitForTerminationSignal() // block until terminated (see helper)
	close(stopAccounts)
	<-accountsDone // the usage of the last minute is saved
	return nil
}

// certName is the name in the self-signed certificate: the domain, else the
// first configured TLS server name, else the persona's default.
func certName(cfg *config.AppConfig) string {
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
func startHTTPServer(port int, certMgr *tlscert.CertManager, cfg *config.AppConfig, pre *netx.PreAuth) {
	addr := fmt.Sprintf(":%d", port)
	ln, err := netx.ListenPublic("tcp", addr)
	if err != nil {
		// Something already owns :80 (a real web server) — that is fine, leave it be.
		slog.Warn("HTTP :80 not served", "addr", addr, "err", err)
		return
	}
	var acme http.Handler
	if certMgr.ACMEConfigured() {
		acme = certMgr.HTTPChallengeHandler(http.NotFoundHandler())
	}
	serve := decoyProfile(cfg).HTTPPortHandler(cfg.DecoyStyle, cfg.Domain, acme)
	slog.Info("HTTP :80 active", "addr", addr, "style", cfg.DecoyStyle, "acme", certMgr.ACMEConfigured())
	netx.AcceptLoop(ln, "http", func(c net.Conn) {
		release := pre.Admit(netx.SourceKey(peerIP(c)), c)
		go func() {
			defer release()
			serve(c)
		}()
	})
}

// decoyProfile is the per-install identity of the web and mail decoys.
func decoyProfile(cfg *config.AppConfig) mimic.DecoyProfile {
	return mimic.NewDecoyProfile(cfg.AuthToken).WithHost(cfg.Domain)
}

// personaHost is the server name the decoys announce (Apache's ServerName,
// Postfix's myhostname).
func personaHost(cfg *config.AppConfig) string {
	return mimic.MailHost(certName(cfg))
}

func peerIP(c net.Conn) string {
	h, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		return c.RemoteAddr().String()
	}
	return h
}

// proxyHeaderTimeout bounds how long a connection from the front proxy may take to send
// its PROXY header.
const proxyHeaderTimeout = 5 * time.Second

// proxiedBindRetries x proxiedBindBackoff is how long a front-proxied listener keeps
// trying to bind its local port.
const (
	proxiedBindRetries = 10
	proxiedBindBackoff = 500 * time.Millisecond
)

// bindMimicListener binds one mimic's port. Dual-stack listen (":port") so an
// Iran hub can reach us over IPv4 or IPv6. A listener behind a front proxy binds
// its local port on the proxy-facing address instead (cfg.FrontProxy; SSH is
// never proxied, there is no SNI to route on).
func bindMimicListener(cfg *config.AppConfig, ml config.MimicListener) (net.Listener, string, bool, error) {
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

// serveMimicListener accepts connections of one mimic listener.
func serveMimicListener(cfg *config.AppConfig, ml config.MimicListener, m mimic.ServerMimic, listener net.Listener, listenAddr string, proxied bool, pre *netx.PreAuth) {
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
		key := netx.SourceKey(peerIP(conn))
		if proxied && !requireProxy {
			key = ""
		}
		release := pre.Admit(key, conn)
		switch {
		case requireProxy:
			go func(conn net.Conn) {
				c, err := proxyproto.Accept(conn, proxyHeaderTimeout)
				if err != nil {
					release()
					slog.Debug("dropped a connection without a PROXY header", "type", ml.Type, "err", err)
					conn.Close()
					return
				}
				handleIncomingConnection(c, conn, m, ml.Type, release)
			}(conn)
		case router != nil:
			go router.handle(conn, m, ml.Type, release)
		default:
			go handleIncomingConnection(conn, conn, m, ml.Type, release)
		}
	})
}

// buildServerMimic constructs the server-side camouflage for a listener.
func buildServerMimic(cfg *config.AppConfig, ml config.MimicListener, filter *securestream.ReplayFilter, certMgr *tlscert.CertManager) (mimic.ServerMimic, error) {
	// Per-install decoy identity (server version / date / ETag), seeded from the
	// secret token so the web decoy is not byte-identical across the fleet.
	decoy := decoyProfile(cfg)
	host := personaHost(cfg)
	tlsMimic := func(d func(net.Conn)) *mimic.TLSMimic {
		return &mimic.TLSMimic{
			Token:          cfg.AuthToken,
			Keys:           accounts.Keys,
			Filter:         filter,
			GetCertificate: certMgr.GetCertificate,
			NextProtos:     certMgr.NextProtos(),
			ExtraALPN:      certMgr.ALPNFor,
			DecoyAddr:      ml.Decoy, // "" -> built-in persona decoy
			Decoy:          d,
			Compat:         compat,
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
		return &mimic.SSHMimic{Token: cfg.AuthToken, Keys: accounts.Keys, Filter: filter, DecoyAddr: sshDecoy, Banner: banner.get, Compat: compat,
			Penalty: sshPenaltyFor(sshDecoy)}, nil
	}
}

// decoyBannerMirror holds the real sshd banner and keeps it up to date. SSH binds
// the server banner into its key-exchange hash, so the egress must present the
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

// handleIncomingConnection runs the mimic handshake, diverts unauthorized probes
// to the mimic's decoy, or establishes the Yamux tunnel.
// label is the configured listener type (ssh/tls/smtp/imap/smtps/imaps); it is
// used for logging so implicit-TLS variants are distinguished from plain tls,
// which share the same underlying mimic and Name(). release frees the pre-auth
// slot; it is called once the peer authenticates, is handed to the real sshd,
// or the decoy dialogue ends.
// raw is the accepted TCP connection under conn (which may carry a PROXY
// header or a peeked prefix).
func handleIncomingConnection(conn, raw net.Conn, m mimic.ServerMimic, label string, release func()) {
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
	// Whose pipe this is. A key removed between the handshake and now is a stranger.
	var session *yamux.Session
	var closing sync.Mutex
	acct := accounts.Open(mimic.KeyOf(secureConn), clientIP, func() {
		closing.Lock()
		defer closing.Unlock()
		if session != nil {
			session.Close()
		} else {
			secureConn.Close()
		}
	})
	if acct == nil {
		secureConn.Close()
		return
	}
	authedSources.Add(netx.SourceKey(clientIP))
	learnDirectHost(raw.LocalAddr())
	netx.SetKeepAlive(raw) // a hub's pipe: the tunnel's keep-alive from now on

	// 2. Elevate the authenticated, decrypted connection to a Yamux server.
	yamuxCfg := yamux.DefaultConfig()
	yamuxCfg.EnableKeepAlive = false // Hub handles custom randomized keep-alives
	yamuxCfg.MaxStreamWindowSize = 4 * 1024 * 1024
	yamuxCfg.StreamCloseTimeout = 3 * time.Minute

	closing.Lock()
	s, err := yamux.Server(netx.CoalesceYamux(netx.IdleTimeout(acct.Conn(secureConn), pipeIdleTimeout)), yamuxCfg)
	session = s
	closing.Unlock()
	if err != nil {
		acct.Close()
		secureConn.Close()
		return
	}
	go keepTrusted(session, netx.SourceKey(clientIP))

	slog.Debug("authentic hub connection established", "client_ip", clientIP, "mimic", label, "user", acct.User())

	// 3. Accept logical streams from the Hub and route them to the open internet
	go func() {
		handleYamuxSession(session, acct)
		acct.Close()
	}()
}

// handleYamuxSession accepts individual user streams multiplexed over the single physical link.
func handleYamuxSession(session *yamux.Session, acct *users.Session) {
	// Bound the streams one session may hold open: each can buffer up to the
	// receive window, so an unbounded count is unbounded memory.
	slots := make(chan struct{}, maxStreamsPerSession)
	for first := true; ; first = false {
		stream, err := session.AcceptStream()
		if err != nil {
			// Physical connection died or closed
			session.Close()
			return
		}
		if first {
			// Apps of v0.13+ name their device on the first stream. It is read here,
			// before any other stream is served, so the device is known when the
			// limits are checked; a stream of another type goes on as usual.
			_ = stream.SetReadDeadline(time.Now().Add(streamHeaderTimeout))
			streamType, err := tunproto.ReadStreamType(stream)
			if err != nil {
				stream.Close()
				continue
			}
			if streamType == tunproto.StreamDevice {
				id := make([]byte, tunproto.DeviceIDLen)
				if _, err := io.ReadFull(stream, id); err == nil {
					acct.SetDevice(id)
				}
				stream.Close()
				continue
			}
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				serveStream(stream, streamType, acct)
			}()
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			slog.Debug("stream cap reached on a session; refusing a stream", "cap", maxStreamsPerSession)
			stream.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			handleLogicalStream(stream, acct)
		}()
	}
}

// pipeIdleTimeout closes a hub pipe that received nothing for this long: every
// hub (v0.11 included) pings each pipe every 20-45 s, so silence this long means
// the hub or the path is gone and its streams can be freed.
const pipeIdleTimeout = 150 * time.Second

// maxStreamsPerSession caps concurrent logical streams on one pipe. The hub
// spreads streams over its pool of pipes, so this is far above normal use.
const maxStreamsPerSession = 2048

// streamHeaderTimeout bounds reading a new stream's type and target.
const streamHeaderTimeout = 30 * time.Second

// handleLogicalStream dispatches a logical stream on its leading type byte:
// TCP CONNECT is piped to the internet; UDP ASSOCIATE is relayed as datagrams.
//
// acct is the pipe's user (nil = the owner). A user who may not use the server right
// now (expired, out of traffic, ...) gets every stream closed except the questions
// about the server and about the account, so the app can say why.
func handleLogicalStream(stream net.Conn, acct *users.Session) {
	defer stream.Close()

	_ = stream.SetReadDeadline(time.Now().Add(streamHeaderTimeout))
	streamType, err := tunproto.ReadStreamType(stream)
	if err != nil {
		return
	}
	serveStream(stream, streamType, acct)
}

// serveStream serves a logical stream whose type byte has been read; the header
// deadline is still set.
func serveStream(stream net.Conn, streamType byte, acct *users.Session) {
	defer stream.Close()
	if acct.Relay() != "" {
		serveRelayStream(stream, streamType, acct)
		return
	}
	switch streamType {
	case tunproto.StreamVersion:
		_ = stream.SetReadDeadline(time.Time{})
		handleVersionStream(stream)
		return
	case tunproto.StreamAccount:
		_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
		_ = tunproto.WriteJSON(stream, acct.Account())
		return
	case tunproto.StreamAdmin:
		if acct.Owner() {
			handleAdminStream(stream)
		}
		return
	}
	if st := acct.Allow(); st != users.OK {
		slog.Debug("stream refused", "user", acct.User(), "reason", st)
		return
	}
	if streamType == tunproto.StreamTCP {
		// The target follows the type byte; the deadline still covers it.
		targetAddr, err := tunproto.ReadTCPTarget(stream)
		if err != nil {
			return
		}
		_ = stream.SetReadDeadline(time.Time{})
		handleTCPStream(stream, targetAddr)
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	switch streamType {
	case tunproto.StreamUDP:
		handleUDPStream(stream)
	case tunproto.StreamSpeedtest:
		handleSpeedtestStream(stream)
	default:
		// Unknown stream type: drop.
	}
}

// handleTCPStream reads the target address and pipes data to the internet.
func handleTCPStream(stream net.Conn, targetAddr string) {

	// SSRF-safe dial: resolve once, vet the address, and dial that exact IP
	// (no second lookup -> no DNS rebinding). Fails closed on resolution errors.
	remoteConn, err := safeDialTarget(targetAddr)
	if err != nil {
		if errors.Is(err, errBlockedTarget) {
			slog.Warn("blocked SSRF attempt (TCP)", "target", targetAddr, "err", err)
		}
		return
	}
	defer remoteConn.Close()

	// 4. Pipe traffic bidirectionally, carrying half-close to the target.
	netx.Relay(stream, remoteConn)
}

// errBlockedTarget marks a target rejected for pointing at a non-global address
// (SSRF attempt), as opposed to an ordinary resolution/dial failure.
var errBlockedTarget = errors.New("blocked non-global target")

// vetted resolves host at most once to a safe, dialable IP of the family allowed
// by the egress mode. It single-sources the SSRF policy for both TCP and UDP:
// dialing the resolved IP (rather than re-resolving) closes the DNS-rebinding
// TOCTOU, and it fails closed on resolution errors. Returns the IP and whether it
// is IPv4.
func vetted(host string) (net.IP, bool, error) {
	ips, err := vetHost(host)
	if err != nil {
		return nil, false, err
	}
	return pickFamily(ips, host)
}

// vetHost applies the SSRF policy to a destination: an IP literal must be a public
// address, and a hostname is resolved once and rejected if ANY answer is non-global
// (defends against split-horizon answers mixing public + internal). It returns the
// vetted addresses. It fails closed on resolution errors.
func vetHost(host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if !isDialableIP(ip) {
			return nil, fmt.Errorf("%w %s", errBlockedTarget, host)
		}
		return []net.IP{ip}, nil
	}

	// Hostname: resolve once; reject the whole target if ANY resolved address is
	// non-global (defends against split-horizon answers mixing public + internal).
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	for _, ip := range ips {
		if !isDialableIP(ip) {
			return nil, fmt.Errorf("%w %s (%s)", errBlockedTarget, host, ip)
		}
	}
	return ips, nil
}

// pickFamily selects a vetted IP honoring the egress family mode. In "dual" and
// the default "ipv4" mode IPv4 is preferred; "ipv6" forces IPv6.
func pickFamily(ips []net.IP, host string) (net.IP, bool, error) {
	var v4, v6 net.IP
	for _, ip := range ips {
		if ip4 := ip.To4(); ip4 != nil {
			if v4 == nil {
				v4 = ip4
			}
		} else if v6 == nil {
			v6 = ip
		}
	}
	switch egressMode {
	case egressIPv6:
		if v6 != nil {
			return v6, false, nil
		}
		return nil, false, fmt.Errorf("no IPv6 address for %s", host)
	case egressDual:
		if v4 != nil {
			return v4, true, nil
		}
		if v6 != nil {
			return v6, false, nil
		}
		return nil, false, fmt.Errorf("no dialable address for %s", host)
	default: // ipv4
		if v4 != nil {
			return v4, true, nil
		}
		return nil, false, fmt.Errorf("no IPv4 address for %s", host)
	}
}

// bindAddrTCP returns the source address to bind, if egressBindIP matches family.
func bindAddrTCP(isV4 bool) *net.TCPAddr {
	if egressBindIP != nil && (egressBindIP.To4() != nil) == isV4 {
		return &net.TCPAddr{IP: egressBindIP}
	}
	return nil
}

// vetTCPHost resolves and vets a TCP target host; a seam for tests that need a
// name without DNS.
var vetTCPHost = vetted

// safeDialTarget vets the TCP target and dials the exact vetted IP, directly or
// through the upstream proxy.
func safeDialTarget(target string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("invalid target %q: %w", target, err)
	}
	if _, err := parsePort(port); err != nil {
		return nil, fmt.Errorf("target %q: %w", target, err)
	}
	ip, isV4, err := vetTCPHost(host)
	if err != nil {
		return nil, err
	}
	if egressUpstream != "" {
		// The proxy gets the vetted address, so it cannot be steered to an internal
		// one by a second resolution. Names only on explicit opt-in (then the proxy
		// must block private ranges itself).
		dst := ip.String()
		if egressUpstreamNames && net.ParseIP(host) == nil {
			dst = host
		}
		return socksDialTCP(egressUpstream, dst, port)
	}
	network := "tcp6"
	if isV4 {
		network = "tcp4"
	}
	d := net.Dialer{Timeout: dialTimeout, LocalAddr: bindAddrTCP(isV4), Control: dialControl}
	return d.Dial(network, net.JoinHostPort(ip.String(), port))
}

// isDialableIP reports whether ip is a public, global unicast internet address
// safe to dial. It blocks loopback, link-local (incl. 169.254.169.254 cloud
// metadata), multicast, unspecified, RFC 1918 private, and RFC 6598 CGNAT
// (100.64.0.0/10, used by some cloud metadata endpoints) addresses.
func isDialableIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() {
		return false // loopback, link-local, multicast, unspecified
	}
	if ip.IsPrivate() {
		return false // 10/8, 172.16/12, 192.168/16, fc00::/7
	}
	for _, n := range deniedNets {
		if n.Contains(ip) {
			return false
		}
	}
	// 6to4 (2002::/16) and Teredo (2001::/32) embed an IPv4 address that a relay
	// may forward to: judge the embedded address.
	if ip4 := embeddedIPv4(ip); ip4 != nil && !isDialableIP(ip4) {
		return false
	}
	return !isOwnAddress(ip)
}

// lookupTimeout bounds one target name resolution.
const lookupTimeout = 5 * time.Second

// deniedNets are special-purpose ranges (RFC 6890 and successors) that are not
// the public internet, beyond what IsGlobalUnicast/IsPrivate already reject.
var deniedNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{
		"0.0.0.0/8",       // "this network"
		"100.64.0.0/10",   // CGNAT / shared address space (some cloud metadata)
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"240.0.0.0/4",     // reserved (incl. 255.255.255.255)
		"64:ff9b::/96",    // NAT64 well-known prefix: maps to any IPv4, internal included
		"64:ff9b:1::/48",  // local-use NAT64
		"100::/64",        // discard-only
		"2001:db8::/32",   // documentation
		"2001:10::/28",    // ORCHID
		"2001:20::/28",    // ORCHIDv2
	} {
		_, n, err := net.ParseCIDR(c)
		if err == nil {
			out = append(out, n)
		}
	}
	return out
}()

// embeddedIPv4 returns the IPv4 address inside a 6to4 or Teredo address.
func embeddedIPv4(ip net.IP) net.IP {
	if ip.To4() != nil || len(ip) != net.IPv6len {
		return nil
	}
	switch {
	case ip[0] == 0x20 && ip[1] == 0x02: // 2002:V4ADDR::/48
		return net.IPv4(ip[2], ip[3], ip[4], ip[5])
	case ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0 && ip[3] == 0: // Teredo: client IPv4 XORed in the last 32 bits
		return net.IPv4(^ip[12], ^ip[13], ^ip[14], ^ip[15])
	}
	return nil
}

// ownAddrs caches this host's interface addresses. Targets on them stay refused
// on purpose: a connection from the host to its own public address goes over
// the loopback interface, which host firewalls (ufw's "-i lo -j ACCEPT")
// accept unconditionally, so a token holder would reach every service bound to
// 0.0.0.0 that the firewall hides from the internet (a database, a panel). A
// panel on the exit server is reached directly, not through its own tunnel.
var ownAddrs struct {
	sync.Mutex
	at   time.Time
	list []net.IP
}

func isOwnAddress(ip net.IP) bool {
	ownAddrs.Lock()
	defer ownAddrs.Unlock()
	if time.Since(ownAddrs.at) > time.Minute {
		ownAddrs.list = ownAddrs.list[:0]
		if addrs, err := net.InterfaceAddrs(); err == nil {
			for _, a := range addrs {
				if n, ok := a.(*net.IPNet); ok {
					ownAddrs.list = append(ownAddrs.list, n.IP)
				}
			}
		}
		ownAddrs.at = time.Now()
	}
	for _, o := range ownAddrs.list {
		if o.Equal(ip) {
			return true
		}
	}
	return false
}
