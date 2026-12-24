package client

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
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
	if e.relaySilent() {
		t.Error("the direct route is marked silent")
	}
	e.using = &r
	e.picker = newRoutePicker(rs, "relay:a", "relay:a")
	if e.relayLost(ctx, now.Add(20*relayCheckGap)) {
		t.Error("left a relay the user pinned")
	}
	// It is still watched: the app is told that the server does not answer through it,
	// and the question is asked again until it does.
	if !e.relaySilent() {
		t.Error("a pinned relay that does not reach the server is not marked")
	}
	answer = nil
	e.relayLost(ctx, now.Add(20*relayCheckGap+relayCheckGap/2))
	if !e.relaySilent() {
		t.Error("asked again too soon")
	}
	n := asked
	e.relayLost(ctx, now.Add(21*relayCheckGap))
	if e.relaySilent() || asked != n+1 {
		t.Error("the server answers again, but the route is still marked", asked)
	}
	// Streams that hear back clear it at once.
	answer = errors.New("closed unanswered")
	e.relayLost(ctx, now.Add(30*relayCheckGap))
	quiet = 0
	e.relayLost(ctx, now.Add(30*relayCheckGap+time.Second))
	if e.relaySilent() {
		t.Error("answered streams did not clear the mark")
	}
}

// A relay-only user (one route, so auto cannot move) sees why nothing works.
func TestRelayOnlyUserIsToldTheServerIsSilent(t *testing.T) {
	rs := []pairing.Route{relayRoute("a", "198.51.100.1")}
	e := newEngine(EngineConfig{Token: testToken("203.0.113.9"), Settings: DefaultSettings()}, func(Event) {})
	e.picker = newRoutePicker(rs, RouteAuto, "relay:a")
	r, _ := e.picker.current()
	e.using = &r
	now := time.Unix(10_000, 0)
	e.relay = relayWatch{
		silence: func() (int, time.Time) { return relayQuietStreams, now.Add(-relayQuietFor) },
		ask:     func(context.Context) error { return errors.New("closed unanswered") },
	}
	if e.relayLost(context.Background(), now) {
		t.Error("a single route was left")
	}
	if !e.relaySilent() {
		t.Error("a relay-only user is not told that the server does not answer")
	}
}

// A relay that went unanswered because it is itself gone (no pipe up, or the last dial
// reached no port) is told apart from a silent server behind a live relay.
func TestBlockedRelayIsToldApart(t *testing.T) {
	rs := []pairing.Route{relayRoute("a", "198.51.100.1")}
	e := newEngine(EngineConfig{Token: testToken("203.0.113.9"), Settings: DefaultSettings()}, func(Event) {})
	e.picker = newRoutePicker(rs, RouteAuto, "relay:a")
	r, _ := e.picker.current()
	e.using = &r
	now := time.Unix(10_000, 0)
	up := false
	e.relay = relayWatch{
		silence: func() (int, time.Time) { return relayQuietStreams, now.Add(-relayQuietFor) },
		ask:     func(context.Context) error { return errors.New("e2e: no reply") },
		relayUp: func() bool { return up },
	}
	e.relayCheck(context.Background(), now)
	if !e.relaySilent() || !e.relay.down {
		t.Fatal("a blocked relay was not told as such")
	}
	up = true
	e.relayCheck(context.Background(), now.Add(relayCheckGap))
	if !e.relaySilent() || e.relay.down {
		t.Fatal("a live relay with a silent server was told blocked")
	}
}

// A relay that answers no port says so; one instant failure (the relay restarting,
// the phone moving between networks) does not fail the route at once. (The flag that
// fails it after unreachableAfter is tested in ingress.)
func TestUnreachableRelayMessage(t *testing.T) {
	ingress.SetPhysicalDialer(func(string, time.Duration) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	})
	defer ingress.SetPhysicalDialer(nil)
	node := config.ForeignNode{Alias: "server", TargetIP: "192.0.2.1", AuthToken: "0123456789abcdef0123456789abcdef", MinConnections: 1, MaxConnections: 1,
		E2EKey: "k", E2ERelayID: "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1",
		Endpoints: []config.Endpoint{{Target: "192.0.2.1:443", Mimic: "tls"}, {Target: "192.0.2.1:22", Mimic: "ssh"}}}
	hub := ingress.StartLocalHub(node, 0, 0, nil)
	defer hub.Close()
	r := relayRoute("a", "192.0.2.1")
	e := &engine{hub: hub, using: &r}
	for range 300 {
		if hub.DialFailures() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hub.DialFailures() == 0 || hub.Unreachable() || e.failedDials() >= routeDialFailures {
		t.Fatalf("failures %d, unreachable %v", hub.DialFailures(), hub.Unreachable())
	}
	if err := e.unansweredError(); err.Error() != "the relay did not answer on any port" {
		t.Fatal(err)
	}
	if !hub.LastDialSilent() {
		t.Fatal("the last dial reached no port, but the hub does not say so")
	}
	if e.relayUp() {
		t.Fatal("a relay no port of which answered counts as up")
	}
	d := directRoute("192.0.2.1")
	e.using = &d
	if err := e.unansweredError(); err.Error() != "the server did not answer on any port" {
		t.Fatal(err)
	}
}
