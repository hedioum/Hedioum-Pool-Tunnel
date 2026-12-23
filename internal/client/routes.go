package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// A server can be reached in more than one way (v0.14): directly, or through one of its
// relays. Each way is a pairing.Route; the key is the token's on every one of them.

// Route settings of a saved server.
const (
	RouteAuto     = "auto"   // the default: the last route that worked, others when it fails
	RouteDirect   = "direct" // only the server itself
	routeRelayPre = "relay:" // "relay:NAME": only that relay
)

// Auto switches to the next route after this many whole dials in a row failed, or after
// the pool had no pipe this long.
const (
	routeDialFailures = 3
	routeStall        = 60 * time.Second
	routeProbeTimeout = 10 * time.Second
	resolveTimeout    = 4 * time.Second
	maxRouteAddrs     = 16
	maxRoutes         = 32
)

// RouteInUse is the route a connection runs over, for the apps.
type RouteInUse struct {
	Kind string `json:"kind"`           // pairing.RouteDirect or pairing.RouteRelay
	Name string `json:"name,omitempty"` // the relay's name
	Host string `json:"host,omitempty"` // what the route names: a host name or an address
}

// routeKey names a route the way the route setting does: "direct" or "relay:NAME".
func routeKey(r pairing.Route) string {
	if r.Kind == pairing.RouteRelay {
		return routeRelayPre + r.Name
	}
	return RouteDirect
}

func inUse(r pairing.Route) *RouteInUse {
	return &RouteInUse{Kind: r.Kind, Name: r.Name, Host: r.Host}
}

// NormalizeRoute checks a route setting: "" and "auto" are auto.
func NormalizeRoute(s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "" || s == RouteAuto:
		return RouteAuto, nil
	case s == RouteDirect:
		return s, nil
	case strings.HasPrefix(s, routeRelayPre) && validRelayName(strings.TrimPrefix(s, routeRelayPre)):
		return s, nil
	}
	return "", fmt.Errorf("unknown route %q: use auto, direct or relay:NAME", s)
}

func validRelayName(n string) bool {
	if n == "" || len(n) > 64 {
		return false
	}
	for _, c := range n {
		if c < 0x21 || c == 0x7f {
			return false
		}
	}
	return true
}

// validRoute rejects a route the engine could not dial.
func validRoute(r pairing.Route) bool {
	if r.Kind != pairing.RouteDirect && r.Kind != pairing.RouteRelay || len(r.Endpoints) == 0 {
		return false
	}
	if r.Kind == pairing.RouteRelay && !validRelayName(r.Name) {
		return false
	}
	if r.Host == "" && len(r.IPs) == 0 {
		return false
	}
	for _, p := range r.Endpoints {
		if p < 1 || p > 65535 {
			return false
		}
	}
	return true
}

// cleanRoutes drops invalid routes and later duplicates of a kind and name.
func cleanRoutes(in []pairing.Route) []pairing.Route {
	out := []pairing.Route{}
	seen := map[string]bool{}
	for _, r := range in {
		if r.Kind == pairing.RouteDirect {
			r.Name = ""
		}
		if !validRoute(r) || seen[routeKey(r)] || len(out) == maxRoutes {
			continue
		}
		seen[routeKey(r)] = true
		out = append(out, r)
	}
	return out
}

// tokenRoutes are the ways a token names: its routes, or else (tokens before v0.14) one
// direct route made of its primary address, name and ports.
func tokenRoutes(t *pairing.Token) []pairing.Route {
	if rs := cleanRoutes(t.Routes); len(rs) > 0 {
		return rs
	}
	return []pairing.Route{{Kind: pairing.RouteDirect, Host: t.ExitIP, SNI: t.SNI, Endpoints: t.Endpoints}}
}

// TokenRoutes returns the routes of a pairing token.
func TokenRoutes(raw string) ([]pairing.Route, error) {
	t, v2, err := pairing.Decode(strings.Join(strings.Fields(raw), ""))
	if err != nil || !v2 {
		return nil, errors.New("this is not a valid pairing token")
	}
	return tokenRoutes(t), nil
}

