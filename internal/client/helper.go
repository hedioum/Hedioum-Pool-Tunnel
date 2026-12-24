package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// Version of the desktop client.
var Version = "0.14.0"

const maxRequest = 64 << 10

// Request is one line of JSON from the app or the command line.
type Request struct {
	Cmd      string    `json:"cmd"`
	ID       string    `json:"id,omitempty"`
	Name     string    `json:"name,omitempty"`
	Token    string    `json:"token,omitempty"`
	Settings *Settings `json:"settings,omitempty"`
	Setup    bool      `json:"setup,omitempty"` // "add": this app just installed the server
	// "share": hand on the server's own token (full access) instead of a new user.
	Owner bool `json:"owner,omitempty"`
	// "share": hand on the token of this existing user of the server.
	User string `json:"user,omitempty"`
	// "users": what to do with the server's users (v0.13+ servers, own token only).
	Admin *users.AdminRequest `json:"admin,omitempty"`
	// "route": how server ID is reached: "auto", "direct" or "relay:NAME".
	Route string `json:"route,omitempty"`
	// "server-tunnel": "update" or "restart" the saved server ID through the tunnel.
	Action string `json:"action,omitempty"`
}

// Response is the helper's one-line answer.
type Response struct {
	OK     bool    `json:"ok"`
	Error  string  `json:"error,omitempty"`
	Code   string  `json:"code,omitempty"`
	Status *Status `json:"status,omitempty"`
	Text   string  `json:"text,omitempty"`
	// "share": the user the text belongs to ("" for the server's own token).
	Shared string `json:"shared,omitempty"`
	// "users": the server's users, or the one just changed. Keys never leave the
	// service this way: a user's token goes out through "share" only.
	Users []UserView `json:"users,omitempty"`
	User  *UserView  `json:"user,omitempty"`
	// Relays (v0.14, "users" list): the names of the server's relays.
	Relays []string `json:"relays,omitempty"`
}

// Status is everything the app shows. It never contains a token.
type Status struct {
	Event
	Version string `json:"version"`
	Locked  bool   `json:"locked"` // the kill switch holds the network
	// Since the user connected: how often the tunnel came back, and when it last broke.
	Reconnects int          `json:"reconnects"`
	LastDrop   int64        `json:"last_drop,omitempty"` // unix seconds
	Since      int64        `json:"since,omitempty"`     // unix seconds of the current connection
	Active     string       `json:"active"`
	Servers    []ServerInfo `json:"servers"`
	Settings   Settings     `json:"settings"`
	Update     UpdateStatus `json:"update"`
	// ServerJob is the last update or restart of a server through the tunnel.
	ServerJob *ServerJob `json:"server_job,omitempty"`
}

// ServerInfo is a server without its secret.
type ServerInfo struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Address string     `json:"address"`
	Domain  string     `json:"domain,omitempty"`
	Setup   bool       `json:"setup,omitempty"` // this app installed it, so it can update it
	Seen    *ServerVer `json:"seen,omitempty"`  // what it said about itself last time
	// Routes are the ways to the server, never empty; Route is the user's choice among
	// them: "auto", "direct" or "relay:NAME".
	Routes []pairing.Route `json:"routes"`
	Route  string          `json:"route"`
}

// Helper is the root service: it owns the saved servers, runs one engine process per
// connection and cleans up after it, whatever way it ended.
type Helper struct {
	dir  string // state
	logs string
	exe  string

	mu     sync.Mutex
	store  *Store
	event  Event
	since  time.Time
	drops  int       // times the tunnel came back since then
	broke  time.Time // when it last went down
	broken bool
	tell   func(string)       // sends the running engine "probe" or "ping"
	stop   context.CancelFunc // ends the current supervision; nil when down
	done   chan struct{}      // closed when that supervision has cleaned up
	opLock sync.Mutex         // serialises up/down/settings

	conf   System
	lock   KillSwitch
	spawn  func(ctx context.Context, cfg EngineConfig, emit func(Event)) error
	notify func(Status) // called after every change of state; may be nil
	// Reaches the internet through the running tunnel; nil: use the local proxy port.
	tunnel func() *http.Client
	upd    *updater   // nil: updates are off
	job    *ServerJob // the last "server-tunnel"; h.mu
}

