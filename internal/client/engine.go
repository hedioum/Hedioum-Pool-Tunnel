package client

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/xjasonlyu/tun2socks/v2/core"
	t2log "github.com/xjasonlyu/tun2socks/v2/log"
	"github.com/xjasonlyu/tun2socks/v2/proxy"
	"github.com/xjasonlyu/tun2socks/v2/proxy/socks5"
	"github.com/xjasonlyu/tun2socks/v2/tunnel"
	"github.com/xjasonlyu/tun2socks/v2/tunnel/statistic"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// Modes of operation.
const (
	ModeSystem = "system" // a TUN carries every application
	ModeProxy  = "proxy"  // a local SOCKS5 port, set as the system proxy
)

// How often Settings.UpdateCheck looks for a release.
const (
	UpdateDaily  = "daily"
	UpdateWeekly = "weekly"
	UpdateNever  = "never"
)

// Connection states.
const (
	StateDisconnected = "disconnected"
	StateConnecting   = "connecting"
	StateConnected    = "connected"
	StateReconnecting = "reconnecting"
	StateError        = "error"
)

// Error codes the app translates for the user.
const (
	CodeOffline     = "offline"
	CodeUnreachable = "unreachable"
	CodeOtherVPN    = "other_vpn"
	CodeBadToken    = "bad_token"
	CodePermission  = "permission"
	CodeInternal    = "internal"
	// CodeKillSwitch: the kill switch is on but could not block the internet outside the
	// tunnel (or move with the route), so the tunnel does not run without it.
	CodeKillSwitch = "kill_switch"
)

// CodedError carries a stable code next to the technical message.
type CodedError struct {
	Code string
	Err  error
}

func (e *CodedError) Error() string { return e.Err.Error() }
func (e *CodedError) Unwrap() error { return e.Err }

func coded(code string, err error) error { return &CodedError{code, err} }

// ErrorCode is the stable code of err, for the app to translate.
func ErrorCode(err error) string {
	var c *CodedError
	if errors.As(err, &c) {
		return c.Code
	}
	return CodeInternal
}

// Settings are the user's choices.
type Settings struct {
	Mode        string   `json:"mode"`
	BypassIran  bool     `json:"bypass_iran"`
	Direct      []string `json:"direct"` // domains, addresses and ranges that skip the tunnel
	BlockQUIC   bool     `json:"block_quic"`
	AutoConnect bool     `json:"auto_connect"`
	SocksPort   int      `json:"socks_port"`
	KillSwitch  bool     `json:"kill_switch"` // nothing leaves outside the tunnel until the user disconnects
	MaxPipes    int      `json:"max_pipes"`   // most parallel connections to the server
	// Speed cap of each connection in Mbit/s: 0 is the default (pipeMbps), NoLimit none.
	PipeMbps int `json:"pipe_mbps,omitempty"`

	// On a phone: "only" these applications use the tunnel, or all "except" them.
	AppsMode string   `json:"apps_mode,omitempty"`
	Apps     []string `json:"apps,omitempty"`

	// How often to look for a new release: "" (daily), "daily", "weekly" or "never".
	UpdateCheck string `json:"update_check"`
	// Install a verified release by itself while the tunnel is idle; never on a phone.
	UpdateAuto bool `json:"update_auto"`
}

// DefaultSettings are used until the user changes something.
func DefaultSettings() Settings {
	return Settings{Mode: ModeSystem, SocksPort: 10808, MaxPipes: tcpMaxPipes, KillSwitch: true, Direct: []string{}}
}

// Validate rejects settings the engine cannot run with.
func (s *Settings) Validate() error {
	if s.Mode != ModeSystem && s.Mode != ModeProxy {
		return fmt.Errorf("unknown mode %q", s.Mode)
	}
	if s.SocksPort < 1024 || s.SocksPort > 65535 {
		return errors.New("the proxy port must be between 1024 and 65535")
	}
	if s.MaxPipes < minMaxPipes || s.MaxPipes > maxMaxPipes {
		return fmt.Errorf("the connection limit must be between %d and %d", minMaxPipes, maxMaxPipes)
	}
	if s.PipeMbps != 0 && s.PipeMbps != NoLimit && (s.PipeMbps < minPipeMbps || s.PipeMbps > maxPipeMbps) {
		return fmt.Errorf("the speed per connection must be between %d and %d Mbit/s", minPipeMbps, maxPipeMbps)
	}
	if len(s.Direct) > 500 {
		return errors.New("too many exceptions (500 at most)")
	}
	if s.AppsMode != "" && s.AppsMode != "only" && s.AppsMode != "except" || len(s.Apps) > 1000 {
		return errors.New("bad list of applications")
	}
	switch s.UpdateCheck {
	case "", UpdateDaily, UpdateWeekly, UpdateNever:
	default:
		return fmt.Errorf("unknown update interval %q", s.UpdateCheck)
	}
	_, err := NewRules(false, nil, s.Direct)
	return err
}

