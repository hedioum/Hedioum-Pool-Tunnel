package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// Ping is how long a round trip takes, in milliseconds; 0 means it did not work.
type Ping struct {
	// Server is to the server and back: over a pipe that is open anyway on the direct
	// route; through a relay, a question the server itself answers (the relay carries it).
	Server int64 `json:"server"`
	Real   int64 `json:"real"` // to a web site and back, through the tunnel
	// Relay, on a relay route only, is to the relay and back over a pipe: the pipes end
	// there, so this is the part of Server the app's own line takes.
	Relay int64 `json:"relay,omitempty"`
}

// pingURL answers with an empty page from a place near the server.
const pingURL = "https://cp.cloudflare.com/generate_204"

// measure runs in the background and only when somebody is looking: requests at a fixed
// pace for hours would be a pattern of their own.
func (e *engine) measure(ctx context.Context) {
	if !e.measuring.CompareAndSwap(false, true) {
		return
	}
	relayed := e.using != nil && e.using.Kind == pairing.RouteRelay
	go func() {
		defer e.measuring.Store(false)
		gen := e.pingGen.Load()
		p := &Ping{}
		d, err := e.hub.Ping()
		switch {
		case err != nil:
		case !relayed:
			p.Server = max(1, d.Milliseconds())
		default:
			p.Relay = max(1, d.Milliseconds())
			if d, err := serverRoundTrip(ctx, e.hub.ServerVersion); err == nil {
				p.Server = max(1, d.Milliseconds())
			}
		}
		if d, err := roundTrip(ctx, &http.Transport{DialContext: e.dialTunnel,
			Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}, pingURL); err == nil {
			p.Real = max(1, d.Milliseconds())
		}
		if e.pingGen.Load() == gen { // not across a change of network
			e.ping.Store(p)
		}
	}()
}

// serverRoundTrip times a version question the server itself answers (the second of
// two, as roundTrip does): through a relay, the way to the server and back.
func serverRoundTrip(ctx context.Context, ask func(context.Context) (int, string, error)) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var took time.Duration
	for range 2 {
		start := time.Now()
		p, _, err := ask(ctx)
		if err != nil {
			return 0, err
		}
		if p < tunproto.Protocol {
			return 0, errors.New("the server did not answer")
		}
		took = time.Since(start)
	}
	return took, nil
}

// roundTrip times the second request of a connection: the first also pays for opening it.
func roundTrip(ctx context.Context, tr *http.Transport, u string) (time.Duration, error) {
	defer tr.CloseIdleConnections()
	c := &http.Client{Timeout: 8 * time.Second, Transport: tr}
	var took time.Duration
	for range 2 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return 0, err
		}
		start := time.Now()
		resp, err := c.Do(req)
		if err != nil {
			return 0, err
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return 0, errors.New(resp.Status)
		}
		took = time.Since(start)
	}
	return took, nil
}