// findRoute is the route with this key.
func findRoute(rs []pairing.Route, key string) (pairing.Route, bool) {
	for _, r := range rs {
		if routeKey(r) == key {
			return r, true
		}
	}
	return pairing.Route{}, false
}

// routeOrder is the order the engine tries routes in. A pinned setting gives that route
// alone (none when the server does not offer it). Auto puts the last route that worked
// first and keeps the others in their stored order.
func routeOrder(rs []pairing.Route, setting, last string) []pairing.Route {
	if setting != "" && setting != RouteAuto {
		if r, ok := findRoute(rs, setting); ok {
			return []pairing.Route{r}
		}
		return nil
	}
	out := make([]pairing.Route, 0, len(rs))
	if r, ok := findRoute(rs, last); ok {
		out = append(out, r)
	}
	for _, r := range rs {
		if routeKey(r) != last {
			out = append(out, r)
		}
	}
	return out
}

// mergeRoutes takes the relays an Account that came over the direct route names into
// the stored routes. The direct route is never changed: it comes from the token alone,
// so no answer can move what the kill switch lets through. The relays become those the
// Account lists, and one it no longer lists is dropped. Routes with no direct route (a
// relay-only user's) learn nothing: their answers only ever come through a relay.
func mergeRoutes(have, learned []pairing.Route) ([]pairing.Route, bool) {
	var out []pairing.Route
	for _, r := range have {
		if r.Kind == pairing.RouteDirect {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return have, false
	}
	for _, r := range cleanRoutes(learned) {
		if r.Kind == pairing.RouteRelay {
			out = append(out, r)
		}
	}
	out = cleanRoutes(out)
	return out, !sameRoutes(have, out)
}

// mergeSealedRoutes takes the relays an Account named that came inside the inner layer
// through a relay: the server's own word, which the relay could neither read nor forge.
// The direct route is never taken from it (it stays the token's), and a list with no
// relay at all changes nothing, so a relay-only app is never left without a route.
func mergeSealedRoutes(have, learned []pairing.Route) ([]pairing.Route, bool) {
	var relays []pairing.Route
	for _, r := range cleanRoutes(learned) {
		if r.Kind == pairing.RouteRelay {
			relays = append(relays, r)
		}
	}
	if len(relays) == 0 {
		return have, false
	}
	var out []pairing.Route
	for _, r := range have {
		if r.Kind == pairing.RouteDirect {
			out = append(out, r)
		}
	}
	out = cleanRoutes(append(out, relays...))
	return out, !sameRoutes(have, out)
}

func sameRoutes(a, b []pairing.Route) bool {
	return fmt.Sprint(a) == fmt.Sprint(b) // maps print sorted
}

// lookupFunc answers a name with its addresses of one family ("ip4" or "ip6").
type lookupFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

// routeAddrs is every address to try for r, in order: the A answers for its host, then
// the AAAA answers, then its own IPs; known stands in for the answers when the name
// cannot be looked up now (under the kill switch nothing may ask the network's DNS).
func routeAddrs(ctx context.Context, lookup lookupFunc, r pairing.Route, known []string) (out, answers []netip.Addr) {
	seen := map[netip.Addr]bool{}
	add := func(a netip.Addr) {
		a = a.Unmap()
		if !a.IsValid() || a.IsUnspecified() || seen[a] || len(out) == maxRouteAddrs {
			return
		}
		seen[a] = true
		out = append(out, a)
	}
	if a, err := netip.ParseAddr(r.Host); err == nil {
		add(a)
	} else if r.Host != "" {
		found := false
		if lookup != nil {
			ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
			for _, fam := range []string{"ip4", "ip6"} {
				as, _ := lookup(ctx, fam, r.Host)
				for _, a := range as {
					found = true
					answers = append(answers, a.Unmap())
					add(a)
				}
			}
			cancel()
		}
		if !found {
			for _, s := range known {
				if a, err := netip.ParseAddr(s); err == nil {
					add(a)
				}
			}
		}
	}
	for _, s := range r.IPs {
		if a, err := netip.ParseAddr(s); err == nil {
			add(a)
		}
	}
	return out, answers
}

// addrStrings writes addresses as text.
func addrStrings(as []netip.Addr) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.String()
	}
	return out
}

