package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// A relay that keeps its pipes up while its foreign is down: auto asks the server once
// the streams have gone quiet long enough, and leaves the route only when the server
// does not answer through it.
func TestRelayLostWhenTheServerIsSilent(t *testing.T) {
	rs := []pairing.Route{relayRoute("a", "198.51.100.1"), directRoute("203.0.113.9")}
	e := newEngine(EngineConfig{Token: testToken("203.0.113.9"), Settings: DefaultSettings()}, func(Event) {})
	e.picker = newRoutePicker(rs, RouteAuto, "relay:a")
	r, _ := e.picker.current()
	e.using = &r
	now := time.Unix(10_000, 0)
	quiet, since := 0, time.Time{}
	asked := 0
	var answer error
	e.relay = relayWatch{
		silence: func() (int, time.Time) { return quiet, since },
		ask:     func(context.Context) error { asked++; return answer },
	}
	ctx := context.Background()

	if e.relayLost(ctx, now) || asked != 0 {
		t.Fatal("asked with every stream answered")
	}
	quiet, since = relayQuietStreams, now.Add(-relayQuietFor/2)
	if e.relayLost(ctx, now) || asked != 0 {
		t.Fatal("asked before the streams were quiet long enough")
	}
	since = now.Add(-relayQuietFor)
	if e.relayLost(ctx, now) || asked != 1 {
		t.Fatal("a server that answers is not a lost route", asked)
	}
	answer = errors.New("closed unanswered")
	if e.relayLost(ctx, now.Add(relayCheckGap/2)) || asked != 1 {
		t.Fatal("asked again too soon", asked)
	}
	if !e.relayLost(ctx, now.Add(relayCheckGap)) || asked != 2 {
		t.Fatal("a silent server through the relay did not count as a lost route", asked)
	}

	// The direct route and a pinned relay are not watched this way.
	d := rs[1]
	e.using = &d
	if e.relayLost(ctx, now.Add(10*relayCheckGap)) {
		t.Error("left the direct route")
	}
	e.using = &r
	e.picker = newRoutePicker(rs, "relay:a", "relay:a")
	if e.relayLost(ctx, now.Add(20*relayCheckGap)) {
		t.Error("left a relay the user pinned")
	}
}
