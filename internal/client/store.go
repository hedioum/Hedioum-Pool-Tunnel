package client

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// Server is one saved foreign server.
type Server struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
	Setup bool   `json:"setup,omitempty"` // this app installed Hedioum on it
	// What the server last said about itself, to warn before the next connection.
	Seen *ServerVer `json:"seen,omitempty"`
	// The user the last Share made on this server (servers that keep users).
	Shared *SharedUser `json:"shared,omitempty"`
	// Routes are the ways to the server (v0.14): the token's direct route as it is, and
	// the relays the server's Account names over that direct route (a relay-only
	// user's are the token's alone). Empty: the token's (files written before v0.14).
	Routes []pairing.Route `json:"routes,omitempty"`
	// Route is the user's choice: "" or "auto", "direct", "relay:NAME".
	Route string `json:"route,omitempty"`
	// LastRoute is the key of the route that last carried a connection; auto tries it first.
	LastRoute string `json:"last_route,omitempty"`
	// Resolved is what each route's host name last resolved to, for when names cannot be
	// looked up (under the kill switch).
	Resolved map[string][]string `json:"resolved,omitempty"`
	// Owner: the token's key is the server's own, as its Account said. Relays never get
	// that key, so relay routes dial with Personal.
	Owner bool `json:"owner,omitempty"`
	// Personal is the user this device made for itself on its owner's server (named
	// owner-<4 hex of the device id>, relay-only): relay routes dial with its key derived
	// for each relay, and it never goes into a token. The direct route and every admin
	// request keep the owner key.
	Personal *SharedUser `json:"personal,omitempty"`
}

// routes are the server's ways to it that this device can use, never none for a valid
// token: with the owner's key, relays only once Personal is there.
func (s Server) routes() []pairing.Route {
	rs := s.allRoutes()
	if !s.Owner || s.Personal != nil {
		return rs
	}
	var out []pairing.Route
	for _, r := range rs {
		if r.Kind != pairing.RouteRelay {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return rs // nothing but relays (cannot be the owner's token): keep them
	}
	return out
}

// allRoutes are the server's ways to it, relays included: the token's direct route as
// it is, then the relays stored (learned from the server itself: over that direct route,
// or sealed through a relay) or else the token's. A token without a direct route (a
// relay-only user's) gives the relays stored, else its own.
func (s Server) allRoutes() []pairing.Route {
	tr, _ := TokenRoutes(s.Token)
	var out []pairing.Route
	for _, r := range tr {
		if r.Kind == pairing.RouteDirect {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		var relays []pairing.Route
		for _, r := range cleanRoutes(s.Routes) {
			if r.Kind == pairing.RouteRelay {
				relays = append(relays, r)
			}
		}
		if len(relays) > 0 {
			return relays
		}
		return tr
	}
	from := cleanRoutes(s.Routes)
	if len(from) == 0 {
		from = tr
	}
	for _, r := range from {
		if r.Kind == pairing.RouteRelay {
			out = append(out, r)
		}
	}
	return cleanRoutes(out)
}

// hasRelays reports whether any route of s is a relay.
func (s Server) hasRelays() bool {
	for _, r := range s.allRoutes() {
		if r.Kind == pairing.RouteRelay {
			return true
		}
	}
	return false
}

// relayKey is the key relay routes dial with: Personal's for the owner's token, else ""
// (the token's own).
func (s Server) relayKey() string {
	if s.Owner && s.Personal != nil {
		return s.Personal.Key
	}
	return ""
}

// routeSetting is Route with auto spelled out.
func (s Server) routeSetting() string {
	if r, err := NormalizeRoute(s.Route); err == nil {
		return r
	}
	return RouteAuto
}

// serverDomain is the name the server presents itself with, or "".
func serverDomain(n config.ForeignNode) string {
	for _, ep := range n.Endpoints {
		if ep.ServerName != "" && net.ParseIP(ep.ServerName) == nil {
			return ep.ServerName
		}
	}
	return ""
}

// Store is the helper's persistent state. It holds pairing secrets, so the file is
// readable by root only; a token leaves the helper only when its owner shares the server.
type Store struct {
	path     string
	aead     cipher.AEAD // seals the file; nil keeps it plain
	OwnerUID int         `json:"owner_uid"`
	OwnerSID string      `json:"owner_sid,omitempty"` // on Windows
	Active   string      `json:"active"`
	Servers  []Server    `json:"servers"`
	Settings Settings    `json:"settings"`
	// Device is this installation's secret (hex): servers of v0.13+ count a user's
	// devices by the id derived from it, not by address.
	Device string `json:"device,omitempty"`
}

// OpenStore loads dir/state.json, or starts empty when it does not exist.
func OpenStore(dir string) (*Store, error) { return openStore(dir, nil) }

func openStore(dir string, aead cipher.AEAD) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "state.json"), aead: aead, Settings: DefaultSettings(), Servers: []Server{}}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if aead != nil {
		n := min(aead.NonceSize(), len(b))
		if b, err = aead.Open(nil, b[:n:n], b[n:], nil); err != nil {
			return nil, fmt.Errorf("damaged state file %s: %w", s.path, err)
		}
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("damaged state file %s: %w", s.path, err)
	}
	if s.Settings.Validate() != nil {
		s.Settings = DefaultSettings()
	}
	return s, nil
}

// ensureDevice gives the installation its secret the first time.
func (s *Store) ensureDevice() {
	if s.Device != "" {
		return
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return
	}
	s.Device = hex.EncodeToString(b)
	if err := s.Save(); err != nil {
		slog.Warn("could not save the device id", "err", err)
	}
}