// EngineConfig is one connection's input.
type EngineConfig struct {
	Token    string   `json:"token"`
	Settings Settings `json:"settings"`
	StateDir string   `json:"state_dir"`
	IranList string   `json:"iran_list,omitempty"` // updated list; empty = the embedded one
	Device   string   `json:"device,omitempty"`    // the installation's secret, hex (Store.Device)

	// The ways to the server (empty: the token's), the server's route setting ("" or
	// "auto", "direct", "relay:NAME") and, for auto, the key of the route that last worked.
	Routes    []pairing.Route `json:"routes,omitempty"`
	Route     string          `json:"route,omitempty"`
	LastRoute string          `json:"last_route,omitempty"`
	// What the kill switch lets the pipes reach now (every address of route PinnedRoute):
	// under the lock a name cannot be looked up.
	Pinned      []string `json:"pinned,omitempty"`
	PinnedRoute string   `json:"pinned_route,omitempty"`
	// The addresses each route's host name had last time, for when it cannot be looked up.
	Resolved map[string][]string `json:"resolved,omitempty"`
	// PinAck: whoever runs the engine answers each Event.PinAsk with "pinned" once the
	// lock lets the pipes reach Event.Pin, so no dial runs into the lock.
	PinAck bool `json:"pin_ack,omitempty"`
	// Owner: Token is the server's own key. Relays never get it: relay routes dial with
	// RelayKey (this device's own user), and without one they are not used.
	Owner    bool   `json:"owner,omitempty"`
	RelayKey string `json:"relay_key,omitempty"`

	System System `json:"-"` // nil: this Mac, with a local proxy port

	Probe <-chan struct{} `json:"-"` // each receive starts a test of all ports
	Ping  <-chan struct{} `json:"-"` // each receive measures the round trips
	Speed <-chan bool     `json:"-"` // true starts a speed test, false ends it
	Pin   <-chan struct{} `json:"-"` // "pinned": the lock lets the pipes reach Event.Pin
}

// pinned is every address the pipes go to, as the event names them.
func (ev Event) pinned() []string {
	if len(ev.Pin) > 0 {
		return ev.Pin
	}
	if ev.Server != "" {
		return []string{ev.Server}
	}
	return nil
}

// Event is the engine's report to whoever runs it.
type Event struct {
	State  string `json:"state"`
	Code   string `json:"code,omitempty"`
	Error  string `json:"error,omitempty"`
	ExitIP string `json:"exit_ip,omitempty"`
	Server string `json:"server,omitempty"` // address the pipes go to; for the helper only
	Tun    string `json:"tun,omitempty"`    // likewise
	// For the helper only, like Server: every address of the route in use (or about to
	// be tried), its key, and whether the engine waits for "pinned" before dialing it.
	Pin      []string            `json:"pin,omitempty"`
	PinRoute string              `json:"pin_route,omitempty"`
	PinAsk   bool                `json:"pin_ask,omitempty"`
	Resolved map[string][]string `json:"resolved,omitempty"` // what route host names resolved to
	// Route is the way to the server in use, or being tried.
	Route *RouteInUse `json:"route,omitempty"`
	Place *Place      `json:"place,omitempty"`
	Ping  *Ping       `json:"ping,omitempty"`  // as last asked for
	Speed *SpeedTest  `json:"speed,omitempty"` // the last speed test, or the running one
	Pipes int         `json:"pipes"`
	Rx    uint64      `json:"rx"`
	Tx    uint64      `json:"tx"`
	// Packets the applications received and sent; system mode only.
	RxPackets uint64               `json:"rx_packets,omitempty"`
	TxPackets uint64               `json:"tx_packets,omitempty"`
	Ports     []ingress.PortStatus `json:"ports,omitempty"`
	Probing   bool                 `json:"probing,omitempty"` // a test of all ports is running
	// Cert tells whether the server's certificate is valid for its domain: "valid",
	// "invalid", or "" while unknown or without a domain.
	Cert string `json:"cert,omitempty"`
	// What the server said about itself once connected; nil until it answered.
	ServerVer *ServerVer `json:"server_version,omitempty"`
	// What the server said about the key in use (traffic used, end date); nil until it
	// answered, and always from a server older than v0.13.
	Account *Account `json:"account,omitempty"`
	// AccountVia is the key of the route Account came over. An answer over the direct
	// route names the routes the app learns; one through a relay only when it came
	// sealed (AccountSealed): unsealed, the relay could have written it.
	AccountVia string `json:"account_via,omitempty"`
	// AccountSealed: Account came inside the inner layer through a relay, so the relay
	// could neither read nor forge it; its relays are learned (never the direct route).
	AccountSealed bool `json:"account_sealed,omitempty"`
}

