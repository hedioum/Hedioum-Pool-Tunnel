package egress

import (
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// Relays (v0.14). A relay box ends the apps' pipes, lets them in with the users' own
// keys (which it gets here with StreamRelaySync) and carries each app stream to this
// foreign over a pool of its own, authenticated with the relay's key, behind a
// StreamAs header that names the user and the device. The foreign stays the one place
// that decides: each relayed stream is served as that user's device, with the quota,
// the end date, the device limit and the traffic count of a direct pipe.
//
// A relay's pipe gets the trust of any authenticated pipe (authedSources, renewed
// while it lives), so its address is evicted last and never meets the SSH penalty;
// the addresses a relay advertises to the apps are not trusted, as the foreign never
// sees them.

// startRelays loads the relays, tells the users what the direct route is, and
// follows the relays file. The users must be loaded.
func startRelays(cfg *config.AppConfig) {
	accounts.SetDirect(directRoute(cfg))
	reloadRelays()
	go watchFile(config.RelaysPath(), reloadRelays)
}

// reloadRelays reads the relays file; a file that cannot be used leaves the relays
// as they are.
func reloadRelays() {
	list, err := config.LoadRelays()
	if err == nil {
		var ul []config.User
		if ul, err = config.LoadUsers(); err == nil {
			err = config.ValidateRelays(masterKey, ul, list)
		}
	}
	if err != nil {
		slog.Warn("the relays file cannot be used; relays unchanged", "path", config.RelaysPath(), "err", err)
		return
	}
	accounts.SetRelays(list)
	if len(list) > 0 {
		slog.Info("relays loaded", "count", len(list))
	}
}

// watchFile calls reload whenever the file at path changes (the CLI edits it).
func watchFile(path string, reload func()) {
	var last time.Time
	if fi, err := os.Stat(path); err == nil {
		last = fi.ModTime()
	}
	for range time.Tick(usersPoll) {
		fi, err := os.Stat(path)
		if err != nil || fi.ModTime().Equal(last) {
			continue
		}
		last = fi.ModTime()
		reload()
	}
}

// directRoute is how the apps reach this foreign itself: the domain when there is
// one (else the address learned from the pipes, see learnDirectHost), the TLS server
// name, and the public mimic ports (front-proxied listeners keep theirs).
func directRoute(cfg *config.AppConfig) pairing.Route {
	eps := map[string]int{}
	for _, m := range cfg.Mimics {
		eps[m.Type] = m.Port
	}
	sni := cfg.Domain
	for _, m := range cfg.Mimics {
		if m.ServerName != "" {
			sni = m.ServerName
			break
		}
	}
	return pairing.Route{Kind: pairing.RouteDirect, Host: cfg.Domain, SNI: sni, Endpoints: eps}
}

var directMu sync.Mutex

// learnDirectHost takes the address a pipe reached as the foreign's public address
// for the direct route, when the configuration names no domain: the first public
// one, IPv4 over IPv6. Behind a NAT the local address is private and nothing is
// learned; the apps then keep the address their token names.
func learnDirectHost(a net.Addr) {
	ta, ok := a.(*net.TCPAddr)
	if !ok || accounts == nil || !publicAddr(ta.IP) {
		return
	}
	ip := ta.IP
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	directMu.Lock()
	defer directMu.Unlock()
	d := accounts.Direct()
	if d == nil {
		return
	}
	if d.Host != "" {
		cur := net.ParseIP(d.Host)
		if cur == nil || cur.To4() != nil || ip.To4() == nil {
			return // a domain, an IPv4 address already, or IPv6 for IPv6
		}
	}
	next := *d
	next.Host = ip.String()
	accounts.SetDirect(next)
}

// publicAddr reports whether ip is a public internet address.
func publicAddr(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, n := range deniedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// serveRelayStream serves a stream on a relay's own pipe: the relayed app streams
// and the sync. A relay is no user and no owner: every other stream type but the
// version and the speed test is closed.
func serveRelayStream(stream net.Conn, streamType byte, via *users.Session) {
	switch streamType {
	case tunproto.StreamAs:
		handleAsStream(stream, via)
	case tunproto.StreamRelaySync:
		handleSyncStream(stream)
	case tunproto.StreamVersion:
		_ = stream.SetReadDeadline(time.Time{})
		handleVersionStream(stream)
	case tunproto.StreamSpeedtest:
		_ = stream.SetReadDeadline(time.Time{})
		handleSpeedtestStream(stream)
	default:
		slog.Debug("a relay sent a stream it may not", "relay", via.Relay(), "type", streamType)
	}
}

// handleAsStream serves one app stream a relay carried: as the named user's device,
// exactly as if it had come on the user's own pipe. The owner's questions (admin)
// never come through a relay, and nested relay frames are refused.
func handleAsStream(stream net.Conn, via *users.Session) {
	h, err := tunproto.ReadAsHeader(stream)
	if err != nil {
		return
	}
	acct := accounts.Relayed(via, h.User, h.Device, h.Src)
	if acct == nil {
		slog.Debug("a relay named a user it may not carry", "relay", via.Relay(), "user", h.User)
		return
	}
	conn, done := acct.Track(stream)
	defer done()
	inner, err := tunproto.ReadStreamType(conn)
	if err != nil {
		return
	}
	switch inner {
	case tunproto.StreamAdmin, tunproto.StreamDevice, tunproto.StreamAs, tunproto.StreamRelaySync:
		slog.Debug("refused a relayed stream", "relay", via.Relay(), "user", h.User, "type", inner)
		return
	}
	serveStream(conn, inner, acct)
}

// syncTimeout bounds one sync question and its answer.
const syncTimeout = 20 * time.Second

// handleSyncStream answers a relay's sync: the users it may let in (never the
// owner's key), or, when the relay already holds the current generation, no changes.
func handleSyncStream(stream net.Conn) {
	_ = stream.SetDeadline(time.Now().Add(syncTimeout))
	var req tunproto.SyncRequest
	if err := tunproto.ReadJSON(stream, &req); err != nil {
		return
	}
	_ = tunproto.WriteSyncReply(stream, syncReply(req.Since))
}

func syncReply(since int64) tunproto.SyncReply {
	gen, list := accounts.RelayUsers()
	if since != 0 && since == gen {
		return tunproto.SyncReply{Gen: gen, Users: []tunproto.RelayUser{}}
	}
	return tunproto.SyncReply{Gen: gen, Full: true, Users: list}
}
