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
}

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
	if !e.autoSwitches() || e.using.Kind != pairing.RouteRelay {
		return false
	}
	w := &e.relay
	if w.silence == nil {
		w.silence, w.ask = e.hub.Silence, e.askServer
	}
	n, from := w.silence()
	if !relayQuiet(n, from, now) || now.Sub(w.checked) < relayCheckGap {
		return false
	}
	w.checked = now
	ctx, cancel := context.WithTimeout(ctx, relayCheckTimeout)
	defer cancel()
	err := w.ask(ctx)
	if err != nil {
		slog.Warn("the relay is up but the server does not answer through it", "route", routeKey(*e.using), "quiet_streams", n, "err", err)
		return true
	}
	return false
}
