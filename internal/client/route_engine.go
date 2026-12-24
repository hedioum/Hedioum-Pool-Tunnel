package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sort"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// pinWait bounds how long the engine waits for the helper to move the lock.
const pinWait = 5 * time.Second

// probeRoute is one pipe handshake to r at addr, for measuring and for choosing an
// address; it is replaced in tests.
var probeRoute = defaultProbeRoute

func defaultProbeRoute(n config.ForeignNode) (time.Duration, error) {
	eps := append([]config.Endpoint(nil), n.Endpoints...)
	sort.SliceStable(eps, func(a, b int) bool { return mimicRank(eps[a].Mimic) < mimicRank(eps[b].Mimic) })
	err := errors.New("no ports")
	for i, ep := range eps {
		if i == 2 { // two ports per address: a route is not a port scan
			break
		}
		start := time.Now()
		if _, err = ingress.ProbeEndpoint(ep, n.AuthToken); err == nil {
			return max(time.Since(start), time.Millisecond), nil
		}
	}
	return 0, err
}

func mimicRank(m string) int {
	if t, ok := mimic.LookupType(m); ok {
		return t.DialRank
	}
	return 3
}

// autoSwitches reports whether a failing route is left for the next one.
func (e *engine) autoSwitches() bool {
	return e.picker != nil && e.picker.auto && len(e.picker.order) > 1 && e.using != nil
}

// failedDials counts the whole dials in a row that failed while the pool has no pipe:
// with pipes up, a failed top-up is no reason to leave a route that works.
func (e *engine) failedDials() int {
	if e.hub.Stats().ActiveConns > 0 {
		return 0
	}
	if e.hub.Unreachable() {
		return routeDialFailures // no port began a handshake: blocked, not slow
	}
	return e.hub.DialFailures()
}

// leaveRoute moves auto to the next route after the one in use failed, unless the
// network is gone or another one: then every route looks dead, and the route that
// worked stays first.
func (e *engine) leaveRoute() bool {
	if n, err := e.conf.Current(); err != nil || n.id() != e.network.id() {
		return false
	}
	slog.Warn("the route stopped working, trying the next", "route", routeKey(*e.using))
	return e.picker.next()
}

// giveUpRoute is true while connecting when auto has another route to try and this one
// failed routeDialFailures whole dials in a row.
func (e *engine) giveUpRoute() bool {
	return e.autoSwitches() && e.failedDials() >= routeDialFailures
}

// underLock reports whether the kill switch may hold the network now, so that the
// network's DNS cannot be asked.
func (e *engine) underLock() bool {
	return e.cfg.System == nil && e.cfg.Settings.locks() && (len(e.cfg.Pinned) > 0 || e.tunName != "")
}

// lookupFn is how route host names are looked up: the system's resolver until the TUN
// is up; then the network's own resolvers, around the tunnel (the system's point into it).
func (e *engine) lookupFn() lookupFunc {
	if e.lookup != nil {
		return e.lookup
	}
	if e.cfg.System != nil || e.tunName == "" {
		return net.DefaultResolver.LookupNetIP
	}
	var servers []string
	for _, s := range e.network.DNS {
		if a, err := netip.ParseAddr(s); err == nil && a.Is4() {
			servers = append(servers, net.JoinHostPort(s, "53"))
		}
	}
	if len(servers) == 0 {
		return net.DefaultResolver.LookupNetIP
	}
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return e.physical.DialContext(ctx, "udp", servers[0])
	}}
	return r.LookupNetIP
}

// addrsOf is every address of r to try now. Under the lock the last known ones are used
// as they are: nothing may ask the network's DNS then.
func (e *engine) addrsOf(ctx context.Context, r pairing.Route) []netip.Addr {
	key := routeKey(r)
	known := e.resolved[key]
	if key == e.cfg.PinnedRoute && len(e.cfg.Pinned) > 0 && len(known) == 0 {
		known = e.cfg.Pinned
	}
	lookup := e.lookupFn()
	if e.underLock() && len(known) > 0 {
		lookup = nil
	}
	addrs, answers := routeAddrs(ctx, lookup, r, known)
	if len(answers) > 0 {
		e.resolved[key] = addrStrings(answers)
	}
	return addrs
}

