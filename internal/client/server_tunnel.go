package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// Codes of an update or restart through the tunnel.
const (
	// CodeTunnelUnsupported: the server cannot do it through the tunnel (older than
	// this, not under systemd, or the key is not its own); the app uses SSH instead.
	CodeTunnelUnsupported = "tunnel_unsupported"
	// CodeServerBusy: another change runs on the server, or ran a moment ago.
	CodeServerBusy = "server_busy"
	// CodeNoDirectRoute: the token reaches the server through relays only. A relay never
	// carries a change of the server (it never holds the owner's key): the owner manages
	// the server over its direct route, or over SSH.
	CodeNoDirectRoute = "no_direct_route"
)

// The two changes the owner's app asks for through the tunnel.
const (
	TunnelRestart = "restart"
	TunnelUpdate  = "update"
)

// askServerAdmin sends one server op with the server's own token (tests replace it).
var askServerAdmin = func(ctx context.Context, token string, req users.AdminRequest) (users.AdminReply, error) {
	var r users.AdminReply
	err := withServer(ctx, token, func(ctx context.Context, hub *ingress.LocalHub) error {
		var err error
		r, err = hub.Admin(ctx, req)
		return oldServerError(r, err)
	})
	return r, err
}

// oldServerError reads the answer to a server op: nil when the server answered it
// (refusal or not), CodeTunnelUnsupported when it does not know server ops.
func oldServerError(r users.AdminReply, err error) error {
	if r.Server != nil || r.Code != "" {
		return nil
	}
	if errors.Is(err, ingress.ErrNoAnswer) || err != nil && r.Error != "" {
		// Closed unanswered (older than v0.13, or not the owner's key), or a v0.13
		// server that knows only its users: "unknown request".
		return coded(CodeTunnelUnsupported, errors.New("this server cannot do that through the tunnel"))
	}
	return err
}

// tunnelPoll and tunnelWait pace and bound the wait for the server to come back.
// tunnelConfirm is false only in the test of an update the app never confirms.
var (
	tunnelPoll    = 3 * time.Second
	tunnelWait    = 6 * time.Minute
	tunnelConfirm = true
)

// serverInfo asks what the server runs.
func serverInfo(ctx context.Context, token string) (*users.ServerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	r, err := askServerAdmin(ctx, token, users.AdminRequest{Op: users.OpServer, Target: users.TargetSelf})
	if err != nil {
		return nil, err
	}
	if r.Server == nil {
		return nil, coded(CodeTunnelUnsupported, errors.New("this server cannot do that through the tunnel"))
	}
	return r.Server, nil
}

// refused turns a server's refusal into the app's error.
func refused(r users.AdminReply) error {
	switch r.Code {
	case users.ServerCodeUnsupported:
		return coded(CodeTunnelUnsupported, errors.New(r.Error))
	case users.ServerCodeBusy:
		return coded(CodeServerBusy, errors.New(r.Error))
	}
	return errors.New(r.Error)
}