// KillSwitch keeps everything but the tunnel from leaving the machine.
type KillSwitch interface {
	State() (held lockState, locked bool)
	Close(lockState) error
	Open() error
}

// NewHelper opens the state in dir. exe is the program to run as the engine.
func NewHelper(dir, logs, exe string) (*Helper, error) {
	st, err := OpenStore(dir)
	if err != nil {
		return nil, err
	}
	st.ensureDevice()
	h := &Helper{dir: dir, logs: logs, exe: exe, store: st, conf: NewSystem(dir), lock: NewKillSwitch(dir), event: Event{State: StateDisconnected}}
	h.spawn = h.runProcess
	// The engine runs in a process of its own; what this one dials to the server itself
	// (users, Update, Restart, the device's own user) leaves by the real network as the
	// pipes do: never into the tunnel (the server refuses its own address from there)
	// and through the kill switch (see lockState.Admin).
	ingress.SetPhysicalDialer(h.adminDial)
	known := h.adminKnown
	adminKnown.Store(&known)
	if update.PublicKey != "" {
		h.attachUpdater(desktopUpdates(dir))
	}
	return h, nil
}

// Run serves requests on ln until ctx ends, then disconnects.
func (h *Helper) Run(ctx context.Context, ln net.Listener) error {
	if err := h.conf.Repair(); err != nil {
		slog.Warn("could not fully undo a previous run", "err", err)
	}
	// A lock left behind means the service died while connected: hold on to it and
	// connect again, as the user last wanted.
	held, locked := h.lock.State()
	if s := h.store.Settings; locked || s.AutoConnect {
		if srv, _, ok := h.store.active(); ok && s.locks() {
			if l, ok := lockFor(srv, held); ok {
				_ = h.close(l, s) // logged; start tries again and fails closed
			}
		}
		if err := h.up(); err != nil {
			slog.Warn("auto-connect", "err", err)
			if ErrorCode(err) != CodeKillSwitch {
				h.down()
			} // else: a lock that holds stays (the internet stays blocked) and the app shows why
		}
	}
	go h.refreshIranList(ctx)
	go h.upd.run(ctx)
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				h.down()
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go h.serve(c)
	}
}

func (h *Helper) serve(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	// Read first, even from a stranger: closing on an unread request would look like a
	// service that is not running.
	var req Request
	var resp Response
	bad := json.NewDecoder(io.LimitReader(c, maxRequest)).Decode(&req)
	if who, err := h.caller(c); err != nil {
		slog.Warn("refused a request from another user", "user", who, "err", err)
		resp.Error = "not allowed for this user"
	} else if bad != nil {
		resp.Error = "bad request"
	} else {
		resp = h.handle(req)
	}
	_ = json.NewEncoder(c).Encode(resp)
}

// obeys reports whether the service takes orders from this user. A system package cannot
// know whom it is installed for, so on Linux the first person to open the app owns it.
func (h *Helper) obeys(uid int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if uid == 0 || uid == h.store.OwnerUID {
		return true
	}
	if h.store.OwnerUID != 0 || !mayOwn(uid) {
		return false
	}
	h.store.OwnerUID = uid
	if err := h.store.Save(); err != nil {
		slog.Error("cannot save the owner", "err", err)
	}
	return true
}

