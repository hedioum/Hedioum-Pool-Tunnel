package client

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// The owner's own devices and the relays: a relay never gets the owner key, so the
// owner's app makes a user of its own on the server for the relay routes (relay-only).
// It is made over the direct route with the owner key (like every admin request),
// reused when it is there already, and made again when someone removed it. It is never
// shared: Share and Show token refuse it.

// PersonalPrefix starts the name of a user an owner's device made for itself.
const PersonalPrefix = "owner-"

// personalName is the name of this device's own user on the server key opens:
// owner-<4 hex of the device id there>.
func personalName(device, key string) string {
	secret, err := hex.DecodeString(device)
	if err != nil || len(secret) == 0 {
		return ""
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("hedioum-device-v1\x00")) // the device id the server sees (ingress)
	m.Write([]byte(key))
	return PersonalPrefix + hex.EncodeToString(m.Sum(nil)[:2])
}

// adminAsk asks the server that token opens (over its direct route); tests replace it.
var adminAsk = func(ctx context.Context, token string, req users.AdminRequest) (users.AdminReply, error) {
	var r users.AdminReply
	err := withServer(ctx, token, func(ctx context.Context, hub *ingress.LocalHub) error {
		var err error
		r, err = hub.Admin(ctx, req)
		return err
	})
	return r, err
}

// ensurePersonal returns the user name on the server that the owner's token opens:
// the one there, or a new one without limits that may only use relays (its key opens
// no direct pipe, and the apps dial a relay with the key derived for it).
func ensurePersonal(ctx context.Context, token, name string) (*SharedUser, error) {
	if name == "" {
		return nil, errors.New("this device has no id yet")
	}
	list, err := adminAsk(ctx, token, users.AdminRequest{Op: "list"})
	if err != nil {
		return nil, err
	}
	relayOnly := config.RoutesRelay
	for _, u := range list.Users {
		if u.Name != name {
			continue
		}
		if u.Routes != config.RoutesRelay || u.Relays != nil {
			// Made before it was relay-only (its key must not open direct pipes), or
			// given only some relays: the owner's device goes through every relay.
			if _, err := adminAsk(ctx, token, users.AdminRequest{Op: "set", Name: name, Limits: users.Limits{Routes: &relayOnly, AllRelays: true}}); err != nil {
				return nil, err
			}
		}
		return &SharedUser{Name: u.Name, Key: u.Key}, nil
	}
	r, err := adminAsk(ctx, token, users.AdminRequest{Op: "add", Name: name, Limits: users.Limits{Routes: &relayOnly}})
	if err != nil {
		return nil, err
	}
	if r.User == nil || len(r.User.Key) != 32 {
		return nil, errors.New("the server answered without a key")
	}
	return &SharedUser{Name: r.User.Name, Key: r.User.Key}, nil
}

// personalFor runs after a connection to server id stood: when its token is the
// owner's (owner: the Account said so now) and it has relay routes, it makes sure this
// device has its own user there for them. It runs in the background; on a failure
// (offline, a server without users) the relays stay unused and the next connection
// tries again. A new key is used from the next connection on.
func (h *Helper) personalFor(ctx context.Context, id string, owner bool) {
	h.mu.Lock()
	if owner && h.store.markOwner(id) {
		if err := h.store.Save(); err != nil {
			slog.Warn("could not save the server", "err", err)
		}
	}
	var srv Server
	found := false
	for _, s := range h.store.Servers {
		if s.ID == id {
			srv, found = s, true
		}
	}
	device := h.store.Device
	h.mu.Unlock()
	if !found || !srv.Owner || !srv.hasRelays() {
		return
	}
	t, _, err := pairing.Decode(srv.Token)
	if err != nil {
		return
	}
	go func() {
		p, err := ensurePersonal(ctx, srv.Token, personalName(device, t.AuthKey))
		if err != nil {
			if ctx.Err() == nil {
				slog.Info("no user of this device for the relays yet; they stay unused", "err", err)
			}
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.store.setPersonal(id, p) {
			slog.Info("this device's own user for the relays", "user", p.Name)
			if err := h.store.Save(); err != nil {
				slog.Warn("could not save the server", "err", err)
			}
		}
	}()
}

// errPersonal: a user an owner's device made for itself is not handed on.
var errPersonal = coded(CodeShareFailed, errors.New("this user belongs to one of the owner's own devices (for the relays) and is not shared"))

// IsPersonal reports whether a user's name is one an owner's device made for itself.
func IsPersonal(name string) bool {
	rest, ok := strings.CutPrefix(name, PersonalPrefix)
	if !ok || len(rest) != 4 {
		return false
	}
	return strings.Trim(rest, "0123456789abcdef") == ""
}
