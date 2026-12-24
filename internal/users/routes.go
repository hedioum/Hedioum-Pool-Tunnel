package users

import (
	"errors"
	"maps"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// RelayRoute is the route the apps take through a relay.
func RelayRoute(r config.Relay) pairing.Route {
	return pairing.Route{Kind: pairing.RouteRelay, Name: r.Name, ID: r.ID, Host: r.Host, IPs: append([]string(nil), r.IPs...),
		SNI: r.SNI, Endpoints: maps.Clone(r.Eps)}
}

// RoutesFor lists the ways user u may reach the server: the foreign itself (direct,
// when known and the user is not relay-only) first, then one route per relay (unless
// the user is direct-only). With no relays it is nil, so tokens and the account
// answer stay as they were before relays.
func RoutesFor(u config.User, direct *pairing.Route, relays []config.Relay) []pairing.Route {
	if len(relays) == 0 {
		return nil
	}
	var out []pairing.Route
	if u.Routes != config.RoutesRelay && direct != nil && routeUsable(*direct) {
		d := *direct
		d.Kind, d.IPs, d.Endpoints = pairing.RouteDirect, append([]string(nil), d.IPs...), maps.Clone(d.Endpoints)
		out = append(out, d)
	}
	if u.Routes != config.RoutesDirect {
		for _, r := range relays {
			if !u.MayUseRelay(r.ID) {
				continue
			}
			if rr := RelayRoute(r); routeUsable(rr) {
				out = append(out, rr)
			}
		}
	}
	return out
}

// routeUsable: an address and a port, and for a relay its id (the apps' keys for it
// are derived from it).
func routeUsable(r pairing.Route) bool {
	if r.Kind == pairing.RouteRelay && r.ID == "" {
		return false
	}
	return (r.Host != "" || len(r.IPs) > 0) && len(r.Endpoints) > 0
}

// ErrNoRelayRoute: a relay-only user's token needs a relay to name, and the server
// has none.
var ErrNoRelayRoute = errors.New("the user may only use relays, and this server has no relay yet (add one with: hedioum-tunnel relays add NAME)")

// ErrNoRelayAssigned: a relay-only user's token needs a relay to name, and none of the
// server's relays is the user's.
var ErrNoRelayAssigned = errors.New("this user may only use relays and has no relay assigned (give some with: hedioum-tunnel users set NAME --relays NAMES|all)")

// TokenFor turns base, the foreign's own token with the user's key, into the user's
// token: the routes are added and the primary address, SNI and ports (what apps older
// than v0.14 use) are the first route's. A relay-only user never gets the foreign's
// address, nor its persona (it would only tell the token's holder what the foreign wears).
func TokenFor(base pairing.Token, u config.User, direct *pairing.Route, relays []config.Relay) (pairing.Token, error) {
	base.Routes = RoutesFor(u, direct, relays)
	if len(base.Routes) == 0 {
		if u.Routes == config.RoutesRelay {
			if len(relays) > 0 {
				return pairing.Token{}, ErrNoRelayAssigned
			}
			return pairing.Token{}, ErrNoRelayRoute
		}
		return base, nil
	}
	first := base.Routes[0]
	if u.Routes == config.RoutesRelay && first.Kind != pairing.RouteRelay {
		return pairing.Token{}, ErrNoRelayRoute // cannot happen: RoutesFor gives no direct route
	}
	base.ExitIP = first.Host
	if base.ExitIP == "" {
		base.ExitIP = first.IPs[0]
	}
	base.SNI, base.Endpoints = first.SNI, maps.Clone(first.Endpoints)
	if first.Kind == pairing.RouteRelay {
		base.Persona = ""
	}
	return base, nil
}
