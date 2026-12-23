package relay

import (
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/inbound"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

// Where the daemon keeps things. The sandboxed service may write only its state
// directory (systemd's StateDirectory=hedioum), the certificate cache and the users
// directory; the configuration it runs from is read-only to it.
var (
	StateDir = "/var/lib/hedioum"
	certDir  = "/etc/hedioum/tls"
)

// StatusPath is where the daemon leaves its status for the "status" command.
func StatusPath() string { return filepath.Join(StateDir, "relay-status.json") }

// statusEvery is how often the status snapshot is written.
const statusEvery = 10 * time.Second

// pipeIdleTimeout closes an app pipe that received nothing for this long (the apps
// ping each pipe every 20-45 s), as a foreign does.
const pipeIdleTimeout = 150 * time.Second

// Start runs the relay daemon for cfg (role "relay") and blocks until the process
// is told to stop. It returns an error, without blocking, when no mimic listener
// could bind or there is no upstream.
func Start(cfg *config.AppConfig, version string) error {
	stop, err := launch(cfg, version, StateDir, certDir, defaultSyncTiming)
	if err != nil {
		return err
	}
	sysutil.WaitForTerminationSignal()
	stop()
	return nil
}

// launch starts everything Start runs and returns how to stop it.
func launch(cfg *config.AppConfig, version, stateDir, certDir string, timing syncTiming) (func(), error) {
	if len(cfg.ForeignNodes) == 0 {
		return nil, fmt.Errorf("the relay has no upstream foreign; add one with relay-add-upstream")
	}
	slog.Info("relay starting", "mimics", len(cfg.Mimics), "upstreams", len(cfg.ForeignNodes), "domain", cfg.Domain)

	certMgr, err := tlscert.NewCertManager(certDir, cfg.Domain, cfg.ACMEEmail, inbound.CertName(cfg))
	if err != nil {
		return nil, fmt.Errorf("certificate manager: %w", err)
	}
	filter, err := securestream.OpenReplayFilter(filepath.Join(stateDir, "replay"), 0)
	if err != nil {
		slog.Warn("replay journal unavailable; replay protection is in memory only until the next restart", "err", err)
	}
	apacheVer, mysqlVer := mimic.DetectHost()
	slog.Info("decoy software versions", "apache", apacheVer, "mysql", mysqlVer)

	r := New(cfg.AuthToken)
	r.timing = timing
	hubs := pool.NewHubManager()
	dialers := map[string]*ingress.UpstreamDialer{}
	for _, node := range cfg.ForeignNodes {
		d := ingress.NewUpstreamDialer(node)
		dialers[node.Alias] = d
		hubs.RegisterRelayNode(node, d.Dial())
		alias := node.Alias
		open := func(udp bool, user string) (net.Conn, error) {
			if udp {
				return hubs.GetStreamUDPFor(alias, user)
			}
			return hubs.GetStreamTCPFor(alias, user)
		}
		r.AddUpstream(alias, open, cachePath(stateDir, alias), func(n int) {
			hubs.SetUDPSize(alias, pool.RelayUDPPipes(n), pool.RelayUDPMax)
		})
		slog.Info("relay upstream", "upstream", alias, "endpoints", len(node.Endpoints), "adaptive_cap", node.AdaptiveMbps,
			"min", node.MinConnections, "max", node.MaxConnections)
	}

	trust := netx.NewTrustSet()
	srv := &inbound.Server{
		Cfg: cfg, Keys: r.Keys, Filter: filter, CertMgr: certMgr,
		// Hubs and apps of v0.11 and older never dial a relay: no grace for them.
		Compat: mimic.NewCompat("off", ""),
		Authed: trust,
		OnPipe: func(p inbound.Pipe) { r.servePipeConn(p, trust) },
		// A login with an unknown key may be a user added on the foreign a moment ago:
		// it waits briefly for a sync. Other strangers (scanners, real SSH and web
		// clients) never ask for one, so they cannot hold the next sync back.
		MoreKeys: r.WaitKeys,
		// On smtps and imaps a hello whose mark the relay does not know goes to the mail
		// decoy before any login (it greets first): ask for new keys then, no wait.
		OnUnmarked: r.Poke,
	}
	if _, err := srv.Start(); err != nil {
		hubs.Close()
		return nil, err
	}

	stop := make(chan struct{})
	r.Run(stop)
	statusPath := filepath.Join(stateDir, filepath.Base(StatusPath()))
	go func() {
		snap := func() {
			st := r.Snapshot(version, func(name string) PoolStats {
				s := hubs.GetStats(name)
				ps := PoolStats{Active: s.ActiveConns, Draining: s.DrainingConns, Mbps: s.TotalMbps}
				for _, e := range dialers[name].Endpoints() {
					ps.Endpoints = append(ps.Endpoints, EndpointStatus{Mimic: e.Mimic, Target: e.Target, Worked: e.Worked, Reason: e.Reason, RTTms: e.RTT.Milliseconds()})
				}
				return ps
			})
			if err := WriteStatus(statusPath, st); err != nil {
				slog.Debug("relay: status not written", "err", err)
			}
		}
		t := time.NewTicker(statusEvery)
		defer t.Stop()
		for {
			snap()
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
	return func() { close(stop); srv.Close(); hubs.Close() }, nil
}

// servePipeConn turns an authenticated app connection into a yamux session and
// serves it.
func (r *Relay) servePipeConn(p inbound.Pipe, trust *netx.TrustSet) {
	key := mimic.KeyOf(p.Conn)
	if _, ok := r.lookup(key); !ok {
		p.Conn.Close()
		return
	}
	src := netx.SourceKey(p.ClientIP)
	trust.Add(src)
	netx.SetKeepAlive(p.Raw) // an app's pipe: the tunnel's keep-alive from now on

	yc := yamux.DefaultConfig()
	yc.EnableKeepAlive = false // the apps run their own randomized heartbeat
	yc.MaxStreamWindowSize = 4 * 1024 * 1024
	yc.StreamCloseTimeout = 3 * time.Minute
	sess, err := yamux.Server(netx.CoalesceYamux(netx.IdleTimeout(p.Conn, pipeIdleTimeout)), yc)
	if err != nil {
		p.Conn.Close()
		return
	}
	go inbound.KeepTrusted(sess, trust, src, 10*time.Minute)
	go r.ServePipe(sess, key, p.ClientIP)
}

// CachePath is where the relay keeps the user list of upstream alias.
func CachePath(alias string) string { return cachePath(StateDir, alias) }