func (h *Helper) handle(req Request) Response {
	var text, shared string
	var views []UserView
	var one *UserView
	var relays []string
	var err error
	switch req.Cmd {
	case "status":
	case "up":
		err = h.up()
	case "down":
		h.down()
	case "add":
		err = h.change(true, func(s *Store) error {
			srv, err := s.Add(req.Name, req.Token)
			if err == nil && req.Setup {
				s.MarkSetup(srv.ID)
			}
			return err
		})
	case "use":
		err = h.change(true, func(s *Store) error {
			if !s.Use(req.ID) {
				return errors.New("unknown server")
			}
			return nil
		})
	case "remove":
		err = h.change(req.ID == h.activeID(), func(s *Store) error {
			if !s.Remove(req.ID) {
				return errors.New("unknown server")
			}
			return nil
		})
	case "route":
		err = h.change(req.ID == h.activeID(), func(s *Store) error { return s.SetRoute(req.ID, req.Route) })
	case "settings":
		if req.Settings == nil {
			err = errors.New("missing settings")
			break
		}
		n := *req.Settings
		if n.Direct == nil {
			n.Direct = []string{}
		}
		if err = n.Validate(); err != nil {
			break
		}
		h.mu.Lock()
		old := h.store.Settings
		h.mu.Unlock()
		// Auto-connect and updates do not concern a running connection.
		cmp := n
		cmp.AutoConnect, cmp.UpdateCheck, cmp.UpdateAuto = old.AutoConnect, old.UpdateCheck, old.UpdateAuto
		restart := fmt.Sprint(cmp) != fmt.Sprint(old)
		err = h.change(restart, func(s *Store) error { s.Settings = n; return nil })
	case "repair":
		h.down()
		err = errors.Join(h.conf.Repair(), h.lock.Open())
	case "probe", "ping", "speedtest", "speedtest-stop":
		h.mu.Lock()
		if h.tell == nil {
			err = errors.New("not connected")
		} else {
			h.tell(req.Cmd)
		}
		h.mu.Unlock()
	case "share":
		// The one way a token leaves the service: its owner hands the server on. A
		// server that keeps users makes a new one for it (ShareToken).
		h.mu.Lock()
		err = errors.New("unknown server")
		var pending *SharedUser
		for _, s := range h.store.Servers {
			if s.ID == req.ID {
				text, pending, err = s.Token, s.Shared, nil
			}
		}
		h.mu.Unlock()
		switch {
		case err != nil, req.Owner: // the server's own token, as it is
		case req.User != "":
			text, err = UserToken(context.Background(), text, req.User)
			shared = req.User
		default:
			var made *SharedUser
			text, made, err = makeShareToken(context.Background(), text, req.Name, pending)
			if made != nil {
				shared = made.Name
			}
			if err == nil && made != nil && made != pending {
				_ = h.change(false, func(st *Store) error {
					for i := range st.Servers {
						if st.Servers[i].ID == req.ID {
							st.Servers[i].Shared = made
						}
					}
					return nil
				})
			}
		}
	case "users":
		var token string
		if token, err = h.serverToken(req.ID); err == nil {
			if req.Admin == nil {
				err = errors.New("nothing asked")
			} else {
				views, one, relays, err = ManageUsersRelays(context.Background(), token, *req.Admin)
			}
		}
	case "server-tunnel":
		err = h.startServerJob(req.ID, req.Action)
	case jobCheck, jobInstall, jobRollback: // run on; the status follows them
		err = h.upd.start(req.Cmd)
	case "diag":
		text = h.diagnostics()
	default:
		err = errors.New("unknown command")
	}
	resp := Response{OK: err == nil, Text: text, Shared: shared, Users: views, User: one, Relays: relays}
	if err != nil {
		resp.Text, resp.Shared = "", ""
	}
	if err != nil {
		resp.Error = err.Error()
		if c := (*CodedError)(nil); errors.As(err, &c) {
			resp.Code = c.Code
		}
	}
	st := h.status()
	resp.Status = &st
	return resp
}

// serverToken is the token of the saved server id.
func (h *Helper) serverToken(id string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.store.Servers {
		if s.ID == id {
			return s.Token, nil
		}
	}
	return "", errors.New("unknown server")
}

func (h *Helper) activeID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.store.Active
}

// change edits the store; a live connection is restarted when restart is set.
func (h *Helper) change(restart bool, edit func(*Store) error) error {
	h.opLock.Lock()
	defer h.opLock.Unlock()
	h.mu.Lock()
	err := edit(h.store)
	if err == nil {
		err = h.store.Save()
	}
	running, has := h.stop != nil, h.store.Active != ""
	h.mu.Unlock()
	if err != nil || !restart || !running {
		return err
	}
	h.halt()
	if !has {
		h.rest()
		return nil
	}
	return h.start()
}

func (h *Helper) up() error {
	h.opLock.Lock()
	defer h.opLock.Unlock()
	h.mu.Lock()
	running, failed := h.stop != nil, h.event.State == StateError
	h.mu.Unlock()
	if running && !failed {
		return nil
	}
	h.halt()
	return h.start()
}