// TunnelServer updates or restarts the server of token, the server's own, through the
// tunnel: no SSH login. The server's helper does the work after it answered; this side
// then waits for the daemon to come back (a new boot, or the new version) and, for an
// update, confirms it from the new daemon. Without that confirmation within 3 minutes
// the server goes back to the program it ran before.
func TunnelServer(ctx context.Context, token, action string, emit func(SetupEvent)) SetupEvent {
	// The change goes to the server itself (withServer takes the direct route), never
	// through a relay, which refuses it.
	if rs, err := TokenRoutes(token); err == nil {
		if _, ok := findRoute(rs, RouteDirect); !ok {
			return failed(coded(CodeNoDirectRoute, errors.New("this token reaches the server through relays only; a relay never carries a change of the server")))
		}
	}
	emit(SetupEvent{Step: "connect"})
	before, err := serverInfo(ctx, token)
	if err != nil {
		return failed(err)
	}
	req := users.AdminRequest{Target: users.TargetSelf}
	switch action {
	case TunnelRestart:
		if !before.Restart {
			return failed(coded(CodeTunnelUnsupported, errors.New("this server cannot restart through the tunnel")))
		}
		req.Op = users.OpServerRestart
	case TunnelUpdate:
		target := targetServerVersion()
		if !update.Newer(target, before.Version) {
			return SetupEvent{Done: true, Installed: before.Version}
		}
		if !before.Update {
			return failed(coded(CodeTunnelUnsupported, errors.New("this server cannot update through the tunnel")))
		}
		req.Op, req.Version = users.OpServerUpdate, target
	default:
		return failed(fmt.Errorf("unknown action %q", action))
	}
	r, err := askServerAdmin(ctx, token, req)
	switch {
	case err != nil:
		return failed(err)
	case r.Code == users.ServerCodeNotNewer:
		return SetupEvent{Done: true, Installed: before.Version}
	case r.Code != "" || r.Server == nil || r.Server.Job == nil:
		return failed(refused(r))
	}
	job := r.Server.Job.ID
	if action == TunnelUpdate {
		emit(SetupEvent{Step: "download"})
	} else {
		emit(SetupEvent{Step: "restart"})
	}
	confirmed := false
	deadline := time.Now().Add(tunnelWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return failed(ctx.Err())
		case <-time.After(tunnelPoll):
		}
		now, err := serverInfo(ctx, token)
		if err != nil { // down while it restarts
			slog.Debug("server change: waiting", "err", err)
			continue
		}
		j := now.Job
		if j == nil || j.ID != job {
			continue
		}
		switch j.State {
		case users.JobFailed:
			return failed(fmt.Errorf("the server did not do it: %s", j.Error))
		case users.JobReverted:
			return failed(coded(CodeReverted, fmt.Errorf("%s", j.Error)))
		case users.JobInstalled:
			// The new daemon answers through the tunnel: keep it.
			if now.Version != req.Version || now.Boot == before.Boot || confirmed || !tunnelConfirm {
				continue
			}
			emit(SetupEvent{Step: "verify"})
			c, err := askServerAdmin(ctx, token, users.AdminRequest{Op: users.OpServerConfirm, Target: users.TargetSelf})
			if err == nil && c.Code == "" {
				confirmed = true
			}
		case users.JobDone:
			if now.Boot == before.Boot {
				continue // the old daemon still answers
			}
			if action == TunnelUpdate && now.Version != req.Version {
				return failed(coded(CodeReverted, errors.New("the server runs another version than the one installed")))
			}
			if action == TunnelRestart {
				emit(SetupEvent{Step: "verify"})
			}
			return SetupEvent{Done: true, Installed: now.Version}
		}
	}
	if action == TunnelUpdate {
		return failed(coded(CodeReverted, errors.New("the server did not come back in time; it goes back to its old version by itself")))
	}
	return failed(errors.New("the server did not come back in time"))
}

// ServerJob is an update or restart through the tunnel as the apps follow it: the step
// it is at, and once Done how it ended (Code and Error as with SetupEvent).
type ServerJob struct {
	ID     string `json:"id"` // the saved server
	Action string `json:"action"`
	// Seq tells one change from the one before; the "server-tunnel" answer carries it, and
	// the app follows only that change.
	Seq       int64  `json:"seq"`
	Step      string `json:"step,omitempty"`
	Done      bool   `json:"done,omitempty"`
	Installed string `json:"installed,omitempty"`
	Code      string `json:"code,omitempty"`
	Error     string `json:"error,omitempty"`
}

// runServerJob is TunnelServer; tests replace it.
var runServerJob = TunnelServer

// startServerJob starts an update or restart of saved server id through the tunnel and
// returns at once; the status follows it. The token stays inside the service.
func (h *Helper) startServerJob(id, action string) error {
	if action != TunnelUpdate && action != TunnelRestart {
		return errors.New("unknown action")
	}
	token, err := h.serverToken(id)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.job != nil && !h.job.Done {
		return coded(CodeServerBusy, errors.New("a change of a server is under way"))
	}
	j := &ServerJob{ID: id, Action: action, Step: "connect", Seq: time.Now().UnixMilli()}
	if h.job != nil && j.Seq <= h.job.Seq {
		j.Seq = h.job.Seq + 1
	}
	h.job = j
	h.changed()
	run := runServerJob
	go func() {
		ev := run(context.Background(), token, action, func(e SetupEvent) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if e.Step != "" {
				j.Step = e.Step
				h.changed()
			}
		})
		h.mu.Lock()
		defer h.mu.Unlock()
		j.Done, j.Installed, j.Code, j.Error = true, ev.Installed, ev.Code, ev.Error
		if ev.Code == "" && h.tell != nil && h.store.Active == id {
			h.tell("probe") // the tunnel asks the server's version again
		}
		h.changed()
	}()
	return nil
}