// Save writes the state atomically.
func (s *Store) Save() error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if s.aead != nil {
		nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+len(b)+s.aead.Overhead())
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		b = s.aead.Seal(nonce, nonce, b, nil)
	}
	return writeFileAtomic(s.path, b, 0o600)
}

// Add validates and stores a token, making it the active server. Adding a token for a
// server already in the list replaces that entry.
func (s *Store) Add(name, token string) (Server, error) {
	token = strings.Join(strings.Fields(token), "")
	node, err := ParseToken(token)
	if err != nil {
		return Server{}, err
	}
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40])
	}
	if name == "" {
		name = node.TargetIP
	}
	var id [4]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Server{}, err
	}
	srv := Server{ID: hex.EncodeToString(id[:]), Name: name, Token: token}
	replaced := false
	for i, old := range s.Servers {
		if sameServer(old.Token, token) {
			srv.ID, srv.Setup = old.ID, old.Setup
			if sameKey(old.Token, token) {
				srv.Owner, srv.Personal = old.Owner, old.Personal
			}
			// A new token brings its own routes; the user's choice stays while it names one.
			if _, ok := findRoute(srv.routes(), old.Route); ok {
				srv.Route = old.Route
			}
			s.Servers[i] = srv
			replaced = true
		}
	}
	if !replaced {
		s.Servers = append(s.Servers, srv)
	}
	s.Active = srv.ID
	return srv, nil
}

// sameKey reports whether two tokens carry the same key.
func sameKey(a, b string) bool {
	ta, _, err := pairing.Decode(a)
	tb, _, err2 := pairing.Decode(b)
	return err == nil && err2 == nil && ta.AuthKey == tb.AuthKey
}

// markOwner records that server id's token is the owner's; it reports a change.
func (s *Store) markOwner(id string) bool {
	for i := range s.Servers {
		if srv := &s.Servers[i]; srv.ID == id && !srv.Owner {
			srv.Owner = true
			return true
		}
	}
	return false
}

// setPersonal stores (or with nil drops) server id's personal user; it reports a change.
func (s *Store) setPersonal(id string, p *SharedUser) bool {
	for i := range s.Servers {
		srv := &s.Servers[i]
		if srv.ID != id {
			continue
		}
		if (srv.Personal == nil) == (p == nil) && (p == nil || *srv.Personal == *p) {
			return false
		}
		srv.Personal = p
		return true
	}
	return false
}

// sameServer reports whether two tokens open the same server: the same direct address
// when both name one, else the same first address and key (one relay can serve several
// servers, so its address alone says nothing).
func sameServer(a, b string) bool {
	ta, va, err := pairing.Decode(a)
	if err != nil || !va {
		return false
	}
	tb, vb, err := pairing.Decode(b)
	if err != nil || !vb {
		return false
	}
	da, okA := findRoute(tokenRoutes(ta), RouteDirect)
	db, okB := findRoute(tokenRoutes(tb), RouteDirect)
	if okA && okB {
		return da.Host == db.Host
	}
	return ta.ExitIP == tb.ExitIP && ta.AuthKey == tb.AuthKey
}

// SetRoute changes how server id is reached: "auto", "direct" or "relay:NAME", which
// must be one of its routes.
func (s *Store) SetRoute(id, route string) error {
	route, err := NormalizeRoute(route)
	if err != nil {
		return err
	}
	for i := range s.Servers {
		srv := &s.Servers[i]
		if srv.ID != id {
			continue
		}
		if route != RouteAuto {
			if _, ok := findRoute(srv.routes(), route); !ok {
				return fmt.Errorf("the server offers no route %q", route)
			}
		}
		srv.Route = route
		if route == RouteAuto {
			srv.Route = ""
		}
		return nil
	}
	return errors.New("unknown server")
}

// learnRoutes takes the relays an Account that came over the direct route named into
// server id (see mergeRoutes: the direct route stays the token's); it reports a change.
func (s *Store) learnRoutes(id string, learned []pairing.Route) bool {
	return s.learnWith(id, learned, mergeRoutes)
}

// learnSealedRoutes is learnRoutes for an Account that came sealed through a relay
// (mergeSealedRoutes).
func (s *Store) learnSealedRoutes(id string, learned []pairing.Route) bool {
	return s.learnWith(id, learned, mergeSealedRoutes)
}

func (s *Store) learnWith(id string, learned []pairing.Route, merge func(have, learned []pairing.Route) ([]pairing.Route, bool)) bool {
	for i := range s.Servers {
		srv := &s.Servers[i]
		if srv.ID != id {
			continue
		}
		rs, changed := merge(srv.allRoutes(), learned)
		if changed {
			srv.Routes = rs
		}
		return changed
	}
	return false
}

// MarkSetup records that this app installed Hedioum on server id.
func (s *Store) MarkSetup(id string) {
	for i := range s.Servers {
		if s.Servers[i].ID == id {
			s.Servers[i].Setup = true
		}
	}
}

// Remove deletes a server; another one, if any, becomes active.
func (s *Store) Remove(id string) bool {
	for i, srv := range s.Servers {
		if srv.ID != id {
			continue
		}
		s.Servers = append(s.Servers[:i], s.Servers[i+1:]...)
		if s.Active == id {
			s.Active = ""
			if len(s.Servers) > 0 {
				s.Active = s.Servers[0].ID
			}
		}
		return true
	}
	return false
}

// Use selects the active server.
func (s *Store) Use(id string) bool {
	for _, srv := range s.Servers {
		if srv.ID == id {
			s.Active = id
			return true
		}
	}
	return false
}

func (s *Store) active() (Server, config.ForeignNode, bool) {
	for _, srv := range s.Servers {
		if srv.ID == s.Active {
			node, err := ParseToken(srv.Token)
			return srv, node, err == nil
		}
	}
	return Server{}, config.ForeignNode{}, false
}