func (h *Helper) down() {
	h.opLock.Lock()
	defer h.opLock.Unlock()
	h.halt()
	h.rest()
}

// rest gives the network back after the connection has ended for good.
func (h *Helper) rest() {
	if err := h.lock.Open(); err != nil {
		slog.Error("could not release the kill switch", "err", err)
	}
	h.mu.Lock()
	h.changed()
	h.mu.Unlock()
}

// locks reports whether these settings call for the kill switch.
func (s Settings) locks() bool { return s.KillSwitch && s.Mode == ModeSystem }

// close puts the kill switch on, or moves it. When that fails the connection must not go
// on without it: the caller ends it (see CodeKillSwitch).
func (h *Helper) close(l lockState, s Settings) error {
	l.Direct = s.BypassIran || len(s.Direct) > 0
	if err := h.lock.Close(l); err != nil {
		slog.Error("the kill switch is not active", "err", err)
		return coded(CodeKillSwitch, fmt.Errorf("the kill switch could not block the internet outside the tunnel, so the tunnel stays off: %w", err))
	}
	return nil
}

func (h *Helper) start() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	srv, _, ok := h.store.active()
	if !ok {
		return errors.New("add a server first")
	}
	cfg := EngineConfig{Token: srv.Token, Settings: h.store.Settings, StateDir: h.dir, Device: h.store.Device,
		Routes: srv.routes(), Route: srv.routeSetting(), LastRoute: srv.LastRoute, Resolved: srv.Resolved, PinAck: true,
		Owner: srv.Owner, RelayKey: srv.relayKey()}
	if b, err := os.ReadFile(h.iranListPath()); err == nil {
		cfg.IranList = string(b)
	}
	if held, locked := h.lock.State(); locked {
		// Still holding from before this restart: move the lock to what applies now.
		l, ok := lockFor(srv, held)
		if !cfg.Settings.locks() || !ok {
			if err := h.lock.Open(); err != nil {
				return err
			}
		} else {
			// A lock that cannot move stays as it is (it blocks): no connection unlocked.
			if err := h.close(l, cfg.Settings); err != nil {
				h.event = Event{State: StateError, Code: CodeKillSwitch, Error: err.Error()}
				h.changed()
				return err
			}
			cfg.Pinned, cfg.PinnedRoute = addrStrings(l.addrs()), l.Route
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	h.stop, h.done = cancel, done
	h.event, h.since = Event{State: StateConnecting}, time.Time{}
	h.drops, h.broke, h.broken = 0, time.Time{}, false
	h.upd.attempted()
	h.changed()
	go h.supervise(ctx, srv.ID, cfg, done)
	return nil
}

// halt ends the current connection and waits until the network is restored.
func (h *Helper) halt() {
	h.mu.Lock()
	stop, done := h.stop, h.done
	h.mu.Unlock()
	if stop == nil {
		return
	}
	stop()
	<-done
	h.mu.Lock()
	h.stop, h.done = nil, nil
	h.event, h.since = Event{State: StateDisconnected}, time.Time{}
	h.mu.Unlock()
}

var retryDelays = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second, 30 * time.Second}

