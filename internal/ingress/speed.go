package ingress

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// LinePipe is a pipe of its own for measuring the line to the server: outside the pool,
// without its speed limits, on a port that works. It is dialed only when the user asks
// for a speed test and closed right after, like the hub's speedtest command.
type LinePipe struct {
	sess *yamux.Session
	wrap func(net.Conn) net.Conn // the inner layer on a relay route, or nil
}

// DialLine opens a LinePipe to the port with the quickest answers among those that work.
func (h *LocalHub) DialLine(ctx context.Context) (*LinePipe, error) {
	d := h.cur.Load().dialer
	var best *config.Endpoint
	var bestRTT int64
	d.mu.Lock()
	for i, ep := range d.node.Endpoints {
		e := d.health[ep.Target]
		if e == nil || !e.worked {
			continue
		}
		if rtt := e.rtt.Nanoseconds(); best == nil || rtt > 0 && (bestRTT == 0 || rtt < bestRTT) {
			best, bestRTT = &d.node.Endpoints[i], rtt
		}
	}
	d.mu.Unlock()
	if best == nil {
		return nil, errors.New("no port of the server works now")
	}
	cfg := clientYamuxConfig()
	cfg.MaxStreamWindowSize = 16 << 20 // as the hub's speedtest command: room for a fast line
	type dialed struct {
		s   *yamux.Session
		err error
	}
	done := make(chan dialed, 1)
	go func() {
		s, err := dialEndpoint(*best, d.node.AuthToken, cfg, nil)
		done <- dialed{s, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, r.err
		}
		return &LinePipe{r.s, e2eWrap(d.node)}, nil
	case <-ctx.Done():
		go func() {
			if r := <-done; r.s != nil {
				r.s.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// Speedtest opens a stream on which the server sends (tunproto.SpeedDown) or takes
// (tunproto.SpeedUp) data for about seconds.
func (p *LinePipe) Speedtest(dir byte, seconds uint16) (net.Conn, error) {
	raw, err := p.sess.OpenStream()
	if err != nil {
		return nil, err
	}
	var s net.Conn = raw
	if p.wrap != nil {
		s = p.wrap(raw)
	}
	if err := tunproto.WriteSpeedtestHeader(s, dir, seconds); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Close ends the pipe.
func (p *LinePipe) Close() { p.sess.Close() }

// Speedtest opens a speed test stream on the pool, as an application's connection
// would get one: on a pipe the pool picks, within that pipe's speed limit.
func (h *LocalHub) Speedtest(dir byte, seconds uint16) (net.Conn, error) {
	s, err := h.cur.Load().mgr.GetStreamTCP(h.node.Alias)
	if err != nil {
		return nil, err
	}
	if err := tunproto.WriteSpeedtestHeader(s, dir, seconds); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// ServerVersion asks the server for its protocol and release, inside the tunnel. A
// server from before the question closes the stream: that is protocol 1, no release.
func (h *LocalHub) ServerVersion(ctx context.Context) (protocol int, release string, err error) {
	s, err := h.cur.Load().mgr.GetStreamControl(h.node.Alias)
	if err != nil {
		return 0, "", err
	}
	defer s.Close()
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	_ = s.SetDeadline(time.Now().Add(15 * time.Second))
	if err := tunproto.WriteVersionRequest(s, tunproto.Protocol); err != nil {
		return 0, "", err
	}
	p, v, err := tunproto.ReadVersionReply(s)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return 1, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	return int(p), v, nil
}