const (
	connectTimeout = 45 * time.Second
	statusPeriod   = time.Second
	healthPeriod   = 30 * time.Second
	wakeGap        = 20 * time.Second
	lostLimit      = 12 * time.Second // without the kill switch: how long a lost server may hold the network
)

type engine struct {
	cfg      EngineConfig
	conf     System
	emit     func(Event)
	physical *Physical
	hub      *ingress.LocalHub
	dns      *Resolver
	network  Network
	tunName  string
	packets  func() (rx, tx uint64) // nil without a TUN
	last     Event
	place    atomic.Pointer[placeOf]

	measuring atomic.Bool
	ping      atomic.Pointer[Ping]
	pingGen   atomic.Int32 // counts reconnects
	speed     speedTester
	serverVer atomic.Pointer[ServerVer]
	account   accountWatch
	refused   chan error // the server refuses the key (expired, out of traffic, ...)

	base     config.ForeignNode // the token's node with the user's pool settings
	routes   []pairing.Route
	picker   *routePicker
	using    *pairing.Route // the route of the pool, or the one being tried
	pin      []netip.Addr   // every address of it
	resolved map[string][]string
	probed   map[string]netip.Addr // the address of a route that answered while measuring
	lookup   lookupFunc            // nil: the network's resolvers
	learned  *Account              // the account whose routes were taken last
	// routeEpoch moves on each time the pool changes route (connect), so an answer
	// asked on one route is not taken for another's.
	routeEpoch atomic.Int64
	relay      relayWatch // whether a relay route still reaches the server
}

// placeOf is an exit address and, once known, where it is.
type placeOf struct {
	ip    string
	place *Place
}

// RunEngine connects and stays connected until ctx ends, then restores the network.
// emit is called from one goroutine.
func RunEngine(ctx context.Context, cfg EngineConfig, emit func(Event)) (err error) {
	return newEngine(cfg, emit).run(ctx)
}

func newEngine(cfg EngineConfig, emit func(Event)) *engine {
	e := &engine{cfg: cfg, conf: cfg.System, emit: emit, physical: &Physical{}, refused: make(chan error, 1)}
	if e.conf == nil {
		e.conf = NewSystem(cfg.StateDir)
	}
	return e
}