// supervise keeps an engine running until ctx ends, repairing the network after every
// exit, clean or not.
func (h *Helper) supervise(ctx context.Context, id string, cfg EngineConfig, done chan struct{}) {
	defer close(done)
	for fails := 0; ; {
		// A kill switch that cannot be put on or moved ends this engine: the tunnel never
		// runs without it (fail closed).
		run, stopRun := context.WithCancel(ctx)
		var lockErr error
		personalAsked := false
		err := h.spawn(run, cfg, func(ev Event) {
			if lockErr != nil {
				return // ending: nothing more is published or locked
			}
			if ev.State == StateConnected {
				fails = 0
			}
			ask := ev.PinAsk
			if pin := ev.pinned(); len(pin) > 0 {
				// The engine sends this right after its routes are in place, so there is
				// no moment without one or the other; and before it dials another route,
				// to move a lock that holds already.
				if _, held := h.lock.State(); cfg.Settings.locks() && (ev.State == StateConnected || held) {
					if err := h.close(lockState{ServerID: id, Server: pin[0], Servers: pin, Admin: h.adminAddrs(id, ev.PinRoute, cfg, ev.Resolved), Route: ev.PinRoute, Tun: ev.Tun}, cfg.Settings); err != nil {
						lockErr = err
						stopRun()
						return
					}
					cfg.Pinned, cfg.PinnedRoute = pin, ev.PinRoute
				}
				if ev.State == StateConnected && ev.PinRoute != "" {
					cfg.LastRoute = ev.PinRoute
					h.rememberRoute(id, ev.PinRoute, ev.Resolved)
				}
			}
			if ev.Account != nil && ev.AccountVia == RouteDirect {
				// Only the server itself names routes: a relay could answer in its stead.
				h.learnRoutes(id, ev.Account.Routes, false)
			} else if ev.Account != nil && ev.AccountSealed {
				// Through a relay, inside the inner layer: the server's own word on relays.
				h.learnRoutes(id, ev.Account.Routes, true)
			}
			if ev.Account != nil && ev.State == StateConnected && !personalAsked {
				// The owner's own device gets a user of its own for the relays (once per
				// connection; it is checked again on the next one).
				personalAsked = true
				h.personalFor(run, id, ev.Account.Owner && ev.AccountVia == RouteDirect)
			}
			ev.Server, ev.Tun, ev.Pin, ev.PinRoute, ev.PinAsk, ev.Resolved = "", "", nil, "", false, nil
			h.publish(ev)
			if ask {
				h.mu.Lock()
				if h.tell != nil {
					h.tell("pinned")
				}
				h.mu.Unlock()
			}
		})
		stopRun()
		if rerr := h.conf.Repair(); rerr != nil {
			slog.Error("could not restore the network settings", "err", rerr)
		}
		if ctx.Err() != nil {
			return
		}
		if lockErr != nil {
			err = lockErr
		}
		if err == nil {
			err = errors.New("the engine stopped unexpectedly")
		}
		slog.Warn("engine ended", "code", ErrorCode(err), "err", err)
		h.mu.Lock()
		wasUp := !h.since.IsZero()
		h.mu.Unlock()
		state := StateConnecting
		if wasUp {
			state = StateReconnecting
		}
		switch ErrorCode(err) {
		case CodeBadToken, CodeOtherVPN, CodePermission, CodeKillSwitch, // retrying cannot help
			CodeAccountDisabled, CodeAccountExpired, CodeAccountQuota: // until the owner changes the user
			h.publish(Event{State: StateError, Code: ErrorCode(err), Error: err.Error()})
			<-ctx.Done()
			return
		}
		h.publish(Event{State: state, Code: ErrorCode(err), Error: err.Error()})
		delay := retryDelays[min(fails, len(retryDelays)-1)]
		fails++
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (h *Helper) publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ev.State == StateConnected && h.since.IsZero() {
		h.since = time.Now()
	}
	// A retry starts with a bare "connecting": keep showing why the last one failed.
	if ev.State == StateConnecting && ev.Error == "" {
		ev.Code, ev.Error = h.event.Code, h.event.Error
		if !h.since.IsZero() {
			ev.State = StateReconnecting
		}
	}
	switch {
	case h.since.IsZero():
	case ev.State != StateConnected && !h.broken:
		h.broken, h.broke = true, time.Now()
	case ev.State == StateConnected && h.broken:
		h.broken = false
		h.drops++
	}
	h.event = ev
	h.remember(ev.ServerVer)
	if ev.State == StateConnected {
		h.upd.connected()
	}
	h.changed()
}

// remember keeps what the active server said about itself; h.mu is held.
func (h *Helper) remember(v *ServerVer) {
	if v == nil {
		return
	}
	for i := range h.store.Servers {
		srv := &h.store.Servers[i]
		if srv.ID != h.store.Active || (srv.Seen != nil && *srv.Seen == *v) {
			continue
		}
		srv.Seen = v
		if err := h.store.Save(); err != nil {
			slog.Warn("could not save the server's version", "err", err)
		}
	}
}

// learnRoutes saves the routes the Account of server id named.
func (h *Helper) learnRoutes(id string, learned []pairing.Route, sealed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	learn := h.store.learnRoutes
	if sealed {
		learn = h.store.learnSealedRoutes
	}
	if learn(id, learned) {
		if err := h.store.Save(); err != nil {
			slog.Warn("could not save the server's routes", "err", err)
		}
	}
}

// rememberRoute keeps the route that carried a connection to server id, and what the
// route host names resolved to, saving only on a change.
func (h *Helper) rememberRoute(id, route string, resolved map[string][]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.store.Servers {
		srv := &h.store.Servers[i]
		if srv.ID != id {
			continue
		}
		changed := srv.LastRoute != route
		srv.LastRoute = route
		for k, v := range resolved {
			if _, ok := findRoute(srv.routes(), k); !ok || len(v) == 0 || fmt.Sprint(srv.Resolved[k]) == fmt.Sprint(v) {
				continue
			}
			if srv.Resolved == nil {
				srv.Resolved = map[string][]string{}
			}
			srv.Resolved[k] = append([]string(nil), v...)
			changed = true
		}
		if changed {
			if err := h.store.Save(); err != nil {
				slog.Warn("could not save the route in use", "err", err)
			}
		}
	}
}

// adminDial opens a connection of this process to the server itself out of the real
// network interface, as the engine's pipes are.
func (h *Helper) adminDial(addr string, timeout time.Duration) (net.Conn, error) {
	p := &Physical{}
	if n, err := h.conf.Current(); err == nil {
		if err := h.conf.Pin(p, n); err != nil {
			slog.Debug("admin dial: not pinned", "err", err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return p.DialContext(ctx, "tcp", addr)
}

// adminKnown is the direct route's addresses known for token, and whether the kill switch
// holds.
func (h *Helper) adminKnown(token string) ([]string, bool) {
	_, locked := h.lock.State()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.store.Servers {
		if s.Token == token {
			return append([]string(nil), s.Resolved[RouteDirect]...), locked
		}
	}
	return nil, locked
}

// adminAddrs are the direct route's addresses the lock lets out besides the route in
// use, for the owner's own device only (its key goes to the server itself, never
// through a relay); none while the direct route is the one in use.
func (h *Helper) adminAddrs(id, inUse string, cfg EngineConfig, resolved map[string][]string) []string {
	if inUse == RouteDirect {
		return nil
	}
	h.mu.Lock()
	owner := cfg.Owner
	for _, s := range h.store.Servers {
		if s.ID == id && s.Owner {
			owner = true
		}
	}
	h.mu.Unlock()
	if !owner {
		return nil
	}
	return directLockAddrs(cfg.Routes, resolved, cfg.Resolved)
}

// directLockAddrs are the direct route's addresses from what is known (no lookup: under
// the kill switch nothing may ask the network's DNS), the latest answers first.
func directLockAddrs(rs []pairing.Route, fresh, known map[string][]string) []string {
	r, ok := findRoute(rs, RouteDirect)
	if !ok {
		return nil
	}
	have := fresh[RouteDirect]
	if len(have) == 0 {
		have = known[RouteDirect]
	}
	addrs, _ := routeAddrs(context.Background(), nil, r, have)
	return addrStrings(addrs)
}

// lockFor is the lock that lets server srv's pipes out, from what is held: the held
// addresses while they are this server's, else the addresses its last route names.
func lockFor(srv Server, held lockState) (lockState, bool) {
	if held.ServerID == srv.ID && len(held.addrs()) > 0 {
		return lockState{ServerID: srv.ID, Server: held.addrs()[0].String(), Servers: addrStrings(held.addrs()), Route: held.Route}, true
	}
	rs := routeOrder(srv.routes(), srv.routeSetting(), srv.LastRoute)
	if len(rs) == 0 {
		return lockState{}, false
	}
	addrs, _ := routeAddrs(context.Background(), nil, rs[0], srv.Resolved[routeKey(rs[0])])
	if len(addrs) == 0 {
		return lockState{}, false
	}
	return lockState{ServerID: srv.ID, Server: addrs[0].String(), Servers: addrStrings(addrs), Route: routeKey(rs[0])}, true
}

// changed reports the new state; h.mu is held.
func (h *Helper) changed() {
	if h.notify != nil {
		h.notify(h.statusLocked())
	}
}

func (h *Helper) status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.statusLocked()
}

func (h *Helper) statusLocked() Status {
	_, locked := h.lock.State()
	st := Status{Event: h.event, Locked: locked, Version: Version, Active: h.store.Active, Settings: h.store.Settings, Servers: []ServerInfo{}}
	st.Reconnects = h.drops
	st.Update = h.upd.status()
	if h.job != nil {
		j := *h.job
		st.ServerJob = &j
	}
	if !h.broke.IsZero() {
		st.LastDrop = h.broke.Unix()
	}
	if !h.since.IsZero() {
		st.Since = h.since.Unix()
	}
	for _, s := range h.store.Servers {
		info := ServerInfo{ID: s.ID, Name: s.Name, Setup: s.Setup, Seen: s.Seen, Routes: s.routes(), Route: s.routeSetting()}
		if info.Routes == nil {
			info.Routes = []pairing.Route{}
		}
		if n, err := ParseToken(s.Token); err == nil {
			info.Address, info.Domain = n.TargetIP, serverDomain(n)
		}
		st.Servers = append(st.Servers, info)
	}
	return st
}

// engineLine is what the engine process prints: an event, or its final error.
type engineLine struct {
	Event *Event `json:"event,omitempty"`
	Fatal string `json:"fatal,omitempty"`
	Code  string `json:"code,omitempty"`
}

// runProcess runs one engine process. The engine holds the read end of our pipe and
// quits when it closes, so it cannot outlive a killed helper.
func (h *Helper) runProcess(ctx context.Context, cfg EngineConfig, emit func(Event)) error {
	cmd := exec.Command(h.exe, "engine")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = engineProcess()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		select {
		case <-exited:
			return
		case <-ctx.Done():
		}
		stdin.Close() // asks for a clean stop
		select {
		case <-exited:
		case <-time.After(8 * time.Second):
			slog.Warn("engine did not stop in time, killing it")
			_ = cmd.Process.Kill()
		}
	}()
	in := json.NewEncoder(stdin)
	if err := in.Encode(cfg); err != nil {
		_ = cmd.Process.Kill()
	}
	h.mu.Lock()
	h.tell = func(msg string) { _ = in.Encode(msg) } // called with h.mu held
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.tell = nil
		h.mu.Unlock()
	}()
	var last error
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		var l engineLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
		if l.Event != nil {
			emit(*l.Event)
		}
		if l.Fatal != "" {
			last = coded(l.Code, errors.New(l.Fatal))
		}
	}
	werr := cmd.Wait()
	close(exited)
	if last == nil && werr != nil {
		last = fmt.Errorf("the engine crashed: %w", werr)
	}
	return last
}

