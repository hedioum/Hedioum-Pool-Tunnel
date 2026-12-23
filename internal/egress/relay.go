package egress

import (
	"encoding/hex"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/e2e"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
	"golang.org/x/time/rate"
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

// directBase is the direct route from the configuration (its host is the domain).
var directBase pairing.Route

// startRelays loads the relays, tells the users what the direct route is, and
// follows the relays file. The users must be loaded.
func startRelays(cfg *config.AppConfig) {
	directBase = directRoute(cfg)
	reloadRelays()
	go watchFile(config.RelaysPath(), reloadRelays)
}

// reloadRelays reads the relays file. The users it is checked against are the users
// file, or, when that cannot be read, the users in use. A file that cannot be used adds
// and changes nothing, but a relay it no longer lists is removed all the same: a
// removal never waits for a file that is fixed later.
func reloadRelays() {
	f, err := config.LoadRelayFile()
	if err != nil {
		slog.Error("the relays file cannot be read; relays unchanged", "path", config.RelaysPath(), "err", err)
		return
	}
	ul, uerr := config.LoadUsers()
	if uerr != nil {
		slog.Warn("the users file cannot be read; the relays are checked against the users in use", "err", uerr)
		ul = accounts.UserConfigs()
	}
	if err := config.ValidateRelays(masterKey, ul, f.Relays); err != nil {
		slog.Error("the relays file cannot be used; only its removals apply", "path", config.RelaysPath(), "err", err)
		keep := map[string]bool{}
		for _, r := range f.Relays {
			keep[r.Key+"|"+r.ID] = true
		}
		var still []config.Relay
		for _, r := range accounts.Relays() {
			if keep[r.Key+"|"+r.ID] {
				still = append(still, r)
			}
		}
		accounts.SetRelays(still)
		return
	}
	direct := directBase
	if direct.Host == "" {
		direct.Host = f.DirectHost
	}
	accounts.SetDirect(direct)
	accounts.SetRelays(f.Relays)
	if len(f.Relays) > 0 {
		slog.Info("relays loaded", "count", len(f.Relays), "direct_host", direct.Host)
	}
}

// watchFile calls reload whenever the file at path changes (the CLI edits it).
func watchFile(path string, reload func()) {
	type stamp struct {
		mod  time.Time
		size int64
	}
	var last stamp
	if fi, err := os.Stat(path); err == nil {
		last = stamp{fi.ModTime(), fi.Size()}
	}
	for range time.Tick(usersPoll) {
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		if now := (stamp{fi.ModTime(), fi.Size()}); now != last {
			last = now
			reload()
		}
	}
}

// directRoute is how the apps reach this foreign itself: the domain when there is
// one (else the relays file's DirectHost, see reloadRelays; with neither, the apps
// are told no direct address and keep the one their token names), the TLS server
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

// serveRelayStream serves a stream on a relay's own pipe: the relayed app streams
// and the sync. A relay is no user and no owner: every other stream type but the
// version is closed (a speed test of its own would be traffic no user is counted for).
func serveRelayStream(stream net.Conn, streamType byte, via *users.Session) {
	switch streamType {
	case tunproto.StreamAs:
		handleAsStream(stream, via)
	case tunproto.StreamRelaySync:
		handleSyncStream(stream, via.Relay())
	case tunproto.StreamVersion:
		_ = stream.SetReadDeadline(time.Time{})
		handleVersionStream(stream)
	default:
		slog.Debug("a relay sent a stream it may not", "relay", via.Relay(), "type", streamType)
	}
}

// handleAsStream serves one app stream a relay carried: as the named user's device,
// exactly as if it had come on the user's own pipe. The owner's questions (admin)
// never come through a relay, and nested relay frames are refused.
//
// After its type byte the stream is the app's inner layer (internal/e2e), checked with
// the user's own key, which no relay holds: a relay can neither read the stream nor
// make one of its own for the user. The device id comes from inside the layer (the
// header's is the relay's word and is ignored), and the stream counts for the user only
// once the app's first record proves the layer, so a replayed hello opens nothing. A
// stream without the layer (an app older than v0.14) is refused: no downgrade.
func handleAsStream(stream net.Conn, via *users.Session) {
	h, err := tunproto.ReadAsHeader(stream)
	if err != nil {
		return
	}
	inner, err := tunproto.ReadStreamType(stream)
	if err != nil {
		return
	}
	switch inner {
	case tunproto.StreamAdmin, tunproto.StreamDevice, tunproto.StreamAs, tunproto.StreamRelaySync:
		slog.Debug("refused a relayed stream", "relay", via.Relay(), "user", h.User, "type", inner)
		return
	}
	key, relayID, ok := accounts.RelayedKey(via, h.User, h.KeyID)
	if !ok {
		slog.Debug("a relay named a user it may not carry", "relay", via.Relay(), "user", h.User)
		return
	}
	sealed, dev, err := e2e.Server(stream, inner, key, relayID)
	if err != nil {
		slog.Debug("a relayed stream failed its inner layer", "relay", via.Relay(), "user", h.User, "err", err)
		return
	}
	device := ""
	if dev != nil {
		device = hex.EncodeToString(dev)
	}
	acct := accounts.Relayed(via, h.User, device, h.Src, h.KeyID)
	if acct == nil {
		return
	}
	conn, done, ok := acct.TrackVia(sealed, via)
	defer done()
	if !ok {
		return
	}
	serveStream(conn, inner, acct)
}

// syncTimeout bounds one sync question and its answer.
const syncTimeout = 20 * time.Second

// handleSyncStream answers relay name's sync: the users it may let in, with the keys
// derived for it (never a user's own key, never the owner's), or, when the relay already
// holds the current generation, no changes. With Wait, a relay that is up to date gets
// its answer when the users change, or empty when Wait runs out (a long poll).
func handleSyncStream(stream net.Conn, name string) {
	_ = stream.SetDeadline(time.Now().Add(syncTimeout))
	var req tunproto.SyncRequest
	if err := tunproto.ReadJSON(stream, &req); err != nil {
		return
	}
	// A relay that asks too often gets no answer and asks again later: a full list at
	// most every few seconds, and two answers being made at once.
	if !syncs.allow(name, req.Since == 0) {
		return
	}
	if wait := min(req.Wait, tunproto.MaxSyncWait); wait > 0 && req.Since != 0 && polls.take(name) {
		defer polls.give(name)
		changed := accounts.Changed() // before the generation is read: no change is missed
		if accounts.SyncGen() == req.Since {
			syncs.done(name) // waiting costs nothing; the answer takes a slot again
			_ = stream.SetDeadline(time.Now().Add(time.Duration(wait)*time.Second + syncTimeout))
			timer := time.NewTimer(time.Duration(wait) * time.Second)
			select {
			case <-changed:
			case <-timer.C:
			}
			timer.Stop()
			if !syncs.allow(name, false) {
				return
			}
		}
	}
	defer syncs.done(name)
	_ = tunproto.WriteSyncReply(stream, syncReply(req.Since, name))
}

// syncLimits bounds what each relay's syncs cost the foreign: maxSyncsAtOnce answers
// being made at once (a long poll waiting does not count), and fullSyncs full lists
// (Since 0) at most every fullSyncEvery.
type syncLimits struct {
	mu   sync.Mutex
	busy map[string]int
	full map[string]*rate.Limiter
}

const (
	maxSyncsAtOnce = 2
	fullSyncEvery  = 2 * time.Second
	fullSyncBurst  = 3
)

var syncs = &syncLimits{busy: map[string]int{}, full: map[string]*rate.Limiter{}}

// allow takes one of name's slots (full: the question asks for the whole list); done
// gives it back. A long poll gives its slot back while it waits.
func (l *syncLimits) allow(name string, full bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[name] >= maxSyncsAtOnce {
		return false
	}
	if full {
		lim := l.full[name]
		if lim == nil {
			lim = rate.NewLimiter(rate.Every(fullSyncEvery), fullSyncBurst)
			l.full[name] = lim
		}
		if !lim.Allow() {
			return false
		}
	}
	l.busy[name]++
	return true
}

// reset forgets every relay's use (tests).
func (l *syncLimits) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	clear(l.full)
}

func (l *syncLimits) done(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.busy[name]--; l.busy[name] <= 0 {
		delete(l.busy, name)
	}
}

// maxWaitingPolls is how many long polls one relay may hold open at once; more are
// answered at once (a relay needs one per foreign).
const maxWaitingPolls = 4

// waitingPolls counts the long polls each relay holds open.
type waitingPolls struct {
	mu sync.Mutex
	n  map[string]int
}

var polls = &waitingPolls{n: map[string]int{}}

func (p *waitingPolls) take(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n[name] >= maxWaitingPolls {
		return false
	}
	p.n[name]++
	return true
}

func (p *waitingPolls) give(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n[name]--; p.n[name] <= 0 {
		delete(p.n, name)
	}
}

func syncReply(since int64, name string) tunproto.SyncReply {
	gen, list := accounts.RelayUsers(name)
	if since != 0 && since == gen {
		return tunproto.SyncReply{Gen: gen, Users: []tunproto.RelayUser{}}
	}
	return tunproto.SyncReply{Gen: gen, Full: true, Users: list}
}