func (e *engine) run(ctx context.Context) (err error) {
	if err := e.cfg.Settings.Validate(); err != nil {
		return err
	}
	node, err := ParseToken(e.cfg.Token)
	if err != nil {
		return coded(CodeBadToken, err)
	}
	if e.routes = cleanRoutes(e.cfg.Routes); len(e.routes) == 0 {
		if e.routes, err = TokenRoutes(e.cfg.Token); err != nil {
			return coded(CodeBadToken, err)
		}
	}
	e.routes = e.usable(e.routes)
	route := e.cfg.Route
	if _, ok := findRoute(e.routes, route); !ok && route != RouteDirect && strings.HasPrefix(route, "relay:") && e.cfg.Owner && e.cfg.RelayKey == "" {
		route = RouteAuto // a relay chosen before this device had its own user for relays
	}
	e.picker = newRoutePicker(e.routes, route, e.cfg.LastRoute)
	if _, ok := e.picker.current(); !ok {
		return coded(CodeUnreachable, fmt.Errorf("the server offers no route %q", e.cfg.Route))
	}
	e.resolved = map[string][]string{}
	for k, v := range e.cfg.Resolved {
		e.resolved[k] = v
	}
	if secret, err := hex.DecodeString(e.cfg.Device); err == nil {
		ingress.SetDeviceSecret(secret)
	}
	if e.cfg.System != nil {
		node.MinConnections = phoneMinPipes
	}
	e.cfg.Settings.applyTo(&node)
	e.base = node
	if err := e.conf.Repair(); err != nil {
		slog.Warn("could not fully undo a previous run", "err", err)
	}
	e.set(Event{State: StateConnecting})

	if err := e.refreshNetwork(); err != nil {
		return err
	}
	ingress.SetPhysicalDialer(e.physical.DialPipe)
	defer ingress.SetPhysicalDialer(nil)

	var ln net.Listener
	if e.cfg.System == nil {
		if ln, err = listenSocks(e.cfg.Settings.SocksPort); err != nil {
			return err
		}
	}
	defer func() {
		if e.hub != nil {
			e.hub.Close()
		} else if ln != nil {
			ln.Close()
		}
	}()

	// Nothing on the system changes until the tunnel has carried a real request, so a
	// wrong token or a dead server never costs the user their connection. The servers'
	// names are looked up now, while the system's own DNS still works outside the tunnel.
	if !e.picker.measured {
		e.measureRoutes(ctx)
	} else if !e.underLock() {
		// Under a later lock the other routes' names could not be looked up.
		for _, r := range e.picker.order[1:] {
			e.addrsOf(ctx, r)
		}
	}
	exit, err := e.connect(ctx, ln)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, e.conf.Repair()) }()
	if e.cfg.Settings.Mode == ModeSystem {
		closeTUN, err := e.startTUN()
		if err != nil {
			return err
		}
		defer closeTUN()
	} else {
		var bypass []string
		if e.cfg.Settings.BypassIran {
			bypass = append(bypass, "*.ir")
		}
		for _, d := range e.cfg.Settings.Direct {
			if _, dom, _ := ParseDirectEntry(d); dom != "" {
				bypass = append(bypass, dom, "*."+dom)
			} else {
				bypass = append(bypass, d)
			}
		}
		if err := e.conf.EnableProxy(e.hub.Addr(), bypass); err != nil {
			return coded(CodePermission, err)
		}
	}
	slog.Info("connected", "mode", e.cfg.Settings.Mode, "exit", exit, "route", routeKey(*e.using))
	e.set(Event{State: StateConnected, ExitIP: exit})
	e.locate(ctx, exit)
	go e.askVersion(ctx)
	return e.supervise(ctx)
}

// locate looks up where ip is, in the background and once per address.
func (e *engine) locate(ctx context.Context, ip string) {
	if p := e.place.Load(); p != nil && p.ip == ip {
		return
	}
	asked := &placeOf{ip: ip}
	e.place.Store(asked)
	go func() {
		if p := findPlace(ctx, e.tunnelClient()); p != nil {
			e.place.CompareAndSwap(asked, &placeOf{ip, p}) // unless the exit changed meanwhile
		}
	}()
}

// set publishes a state change, filling in the live counters.
func (e *engine) set(ev Event) {
	if e.hub != nil {
		ev.Pipes = e.hub.Stats().ActiveConns
		ev.Ports, ev.Probing = e.hub.Ports()
		ev.Cert = e.hub.Cert()
	}
	if e.packets != nil {
		ev.RxPackets, ev.TxPackets = e.packets()
	}
	if p := e.place.Load(); p != nil && p.ip == ev.ExitIP {
		ev.Place = p.place
	}
	ev.Ping = e.ping.Load()
	ev.Speed = e.speed.result.Load()
	var sealed bool
	ev.Account, ev.AccountVia, sealed = e.account.account()
	ev.AccountSealed = sealed && ev.AccountVia != RouteDirect
	if v := e.serverVer.Load(); v != nil {
		ev.ServerVer = v.judged(ev.Account, e.account.silent.Load())
		if e.cfg.Owner {
			// Through a relay the account is this device's own user; the token is still
			// the owner's, and changes go to the server with it.
			ev.ServerVer.Owner = true
		}
	}
	ev.Rx, ev.Tx = e.physical.Traffic()
	e.learn(ev.Account, ev.AccountVia, ev.AccountSealed)
	if e.using != nil {
		ev.Route = inUse(*e.using)
		if ev.State == StateConnected && len(e.pin) > 0 {
			// The lock follows the route in use; the helper replaces it only on a change.
			ev.Server, ev.Pin, ev.PinRoute, ev.Tun = e.pin[0].String(), addrStrings(e.pin), routeKey(*e.using), e.tunName
			ev.Resolved = e.resolved
		}
	}
	e.last = ev
	e.emit(ev)
	e.last.PinAsk = false
}