// engineMessages gives cfg the channels a running engine listens on and returns what
// passes a message of the helper to them: "probe", "ping", "speedtest",
// "speedtest-stop" or "pinned". A message that finds its channel full is dropped; the user asks
// again.
func engineMessages(cfg *EngineConfig) func(string) {
	probe, ping, speed, pin := make(chan struct{}, 1), make(chan struct{}, 1), make(chan bool, 4), make(chan struct{}, 1)
	cfg.Probe, cfg.Ping, cfg.Speed, cfg.Pin = probe, ping, speed, pin
	return func(msg string) {
		switch msg {
		case "pinned":
			select {
			case pin <- struct{}{}:
			default:
			}
		case "probe":
			select {
			case probe <- struct{}{}:
			default:
			}
		case "ping":
			select {
			case ping <- struct{}{}:
			default:
			}
		case "speedtest", "speedtest-stop":
			select {
			case speed <- msg == "speedtest":
			default:
			}
		}
	}
}

// EngineMain is the engine process: configuration and lifetime on in, events on out.
func EngineMain(in io.Reader, out io.Writer) error {
	dec := json.NewDecoder(in)
	var cfg EngineConfig
	if err := dec.Decode(&cfg); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tell := engineMessages(&cfg)
	go func() {
		// Ends when the helper closes its end or dies.
		for msg := ""; dec.Decode(&msg) == nil; {
			tell(msg)
		}
		cancel()
	}()
	enc := json.NewEncoder(out)
	err := RunEngine(ctx, cfg, func(ev Event) { _ = enc.Encode(engineLine{Event: &ev}) })
	if err != nil {
		_ = enc.Encode(engineLine{Fatal: err.Error(), Code: ErrorCode(err)})
	}
	return err
}

