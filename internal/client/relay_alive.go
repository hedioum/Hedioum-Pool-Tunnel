package client

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// A relay whose foreign is down keeps the app's pipes up and closes every stream it
// cannot carry: the no-pipe rule never fires, and nothing works. Auto watches for that:
// when relayQuietStreams streams in a row closed with nothing back over relayQuietFor,
// it asks the server itself, through the relay, for its version. No answer means the
// route is dead end to end, and auto moves on as after a failed dial.
const (
	relayQuietStreams = 5
	relayQuietFor     = 20 * time.Second
	// relayCheckGap is the shortest time between two such questions.
	relayCheckGap = 30 * time.Second
	// relayCheckTimeout bounds one.
	relayCheckTimeout = 10 * time.Second
)

// relayQuiet reports whether the run of unanswered streams (n of them since from) is
// long enough to ask the server whether it is still there.
func relayQuiet(n int, from, now time.Time) bool {
	return n >= relayQuietStreams && !from.IsZero() && now.Sub(from) >= relayQuietFor
}

// relayWatch is that watch; its functions are the hub's, replaced in tests.
type relayWatch struct {
	silence func() (int, time.Time)
	ask     func(ctx context.Context) error // nil error: the server answered through the route
	checked time.Time
	// silent: the last question went unanswered and the streams are still quiet. With
	// no other route to move to (a relay-only user, a pinned relay) the app is told so
	// and the question is asked again every relayCheckGap.
	silent bool
	// down: what went unanswered is the relay itself: no pipe is up, or the last dial
	// to it reached no port (a blocked relay, not a silent server behind it).
	down    bool
	relayUp func() bool // the hub's, replaced in tests
}

// CodeRelayUnreachable: the relay itself does not answer on any port.
const CodeRelayUnreachable = "relay_unreachable"

// relayUp reports whether the relay itself answers: a pipe is up and the last dial to it
// reached a port.
func (e *engine) relayUp() bool {
	return e.hub.Stats().ActiveConns > 0 && !e.hub.LastDialSilent()
}

// CodeRelayNoServer: the relay answers but the server does not answer through it.
const CodeRelayNoServer = "relay_no_server"

// askServer asks the server for its version over the pool. Every server a relay can
// carry to (v0.14+) answers it; a stream that closes unanswered is the relay giving up.
func (e *engine) askServer(ctx context.Context) error {
	p, _, err := e.hub.ServerVersion(ctx)
	if err == nil && p < tunproto.Protocol {
		err = errors.New("the server did not answer through the relay")
	}
	return err
}

// relayLost reports whether auto should leave the relay route in use: its streams stopped
// hearing back and the server itself does not answer through it.
func (e *engine) relayLost(ctx context.Context, now time.Time) bool {
	w := &e.relay
	before := w.checked
	e.relayCheck(ctx, now)
	return w.silent && w.checked != before && e.autoSwitches()
}

// relayCheck asks the server through the relay route in use when its streams have gone
// quiet (at most every relayCheckGap) and notes in silent whether it answered. Any
// relay route is watched, also one auto cannot leave: then the app shows why nothing
// works instead of a silent "connected".
func (e *engine) relayCheck(ctx context.Context, now time.Time) {
	w := &e.relay
	if e.using == nil || e.using.Kind != pairing.RouteRelay {
		w.silent = false
		return
	}
	if w.silence == nil {
		w.silence, w.ask, w.relayUp = e.hub.Silence, e.askServer, e.relayUp
	}
	n, from := w.silence()
	if !relayQuiet(n, from, now) {
		w.silent = false
		return
	}
	if now.Sub(w.checked) < relayCheckGap {
		return
	}
	w.checked = now
	ctx, cancel := context.WithTimeout(ctx, relayCheckTimeout)
	defer cancel()
	err := w.ask(ctx)
	down := err != nil && w.relayUp != nil && !w.relayUp()
	switch {
	case down && (!w.silent || !w.down):
		slog.Warn("the relay did not answer on any port", "route", routeKey(*e.using), "quiet_streams", n, "err", err)
	case err != nil && !down && (!w.silent || w.down):
		slog.Warn("the relay is up but the server does not answer through it", "route", routeKey(*e.using), "quiet_streams", n, "err", err)
	case err == nil && w.silent:
		slog.Info("the server answers through the relay again", "route", routeKey(*e.using))
	}
	w.silent, w.down = err != nil, down
}

// relaySilent reports whether the relay route in use is known not to reach the server.
func (e *engine) relaySilent() bool {
	return e.relay.silent && e.using != nil && e.using.Kind == pairing.RouteRelay
}
