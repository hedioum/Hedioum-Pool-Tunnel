package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Ping is how long a round trip takes, in milliseconds; 0 means it did not work.
type Ping struct {
	Server int64 `json:"server"` // to the server and back, over a pipe that is open anyway
	Real   int64 `json:"real"`   // to a web site and back, through the tunnel
}

// pingURL answers with an empty page from a place near the server.
const pingURL = "https://cp.cloudflare.com/generate_204"

// measure runs in the background and only when somebody is looking: requests at a fixed
// pace for hours would be a pattern of their own.
func (e *engine) measure(ctx context.Context) {
	if !e.measuring.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer e.measuring.Store(false)
		gen := e.pingGen.Load()
		p := &Ping{}
		if d, err := e.hub.Ping(); err == nil {
			p.Server = max(1, d.Milliseconds())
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