func (e *engine) refreshNetwork() error {
	n, err := e.conf.Current()
	if err != nil {
		return coded(CodeOffline, err)
	}
	if e.cfg.Settings.Mode == ModeSystem {
		if n.Virtual() {
			return coded(CodeOtherVPN, fmt.Errorf("another VPN is active on %s", n.Interface))
		}
		if err := e.conf.Pin(e.physical, n); err != nil {
			return coded(CodeOffline, err)
		}
	}
	e.network = n
	if e.dns != nil {
		e.dns.SetLocalDNS(n.DNS)
	}
	return nil
}

func listenSocks(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		slog.Warn("preferred proxy port is busy, using another", "port", port, "err", err)
		ln, err = net.Listen("tcp4", "127.0.0.1:0")
	}
	return ln, err
}

func (e *engine) startTUN() (func(), error) {
	if lg, err := t2log.NewLeveled(t2log.SilentLevel); err == nil {
		t2log.SetLogger(lg) // its warnings name the user's destinations
	}
	iran := EmbeddedIran()
	if e.cfg.IranList != "" {
		if set, err := ParseIranList(e.cfg.IranList); err == nil {
			iran = set
		} else {
			slog.Warn("ignoring the updated Iran list", "err", err)
		}
	}
	rules, err := NewRules(e.cfg.Settings.BypassIran, iran, e.cfg.Settings.Direct)
	if err != nil {
		return nil, err
	}
	var viaHub proxy.Proxy = hubProxy{e.hub}
	if e.cfg.System == nil {
		if viaHub, err = socks5.New(e.hub.Addr(), "", ""); err != nil {
			return nil, err
		}
	}
	e.dns = NewResolver(rules, e.dialTunnel, e.physical.DialContext)
	e.dns.SetLocalDNS(e.network.DNS)

	dev, err := e.conf.OpenTUN(e.cfg.Settings)
	if err != nil {
		return nil, coded(CodePermission, err)
	}
	split := &splitProxy{tunnel: viaHub, rules: rules, dns: e.dns, physical: e.physical, blockQUIC: e.cfg.Settings.BlockQUIC}
	tnl := tunnel.New(split, statistic.DefaultManager)
	tnl.ProcessAsync()
	st, err := core.CreateStack(&core.Config{LinkEndpoint: dev, TransportHandler: tnl})
	if err != nil {
		tnl.Close()
		dev.Close()
		return nil, err
	}
	closeAll := func() {
		if d, ok := dev.(interface{ closeAfter(func()) }); ok { // this process lives on
			d.closeAfter(func() { st.Close(); st.Wait(); tnl.Close() })
			return
		}
		// Closing the device removes its address and routes. The stack can take a while
		// to wind down live connections, and the process is about to exit anyway.
		dev.Close()
		tnl.Close()
		go st.Close()
	}
	e.packets = func() (rx, tx uint64) {
		ip := st.Stats().IP // the stack's "received" is what applications sent
		return ip.PacketsSent.Value(), ip.PacketsReceived.Value()
	}
	e.tunName = dev.Name()
	if err := e.conf.EnableTunnel(e.tunName); err != nil {
		closeAll()
		return nil, coded(CodePermission, err)
	}
	return closeAll, nil
}

// wakeClock notices that the machine slept, from the gap between two looks at it. It
// uses wall time, because the monotonic clock may stop during sleep.
type wakeClock struct{ last time.Time }

func (w *wakeClock) slept(now time.Time) bool {
	now = now.Round(0)
	gap := now.Sub(w.last)
	w.last = now
	return gap > wakeGap
}

// lookDelay is how long after connecting the ports nobody has tried yet are visited.
const lookDelay = 2 * time.Second