// routeNode is the pool's node for route r at address addr: the token's key, the
// route's ports and name.
func routeNode(base config.ForeignNode, r pairing.Route, addr netip.Addr) config.ForeignNode {
	n := base
	n.TargetIP = addr.String()
	n.Endpoints = nil
	for mimic, port := range r.Endpoints {
		sni := r.SNI
		if mimic == "ssh" {
			sni = ""
		}
		n.Endpoints = append(n.Endpoints, config.Endpoint{
			Target:     net.JoinHostPort(addr.String(), strconv.Itoa(port)),
			Mimic:      mimic,
			ServerName: sni,
		})
	}
	sort.Slice(n.Endpoints, func(a, b int) bool { return n.Endpoints[a].Mimic < n.Endpoints[b].Mimic })
	return n
}

// routePicker is the auto choice between routes, without any I/O: the engine tells it
// what happened, and it says which route comes next.
type routePicker struct {
	order []pairing.Route // as routeOrder gave them
	cur   int             // index in order of the route in use or being tried
	auto  bool
	// measured is set once the first connection of a server without a last good route
	// has tried each route and ordered them by handshake time.
	measured bool
}

func newRoutePicker(rs []pairing.Route, setting, last string) *routePicker {
	auto := setting == "" || setting == RouteAuto
	p := &routePicker{order: routeOrder(rs, setting, last), auto: auto}
	// With a route that worked before, or only one route, nothing needs measuring.
	_, known := findRoute(rs, last)
	p.measured = !auto || known || len(p.order) < 2
	return p
}

// current is the route in use or being tried.
func (p *routePicker) current() (pairing.Route, bool) {
	if len(p.order) == 0 {
		return pairing.Route{}, false
	}
	return p.order[p.cur], true
}

// ranked takes the handshake time of each route (0 = it failed) and puts the quickest
// first, the ones that failed last, keeping the stored order between equals.
func (p *routePicker) ranked(took []time.Duration) {
	p.measured = true
	if len(took) != len(p.order) {
		return
	}
	idx := make([]int, len(p.order))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ta, tb := took[idx[a]], took[idx[b]]
		switch {
		case ta == 0 || tb == 0:
			return ta != 0 && tb == 0
		default:
			return ta < tb
		}
	})
	out := make([]pairing.Route, len(idx))
	for i, j := range idx {
		out[i] = p.order[j]
	}
	p.order, p.cur = out, 0
}

// next moves to the following route after the one in use failed; false when there is
// no other (pinned, or one route only).
func (p *routePicker) next() bool {
	if !p.auto || len(p.order) < 2 {
		return false
	}
	p.cur = (p.cur + 1) % len(p.order)
	return true
}

// update takes a new list of routes (learned from the server), keeping the one in use.
func (p *routePicker) update(rs []pairing.Route) {
	if !p.auto {
		return
	}
	cur, ok := p.current()
	if !ok {
		return
	}
	order := routeOrder(rs, RouteAuto, routeKey(cur))
	if len(order) == 0 || routeKey(order[0]) != routeKey(cur) {
		return // the route in use is gone from the list: keep the old one until it fails
	}
	p.order, p.cur = order, 0
}

// switchDue decides whether auto leaves the route in use: after routeDialFailures whole
// dials in a row failed, or after the pool had no pipe for routeStall.
func switchDue(dialFailures int, noPipeSince time.Time, now time.Time) bool {
	if dialFailures >= routeDialFailures {
		return true
	}
	return !noPipeSince.IsZero() && now.Sub(noPipeSince) >= routeStall
}
