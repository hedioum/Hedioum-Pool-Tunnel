package client

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// attachUpdater gives the helper an updater for plat, unless updates are off.
func (h *Helper) attachUpdater(plat updatePlatform) {
	u := newUpdater(h.dir, plat)
	if u == nil {
		return
	}
	u.client = h.updateClient
	u.settings = func() Settings {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.store.Settings
	}
	var w idleWatch
	u.idle = func() bool { return w.idle(h.status()) }
	h.upd = u
}

// updateClient reaches the releases: through the tunnel while it is up, directly while
// it is down. Never directly while it is coming up, or under the kill switch.
func (h *Helper) updateClient() (*http.Client, error) {
	h.mu.Lock()
	state, port := h.event.State, h.store.Settings.SocksPort
	_, locked := h.lock.State()
	h.mu.Unlock()
	t := &http.Transport{
		Proxy:                 func(*http.Request) (*url.URL, error) { return nil, nil },
		DialContext:           (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
	}
	switch {
	case state == StateConnected && h.tunnel != nil:
		if c := h.tunnel(); c != nil {
			return c, nil
		}
		return nil, errors.New("not connected")
	case state == StateConnected:
		proxy := &url.URL{Scheme: "socks5h", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
		t.Proxy = http.ProxyURL(proxy) // names are resolved at the far end
		return &http.Client{Transport: t}, nil
	case state == StateDisconnected && !locked:
		return &http.Client{Transport: t}, nil
	}
	return nil, errors.New("waiting for the connection")
}