// iranListURL serves the same address space as the embedded list, already aggregated.
const iranListURL = "https://www.ipdeny.com/ipblocks/data/aggregated/ir-aggregated.zone"

func (h *Helper) iranListPath() string { return filepath.Join(h.dir, "iran-ipv4.txt") }

// refreshIranList updates the list weekly, through the tunnel and only while it is up
// and wanted. The new list applies from the next connection.
func (h *Helper) refreshIranList(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		st := h.status()
		if st.State != StateConnected || !st.Settings.BypassIran {
			continue
		}
		if fi, err := os.Stat(h.iranListPath()); err == nil && time.Since(fi.ModTime()) < 7*24*time.Hour {
			continue
		}
		if err := h.fetchIranList(ctx, st.Settings.SocksPort); err != nil {
			slog.Warn("Iran list not updated", "err", err)
		} else {
			slog.Info("Iran list updated")
		}
	}
}

func (h *Helper) fetchIranList(ctx context.Context, socksPort int) error {
	proxy := &url.URL{Scheme: "socks5h", Host: fmt.Sprintf("127.0.0.1:%d", socksPort)}
	c := &http.Client{Timeout: time.Minute, Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
	if h.tunnel != nil {
		if c = h.tunnel(); c == nil {
			return errors.New("not connected")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iranListURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if _, err := ParseIranList(string(b)); err != nil {
		return err
	}
	return writeFileAtomic(h.iranListPath(), b, 0o644)
}

// Call sends one request to the helper at socket.
func Call(socket string, req Request) (Response, error) {
	c, err := dialService(socket)
	if err != nil {
		return Response{}, err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(40 * time.Second))
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.NewDecoder(c).Decode(&resp); err != nil {
		return Response{}, err
	}
	return resp, nil
}

// Listen opens the helper's socket. Any user may connect; serve checks who they are.
func Listen(socket string) (net.Listener, error) { return listenService(socket) }

// secrets lists what must not appear in a shared report.
func (h *Helper) secrets() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, s := range h.store.Servers {
		out = append(out, s.Token)
		if s.Personal != nil {
			out = append(out, s.Personal.Key)
		}
		for _, r := range s.allRoutes() {
			out = append(out, r.Host, r.SNI)
			out = append(out, r.IPs...)
		}
		for _, v := range s.Resolved {
			out = append(out, v...)
		}
		if n, err := ParseToken(s.Token); err == nil {
			out = append(out, n.AuthToken, n.TargetIP)
			for _, ep := range n.Endpoints {
				if ep.ServerName != "" {
					out = append(out, ep.ServerName)
				}
			}
		}
	}
	return append(out, h.event.ExitIP)
}

func redact(s string, secrets []string) string {
	for _, x := range secrets {
		if len(x) > 3 {
			s = strings.ReplaceAll(s, x, "<hidden>")
		}
	}
	return s
}

// diagnostics is the report a user can send when something goes wrong.
func (h *Helper) diagnostics() string {
	var b strings.Builder
	st := h.status()
	for i := range st.Servers {
		st.Servers[i].Name = fmt.Sprintf("server %d", i+1)
	}
	js, _ := json.MarshalIndent(st, "", "  ")
	fmt.Fprintf(&b, "Hedioum client %s, %s\n\n== status ==\n%s\n", Version, time.Now().Format(time.RFC3339), js)
	h.conf.Report(&b)
	for _, name := range []string{"client.log.1", "client.log", "crash.log"} {
		data, err := os.ReadFile(filepath.Join(h.logs, name))
		if err != nil {
			continue
		}
		const keep = 256 << 10
		if len(data) > keep {
			data = data[len(data)-keep:]
		}
		fmt.Fprintf(&b, "\n== %s ==\n%s", name, data)
	}
	return redact(b.String(), h.secrets())
}

// Report implements System.
func (c *NetConf) Report(b *strings.Builder) {
	systemReport(b)
	if j, err := os.ReadFile(c.journal); err == nil {
		fmt.Fprintf(b, "\n== network journal ==\n%s\n", j)
	}
}
