package client

import (
	"context"
	"log/slog"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// What the app must tell the user about the two sides' protocols.
const (
	CompatUpdateServer = "update_server" // the server is too old for this app
	CompatUpdateApp    = "update_app"    // this app is too old for the server
)

// ServerVer is what the server said about itself, inside the tunnel, and what this
// app makes of it.
type ServerVer struct {
	Protocol int    `json:"protocol"`
	Release  string `json:"release,omitempty"` // "" before protocol 2
	Compat   string `json:"compat,omitempty"`  // "" when the two work together
	// Latest is the version an update of the server installs; Outdated says the server
	// runs an older one (or one too old to tell).
	Latest   string `json:"latest,omitempty"`
	Outdated bool   `json:"outdated,omitempty"`
	// Owner: the key in use is the server's own. A server older than users (v0.13)
	// knows no other key, so every key that works there is its own.
	Owner bool `json:"owner,omitempty"`
}

// usersRelease is the first server release with users and their own keys.
const usersRelease = "0.13.0"

// judged fills in what this app makes of the server's answer and of the account
// question: acct is its answer, silent that it went unanswered. Only a server older
// than users is silent by nature; for a newer one a broken pipe is the likelier cause.
func (v ServerVer) judged(acct *Account, silent bool) *ServerVer {
	v.Latest = targetServerVersion()
	v.Outdated = v.Release == "" || update.Newer(v.Latest, v.Release)
	preUsers := v.Release == "" || update.Newer(usersRelease, v.Release)
	v.Owner = (acct != nil && acct.Owner) || (silent && preUsers)
	return &v
}

// compat compares a server's protocol with ours: each side works with the one before
// and the one after its own.
func compat(server int) string {
	switch {
	case server < tunproto.Protocol-1:
		return CompatUpdateServer
	case server > tunproto.Protocol+1:
		return CompatUpdateApp
	}
	return ""
}

// askVersion asks the server once the tunnel stands, and again a little later when
// the answer got lost. It never holds up the connection.
func (e *engine) askVersion(ctx context.Context) {
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Second):
			}
		}
		p, release, err := e.hub.ServerVersion(ctx)
		if err != nil {
			slog.Debug("server version", "err", err)
			continue
		}
		v := &ServerVer{Protocol: p, Release: release, Compat: compat(p)}
		e.serverVer.Store(v)
		slog.Info("server version", "protocol", p, "release", release, "compat", v.Compat)
		return
	}
}
