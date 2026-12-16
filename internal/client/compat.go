package client

import (
	"context"
	"log/slog"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// What the app must tell the user about the two sides' protocols.
const (
	CompatUpdateServer = "update_server" // the server is too old for this app
	CompatUpdateApp    = "update_app"    // this app is too old for the server
)

// ServerVer is what the server said about itself, inside the tunnel.
type ServerVer struct {
	Protocol int    `json:"protocol"`
	Release  string `json:"release,omitempty"` // "" before protocol 2
	Compat   string `json:"compat,omitempty"`  // "" when the two work together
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