// aim makes r the route in use with these addresses and, when someone moves the lock,
// waits until it lets the pipes reach them.
func (e *engine) aim(ctx context.Context, r pairing.Route, addrs []netip.Addr) {
	e.using, e.pin = &r, addrs
	if !e.cfg.PinAck || e.cfg.Pin == nil {
		return
	}
	for {
		select {
		case <-e.cfg.Pin: // an answer to an earlier request
			continue
		default:
		}
		break
	}
	ev := e.last
	if ev.State == "" || ev.State == StateConnected {
		ev.State = StateConnecting
	}
	ev.Server, ev.Pin, ev.PinRoute, ev.PinAsk, ev.Tun = addrs[0].String(), addrStrings(addrs), routeKey(r), true, e.tunName
	e.set(ev)
	select {
	case <-e.cfg.Pin:
	case <-ctx.Done():
	case <-time.After(pinWait):
		slog.Warn("the lock did not move in time", "route", routeKey(r))
	}
}

// measureRoutes is auto's first connection to a server: one pipe handshake per route, one
// after another, never at the same time; the quickest goes first.
func (e *engine) measureRoutes(ctx context.Context) {
	took := make([]time.Duration, len(e.picker.order))
	e.probed = map[string]netip.Addr{}
	for i, r := range e.picker.order {
		if _, err := e.node(r, netip.IPv4Unspecified()); err != nil {
			continue
		}
		addrs := e.addrsOf(ctx, r)
		if len(addrs) == 0 {
			continue
		}
		e.aim(ctx, r, addrs)
		for _, a := range addrs {
			if ctx.Err() != nil {
				return
			}
			n, _ := e.node(r, a)
			if d, err := probeRoute(n); err == nil {
				took[i], e.probed[routeKey(r)] = d, a
				break
			}
		}
		slog.Info("route measured", "route", routeKey(r), "handshake", took[i])
	}
	e.picker.ranked(took)
}

// prepare finds the address of r to dial: the first that answers a handshake when there
// are several. The lock is moved to all of them first.
func (e *engine) prepare(ctx context.Context, r pairing.Route) (config.ForeignNode, error) {
	if _, err := e.node(r, netip.IPv4Unspecified()); err != nil {
		return config.ForeignNode{}, err // before the lock moves to it
	}
	addrs := e.addrsOf(ctx, r)
	if len(addrs) == 0 {
		return config.ForeignNode{}, coded(CodeUnreachable, fmt.Errorf("cannot find the server %q", r.Host))
	}
	e.aim(ctx, r, addrs)
	key := routeKey(r)
	if a, ok := e.probed[key]; ok {
		delete(e.probed, key) // reconnects look again
		return e.node(r, a)
	}
	if len(addrs) == 1 {
		return e.node(r, addrs[0])
	}
	for _, a := range addrs {
		if ctx.Err() != nil {
			break
		}
		n, _ := e.node(r, a)
		if _, err := probeRoute(n); err == nil {
			return n, nil
		}
		slog.Debug("address did not answer", "route", key)
	}
	if !e.autoSwitches() {
		return e.node(r, addrs[0]) // nothing else to try: the pool keeps at it
	}
	return config.ForeignNode{}, coded(CodeUnreachable, errors.New("the server did not answer on any address"))
}

