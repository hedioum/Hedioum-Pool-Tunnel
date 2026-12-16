package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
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
	t, v2, err := pairing.Decode(token)
	if err != nil || !v2 {
		return token, nil, nil
	}
	node, err := ParseToken(token)
	if err != nil {
		return token, nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, shareTimeout)
	defer cancel()
	if err := resolveTargets(ctx, node.Endpoints); err != nil {
		return "", nil, coded(CodeShareUnreachable, err)
	}
	node.MinConnections, node.MaxConnections = 1, 1
	hub := ingress.StartLocalHub(node, 0, 0, nil)
	defer hub.Close()
	for hub.Stats().ActiveConns == 0 {
		select {
		case <-ctx.Done():
			return "", nil, coded(CodeShareUnreachable, errors.New("the server did not answer; a new user could not be made"))
		case <-time.After(100 * time.Millisecond):
		}
	}
	list, err := hub.Admin(ctx, users.AdminRequest{Op: "list"})
	if errors.Is(err, ingress.ErrNoAnswer) {
		slog.Info("the server keeps no users for this key; sharing the token as it is")
		return token, nil, nil
	}
	if err != nil {
		return "", nil, coded(CodeShareFailed, fmt.Errorf("the server could not list its users: %w", err))
	}
	if pending != nil && name == "" {
		for _, u := range list.Users {
			if u.Name == pending.Name && u.Key == pending.Key && u.LastSeen.IsZero() {
				t.AuthKey = u.Key
				return pairing.Encode(*t), pending, nil
			}
		}
	}
	if name == "" {
		name = shareUserName()
	}
	r, err := hub.Admin(ctx, users.AdminRequest{Op: "add", Name: name})
	if err != nil {
		return "", nil, coded(CodeShareFailed, fmt.Errorf("the server could not make a new user: %w", err))
	}
	if r.User == nil || len(r.User.Key) != 32 {
		return "", nil, coded(CodeShareFailed, errors.New("the server answered without a key"))
	}
	slog.Info("made a new user to share the server with", "user", r.User.Name)
	t.AuthKey = r.User.Key
	return pairing.Encode(*t), &SharedUser{Name: r.User.Name, Key: r.User.Key}, nil
}

// shareUserName names a user made by Share: the day and a few random letters, so the
// owner can tell them apart in the users list and rename nothing.
func shareUserName() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return "share-" + time.Now().UTC().Format("0102") + "-" + hex.EncodeToString(b)
}