// supervise reports status and recovers from network changes and sleep.
func (e *engine) supervise(ctx context.Context) error {
	routes := make(chan struct{}, 1)
	go e.conf.Watch(ctx, routes)
	status := time.NewTicker(statusPeriod)
	defer status.Stop()
	health := time.NewTicker(healthPeriod)
	defer health.Stop()
	clock := wakeClock{time.Now().Round(0)}
	alive := time.Now()
	var noPipe time.Time // since when the pool has had no pipe
	defer e.speed.cancel()
	look := time.NewTimer(lookDelay) // fill in the list of ports once per connection
	defer look.Stop()
	for {
		check := false
		select {
		case <-ctx.Done():
			return nil
		case <-look.C:
			go e.hub.Look()
		case <-status.C:
		case <-e.cfg.Probe:
			go e.hub.Probe()
			go e.askVersion(ctx) // the server may run another version now (an update)
		case <-e.cfg.Ping:
			e.measure(ctx)
		case start := <-e.cfg.Speed:
			if !start {
				e.speed.cancel()
			} else if e.last.State == StateConnected && e.hub.Stats().ActiveConns > 0 {
				e.speed.start(ctx, hubSpeed{e.hub})
			}
		case <-routes:
			check = true
		case <-health.C:
			check = true
			e.account.ask(ctx, e.hub, e.usingKey(), &e.routeEpoch, e.refuse)
		case err := <-e.refused:
			return err
		}
		// Look at the clock whatever woke us: after a sleep every channel is ready at
		// once, and the pipes are dead even if the network looks the same.
		if clock.slept(time.Now()) {
			if e.cfg.System != nil {
				// A phone dozes off all the time, and its connections usually outlive that.
				e.hub.Check()
				alive = time.Now()
				continue
			}
			slog.Info("woke from sleep")
			if err := e.reconnect(ctx); err != nil {
				return err
			}
			alive, noPipe = time.Now(), time.Time{}
			clock.slept(time.Now()) // reconnecting may itself have taken long
			continue
		}
		if check {
			// Route changes come in bursts; let them settle and look once.
			select {
			case <-time.After(1500 * time.Millisecond):
			case <-ctx.Done():
				return nil
			}
			select {
			case <-routes:
			default:
			}
			if !e.networkChanged() {
				continue // not resetting the clock: a sleep during the wait must still show
			}
			if err := e.reconnect(ctx); err != nil {
				return err
			}
			alive, noPipe = time.Now(), time.Time{}
			clock.slept(time.Now())
			continue
		}
		if e.hub.Stats().ActiveConns > 0 {
			noPipe = time.Time{}
		} else if noPipe.IsZero() {
			noPipe = time.Now()
		}
		due := e.autoSwitches() && switchDue(e.failedDials(), noPipe, time.Now())
		if !due {
			asked := e.relay.checked
			due = e.relayLost(ctx, time.Now())
			if e.relay.checked != asked {
				clock.slept(time.Now()) // the question took a while; that was no sleep
			}
		}
		if due {
			e.leaveRoute()
			e.relay.silent = false
			if err := e.reconnect(ctx); err != nil {
				return err
			}
			alive, noPipe = time.Now(), time.Time{}
			clock.slept(time.Now())
			continue
		}
		ev := e.last
		ev.Code, ev.Error = "", ""
		ev.State = StateConnected
		if e.hub.Stats().ActiveConns == 0 {
			ev.State = StateReconnecting
			if e.using != nil && e.using.Kind == pairing.RouteRelay && e.hub.LastDialSilent() {
				ev.Code, ev.Error = CodeRelayUnreachable, "the relay did not answer on any port"
			}
			if !e.cfg.Settings.KillSwitch && time.Since(alive) > lostLimit {
				// Ending the engine gives the network back; the helper starts a new one,
				// which touches it again only once the server answers.
				return coded(CodeUnreachable, errors.New("the server stopped answering"))
			}
		} else {
			alive = time.Now()
			if e.relaySilent() {
				// The pipes are up, but nothing gets through: no "connected". The watch
				// keeps asking, and the state comes back once the server answers.
				ev.State = StateReconnecting
				ev.Code, ev.Error = CodeRelayNoServer, "the server does not answer through the relay"
				if e.relay.down {
					ev.Code, ev.Error = CodeRelayUnreachable, "the relay did not answer on any port"
				}
			}
		}
		e.set(ev)
	}
}

func (e *engine) networkChanged() bool {
	n, err := e.conf.Current()
	if err == nil && n.id() == e.network.id() {
		return false
	}
	slog.Info("network changed", "from", e.network.Interface, "to", n.Interface)
	return true
}

