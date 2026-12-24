package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// CodeShareFailed: the server answered but could not make a user to share with.
const CodeShareFailed = "share_failed"

// CodeShareUnreachable: Share needs the server, to make a user there, and it did not
// answer from here.
const CodeShareUnreachable = "share_unreachable"

// shareTimeout bounds asking the server for a new user; the service answers a
// request within 30 s.
const shareTimeout = 25 * time.Second

// SharedUser is the user the last Share made. Opening Share again hands out the same
// user until someone has connected with it, so looking at the page twice does not
// leave unused users on the server.
type SharedUser struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// makeShareToken is ShareToken; tests without a server replace it.
var makeShareToken = ShareToken

// ShareToken returns the token to hand on for a saved server. A server of v0.13 or
// newer, asked with its own key, makes a new user for the person it goes to (or
// hands out pending again while nobody has used it), so the owner's key never
// leaves this device and that person can later be limited or removed alone. A
// user's token, or a server older than users, is handed on as it is (user nil).
func ShareToken(ctx context.Context, token, name string, pending *SharedUser) (string, *SharedUser, error) {
	if IsPersonal(name) {
		return "", nil, errPersonal
	}
	t, v2, err := pairing.Decode(token)
	if err != nil || !v2 {
		return token, nil, nil
	}
	if _, err := ParseToken(token); err != nil {
		return token, nil, nil
	}
	if rs, _ := TokenRoutes(token); !hasDirect(rs) {
		return token, nil, nil // a relay-only user's token: only the owner makes users
	}
	var out string
	var made *SharedUser
	err = withServer(ctx, token, func(ctx context.Context, hub *ingress.LocalHub) error {
		list, err := hub.Admin(ctx, users.AdminRequest{Op: "list"})
		if errors.Is(err, ingress.ErrNoAnswer) {
			slog.Info("the server keeps no users for this key; sharing the token as it is")
			out = token
			return nil
		}
		if err != nil {
			return coded(CodeShareFailed, fmt.Errorf("the server could not list its users: %w", err))
		}
		if pending != nil && name == "" {
			for _, u := range list.Users {
				if u.Name == pending.Name && u.Key == pending.Key && u.LastSeen.IsZero() {
					t.AuthKey = u.Key
					withRoutes(t, u.TokenRoutes)
					out, made = pairing.Encode(*t), pending
					return nil
				}
			}
		}
		if name == "" {
			name = shareUserName()
		}
		r, err := hub.Admin(ctx, users.AdminRequest{Op: "add", Name: name})
		if err != nil {
			return coded(CodeShareFailed, fmt.Errorf("the server could not make a new user: %w", err))
		}
		if r.User == nil || len(r.User.Key) != 32 {
			return coded(CodeShareFailed, errors.New("the server answered without a key"))
		}
		slog.Info("made a new user to share the server with", "user", r.User.Name)
		t.AuthKey = r.User.Key
		withRoutes(t, r.User.TokenRoutes)
		out, made = pairing.Encode(*t), &SharedUser{Name: r.User.Name, Key: r.User.Key}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	return out, made, nil
}

// withServer runs fn over a short-lived connection of one pipe to the server that
// token opens.
func withServer(ctx context.Context, token string, fn func(context.Context, *ingress.LocalHub) error) error {
	node, err := ParseToken(token)
	if err != nil {
		return coded(CodeBadToken, err)
	}
	ctx, cancel := context.WithTimeout(ctx, shareTimeout)
	defer cancel()
	// Managing users goes to the server itself (relays refuse it), with the token's own
	// key: a token that names no direct route is a relay-only user's and manages nothing.
	rs, _ := TokenRoutes(token)
	r, ok := findRoute(rs, RouteDirect)
	if !ok {
		return coded(CodeUsersNotOwner, errors.New("this token reaches the server only through relays; only the server's own token manages it"))
	}
	var lookup lookupFunc = net.DefaultResolver.LookupNetIP
	var known []string
	if f := adminKnown.Load(); f != nil {
		var locked bool
		if known, locked = (*f)(token); locked {
			lookup = nil // the addresses the kill switch lets out (lockState.Admin)
		}
	}
	addrs, _ := routeAddrs(ctx, lookup, r, known)
	if len(addrs) == 0 {
		return coded(CodeShareUnreachable, fmt.Errorf("cannot find the server %q", r.Host))
	}
	node = routeNode(node, r, addrs[0])
	node.MinConnections, node.MaxConnections = 1, 1
	hub := ingress.StartLocalHub(node, 0, 0, nil)
	defer hub.Close()
	for hub.Stats().ActiveConns == 0 {
		select {
		case <-ctx.Done():
			return coded(CodeShareUnreachable, errors.New("the server did not answer"))
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fn(ctx, hub)
}

// adminKnown, when set, gives the direct route's addresses known for a token, and whether
// the kill switch holds: then only those are used, the ones it lets out.
var adminKnown atomic.Pointer[func(token string) (known []string, locked bool)]

// hasDirect reports whether rs has the direct route.
func hasDirect(rs []pairing.Route) bool {
	_, ok := findRoute(rs, RouteDirect)
	return ok
}

// The server closed a question about its users unanswered.
const (
	CodeUsersUnsupported = "users_unsupported" // it is older than v0.13 and keeps no users
	CodeUsersNotOwner    = "users_not_owner"   // the token is a user's, not the server's own
)

// noUsers tells which: a server of v0.13 or newer answers the account question, and
// says there whether the key is its own. A pipe that broke also ends a question
// unanswered; when the account question then says "owner", that is what happened.
func noUsers(ctx context.Context, hub *ingress.LocalHub) error {
	a, err := hub.Account(ctx)
	switch {
	case errors.Is(err, ingress.ErrNoAnswer):
		return coded(CodeUsersUnsupported, errors.New("the server is older than v0.13 and keeps no users"))
	case err != nil:
		return err
	case !a.Owner:
		return coded(CodeUsersNotOwner, errors.New("only the server's own key manages its users"))
	}
	return errors.New("the connection to the server broke; try again")
}

// UserView is a user of the server as the apps show it: everything but the key.
type UserView struct {
	Name       string       `json:"name"`
	Created    time.Time    `json:"created"`
	Disabled   bool         `json:"disabled,omitempty"`
	Expires    time.Time    `json:"expires,omitzero"`
	QuotaBytes int64        `json:"quota_bytes,omitempty"`
	MaxDevices int          `json:"max_devices,omitempty"`
	Used       int64        `json:"used"`
	LastSeen   time.Time    `json:"last_seen,omitzero"`
	Online     int          `json:"online"`
	State      users.Status `json:"state"`
	// Routes, RelayNames and AllRelays (v0.14): how the user may reach the server, and
	// through which relays (by name; AllRelays: every relay, later ones too).
	Routes     string   `json:"routes,omitempty"`
	RelayNames []string `json:"relay_names,omitempty"`
	AllRelays  bool     `json:"all_relays,omitempty"`
}

func viewOf(u users.UserInfo) UserView {
	return UserView{Name: u.Name, Created: u.Created, Disabled: u.Disabled, Expires: u.Expires, QuotaBytes: u.QuotaBytes,
		MaxDevices: u.MaxDevices, Used: u.Used, LastSeen: u.LastSeen, Online: u.Online, State: u.State,
		Routes: u.Routes, RelayNames: u.RelayNames, AllRelays: u.AllRelays}
}

// ManageUsers does one request about the server's users and returns them without
// their keys: the list, or the user it changed.
func ManageUsers(ctx context.Context, token string, req users.AdminRequest) ([]UserView, *UserView, error) {
	list, one, _, err := ManageUsersRelays(ctx, token, req)
	return list, one, err
}

// ManageUsersRelays is ManageUsers with the names of the server's relays (a list only).
func ManageUsersRelays(ctx context.Context, token string, req users.AdminRequest) ([]UserView, *UserView, []string, error) {
	var list []UserView
	var one *UserView
	var relays []string
	err := withServer(ctx, token, func(ctx context.Context, hub *ingress.LocalHub) error {
		r, err := hub.Admin(ctx, req)
		if errors.Is(err, ingress.ErrNoAnswer) {
			return noUsers(ctx, hub)
		}
		if err != nil {
			return err
		}
		for _, u := range r.Users {
			list = append(list, viewOf(u))
		}
		if r.User != nil {
			v := viewOf(*r.User)
			one = &v
		}
		relays = r.Relays
		return nil
	})
	return list, one, relays, err
}

// UserToken is the token of the server's user name, to hand on.
func UserToken(ctx context.Context, token, name string) (string, error) {
	if IsPersonal(name) {
		return "", errPersonal
	}
	t, _, err := pairing.Decode(token)
	if err != nil {
		return "", coded(CodeBadToken, err)
	}
	err = withServer(ctx, token, func(ctx context.Context, hub *ingress.LocalHub) error {
		r, err := hub.Admin(ctx, users.AdminRequest{Op: "list"})
		if errors.Is(err, ingress.ErrNoAnswer) {
			return noUsers(ctx, hub)
		}
		if err != nil {
			return err
		}
		for _, u := range r.Users {
			if u.Name == name {
				t.AuthKey = u.Key
				withRoutes(t, u.TokenRoutes)
				return nil
			}
		}
		return users.ErrNoUser
	})
	if err != nil {
		return "", err
	}
	return pairing.Encode(*t), nil
}

// withRoutes gives t the routes the server lists for its user (v0.14): a relay-only user
// gets the relays alone, and the primary that older apps use is the first of them, since
// the server itself refuses that key. Without a list t stays the owner's token. A
// token with no direct route names no persona: the persona is the foreign's, and it
// would only tell whoever holds the token what the foreign wears.
func withRoutes(t *pairing.Token, rs []pairing.Route) {
	rs = cleanRoutes(rs)
	if len(rs) == 0 {
		return
	}
	t.Routes = rs
	if !slices.ContainsFunc(rs, func(r pairing.Route) bool { return r.Kind == pairing.RouteDirect }) {
		t.Persona = ""
	}
	p := rs[0]
	t.ExitIP, t.SNI, t.Endpoints = p.Host, p.SNI, p.Endpoints
	if t.ExitIP == "" {
		t.ExitIP = p.IPs[0]
	}
}

// shareUserName names a user made by Share: the day and a few random letters, so the
// owner can tell them apart in the users list and rename nothing.
func shareUserName() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return "share-" + time.Now().UTC().Format("0102") + "-" + hex.EncodeToString(b)
}