// connect brings the pool up on the current route, and in auto on the following ones
// when it fails, each route once; the old pool is closed before the new one dials. ln is
// the SOCKS listener for the first pool.
func (e *engine) connect(ctx context.Context, ln net.Listener) (string, error) {
	var last error
	for range max(1, len(e.picker.order)) {
		r, _ := e.picker.current()
		e.routeEpoch.Add(1)
		if e.hub != nil {
			e.hub.Suspend() // no pipe of the old pool while the lock moves and r is tried
		}
		node, err := e.prepare(ctx, r)
		if err == nil {
			if e.hub == nil {
				e.hub = ingress.StartLocalHub(node, udpMinPipes, udpMaxPipes, ln)
			} else {
				e.hub.Switch(node)
			}
			var exit string
			if exit, err = e.waitForExit(ctx, connectTimeout); err == nil {
				return exit, nil
			}
		}
		last = err
		if ctx.Err() != nil || ErrorCode(err) != CodeUnreachable {
			return "", err // a refused key is refused on every route
		}
		if !e.picker.next() {
			break
		}
		slog.Warn("route failed, trying the next", "route", routeKey(r), "err", err)
	}
	return "", last
}

// usable is rs without the relay routes when the token is the owner's and this device
// has no user of its own for relays: relays never get the owner key.
func (e *engine) usable(rs []pairing.Route) []pairing.Route {
	if !e.cfg.Owner || e.cfg.RelayKey != "" {
		return rs
	}
	var out []pairing.Route
	for _, r := range rs {
		if r.Kind != pairing.RouteRelay {
			out = append(out, r)
		}
	}
	return out
}

// errOwnerKeyToRelay: the owner's key never goes to a relay (the device has no user of
// its own for relays yet).
var errOwnerKeyToRelay = coded(CodeUnreachable, errors.New("the server's own key is not used through a relay"))

// errRelayNoID: a relay route without an id (a token from before relay ids) has no key
// to log in with; the server's next answer brings it.
var errRelayNoID = coded(CodeUnreachable, errors.New("this relay route has no id; connect directly once, or ask for a new token"))

// node is routeNode with the key route r dials with. On a relay that is the key derived
// for that relay's id (tunproto.RelayAuthKey) from the user's key, or from this device's
// own user's on the owner's server; the owner's key itself never goes to a relay.
func (e *engine) node(r pairing.Route, addr netip.Addr) (config.ForeignNode, error) {
	n := routeNode(e.base, r, addr)
	if r.Kind == pairing.RouteRelay {
		if r.ID == "" {
			return config.ForeignNode{}, errRelayNoID
		}
		key := n.AuthToken
		if e.cfg.Owner {
			if e.cfg.RelayKey == "" {
				return config.ForeignNode{}, errOwnerKeyToRelay
			}
			key = e.cfg.RelayKey
		}
		n.AuthToken = tunproto.RelayAuthKey(key, r.ID)
		// The device id comes from the key itself, so one phone is one device on every
		// route of the user. Every stream gets the inner layer with that key: the relay
		// carries what it cannot read, and cannot make a stream of the user's.
		n.DeviceKey, n.E2EKey, n.E2ERelayID = key, key, r.ID
	}
	return n, nil
}

// learn takes the routes of a new Account answer into this connection's choice.
func (e *engine) learn(a *Account, via string, sealed bool) {
	if a == nil || a == e.learned || e.picker == nil {
		return
	}
	e.learned = a
	if via != RouteDirect {
		// Through a relay only a sealed answer (inside the inner layer) names relays;
		// the direct route and the owner come from the server itself only.
		if sealed {
			if rs, changed := mergeSealedRoutes(e.routes, e.usable(a.Routes)); changed {
				e.routes = rs
				e.picker.update(rs)
			}
		}
		return
	}
	if a.Owner {
		e.cfg.Owner = true // the key is the server's own: no relay without a user of its own
		e.routes = e.usable(e.routes)
		e.picker.update(e.routes)
	}
	if rs, changed := mergeRoutes(e.routes, e.usable(a.Routes)); changed {
		e.routes = rs
		e.picker.update(rs)
	}
}