// reconnect waits for a usable network, then replaces every pipe. The TUN stays up
// meanwhile, so nothing escapes around the tunnel.
func (e *engine) reconnect(ctx context.Context) error {
	exit := e.last.ExitIP
	for {
		err := e.refreshNetwork()
		if err == nil {
			if e.cfg.Settings.Mode == ModeSystem {
				if err := e.conf.EnableTunnel(e.tunName); err != nil {
					return coded(CodePermission, err)
				}
			}
			e.pingGen.Add(1)
			e.ping.Store(nil)
			e.speed.forget() // its figures were for the old network
			e.set(Event{State: StateReconnecting, ExitIP: exit})
			var ip string
			if ip, err = e.connect(ctx, nil); err == nil {
				slog.Info("reconnected", "exit", ip)
				e.set(Event{State: StateConnected, ExitIP: ip})
				e.locate(ctx, ip)
				return nil
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if e.cfg.System != nil && ErrorCode(err) == CodeOffline {
			e.hub.Suspend()
		}
		if ErrorCode(err) == CodeOtherVPN || !e.cfg.Settings.KillSwitch {
			return err
		}
		e.set(Event{State: StateReconnecting, Code: ErrorCode(err), Error: err.Error()})
		select {
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return nil
		}
	}
}

// dialTunnel opens a connection that leaves from the foreign server.
func (e *engine) dialTunnel(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if e.cfg.System != nil {
		return e.hub.DialTCP(addr)
	}
	return dialSocks(ctx, e.hub.Addr(), host, port)
}

// exitProbes return the caller's public address as plain text.
var exitProbes = []string{"https://api.ipify.org", "https://checkip.amazonaws.com", "https://icanhazip.com"}

// tunnelClient makes requests that leave from the foreign server.
func (e *engine) tunnelClient() *http.Client {
	return &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{
		DialContext: e.dialTunnel, DisableKeepAlives: true, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil },
	}}
}

// refuse hands the server's refusal of the key to whoever waits for it.
func (e *engine) refuse(err error) {
	select {
	case e.refused <- err:
	default:
	}
}

// unansweredError says why no traffic got through: no port answered (of the relay, on a
// relay route), or pipes are up but nothing is forwarded.
func (e *engine) unansweredError() error {
	relay := e.using != nil && e.using.Kind == pairing.RouteRelay
	switch {
	case e.hub.Unreachable() || e.hub.Stats().ActiveConns == 0:
		if relay {
			return errors.New("the relay did not answer on any port")
		}
		return errors.New("the server did not answer on any port")
	case relay:
		return errors.New("the relay accepts connections but the server does not answer through it")
	default:
		return errors.New("the server accepts connections but does not forward traffic")
	}
}

// waitForExit returns the public address seen through the tunnel, retrying until it
// works. This is the proof that the token is right and the server really forwards.
func (e *engine) waitForExit(ctx context.Context, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	client := e.tunnelClient()
	found := make(chan string, 1)
	failed := make(chan struct{}, 1)
	try := time.NewTimer(0)
	defer try.Stop()
	for i := 0; ; {
		select {
		case ip := <-found:
			return ip, nil
		case <-ctx.Done():
			return "", coded(CodeUnreachable, e.unansweredError())
		case err := <-e.refused:
			return "", err
		case <-failed:
			try.Reset(400 * time.Millisecond)
			e.account.ask(ctx, e.hub, e.usingKey(), &e.routeEpoch, e.refuse) // a refused key looks like this from here
		case <-try.C:
			if e.hub.Stats().ActiveConns == 0 {
				if e.giveUpRoute() {
					return "", coded(CodeUnreachable, e.unansweredError())
				}
				try.Reset(100 * time.Millisecond)
				continue
			}
			if i == 0 {
				e.account.ask(ctx, e.hub, e.usingKey(), &e.routeEpoch, e.refuse)
			}
			// A slow site must not hold up the connection: ask the next one meanwhile.
			try.Reset(2500 * time.Millisecond)
			go func(u string) {
				ip, err := probeExit(ctx, client, u)
				if err != nil {
					slog.Debug("exit probe failed", "err", err)
					select {
					case failed <- struct{}{}:
					default:
					}
					return
				}
				select {
				case found <- ip:
				default:
				}
			}(exitProbes[i%len(exitProbes)])
			i++
		}
	}
}

func probeExit(ctx context.Context, c *http.Client, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return "", err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil {
		return "", errors.New("unexpected probe reply")
	}
	return a.String(), nil
}

// usingKey is the key of the route the pool is on ("" before the first).
func (e *engine) usingKey() string {
	if e.using == nil {
		return ""
	}
	return routeKey(*e.using)
}
