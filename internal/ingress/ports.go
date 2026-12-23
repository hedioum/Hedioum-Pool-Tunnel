package ingress

import (
	"errors"
	"net"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"

	mrand "math/rand/v2"
)

// What is known about a port of the server.
const (
	PortUp       = "up"       // carries pipes
	PortReady    = "ready"    // worked at the last try, no pipe on it now
	PortUnstable = "unstable" // just failed once, or fails while an older pipe still works
	PortDown     = "down"     // failed repeatedly
	PortUnknown  = "unknown"  // not tried yet
)

// PortStatus is one entry point of the server as seen from this machine.
type PortStatus struct {
	Mimic  string `json:"mimic"`
	Port   int    `json:"port"`
	State  string `json:"state"`
	Pipes  int    `json:"pipes"`
	Ping   int64  `json:"ping,omitempty"`   // milliseconds
	Reason string `json:"reason,omitempty"` // refused, silent, handshake, lossy or network
}

func failureReason(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, errHandshake):
		return "handshake"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.As(err, &ne) && ne.Timeout():
		return "silent"
	}
	return "network"
}

// Ports reports every endpoint, by port, and whether a Probe is running.
func (h *LocalHub) Ports() ([]PortStatus, bool) {
	cur := h.cur.Load()
	pipes := cur.mgr.PipesByMimic(h.node.Alias)
	eps := cur.dialer.node.Endpoints
	out := make([]PortStatus, 0, len(eps))
	cur.dialer.mu.Lock()
	for _, ep := range eps {
		_, port, _ := net.SplitHostPort(ep.Target)
		p := PortStatus{Mimic: ep.Mimic, Pipes: pipes[ep.Mimic], State: PortUnknown}
		p.Port, _ = strconv.Atoi(port)
		var e epHealth
		if r := cur.dialer.health[ep.Target]; r != nil {
			e = *r
		}
		p.Ping, p.Reason = e.rtt.Milliseconds(), e.reason
		switch {
		case e.fails > 0 && (p.Pipes > 0 || e.fails < epFailThreshold):
			p.State = PortUnstable
		case e.fails > 0:
			p.State = PortDown
		case p.Pipes > 0:
			p.State = PortUp
		case e.worked:
			p.State = PortReady
		}
		out = append(out, p)
	}
	cur.dialer.mu.Unlock()
	sort.Slice(out, func(a, b int) bool { return out[a].Port < out[b].Port })
	return out, h.probing.Load()
}

// Probe tries every port that carries no pipe, twice when the first try fails. It runs
// when the user asks.
func (h *LocalHub) Probe() { h.probe(false) }

// Look tries, once each and one after another with a pause of 1-3 s, the ports that
// carry no pipe and have not been tried yet, so the list of ports is filled in after
// connecting. It costs a short visit to each of those ports per connection, spread out
// so it does not look like a scan; ports already known are left alone.
func (h *LocalHub) Look() { h.probe(true) }

var lookPause = func() time.Duration { return time.Duration(1000+mrand.IntN(2000)) * time.Millisecond }

func (h *LocalHub) probe(gentle bool) {
	if !h.probing.CompareAndSwap(false, true) {
		return
	}
	defer h.probing.Store(false)
	cur := h.cur.Load()
	pipes := cur.mgr.PipesByMimic(h.node.Alias)
	tries := epFailThreshold
	if gentle {
		tries = 1
	}
	var wg sync.WaitGroup
	for _, ep := range cur.dialer.node.Endpoints {
		if h.cur.Load() != cur {
			break // the pool moved to another node: these ports are not used any more
		}
		if pipes[ep.Mimic] > 0 {
			continue
		}
		if gentle {
			cur.dialer.mu.Lock()
			known := cur.dialer.health[ep.Target] != nil
			cur.dialer.mu.Unlock()
			if known {
				continue
			}
		}
		try := func() {
			for range tries {
				if h.cur.Load() != cur {
					return
				}
				rtt, err := ProbeEndpoint(ep, cur.dialer.node.AuthToken)
				if err == nil {
					cur.dialer.recordSuccess(ep.Target)
					cur.dialer.recordRTT(ep.Target, rtt)
					return
				}
				cur.dialer.recordFailure(ep.Target, err)
			}
		}
		if gentle {
			try()
			time.Sleep(lookPause())
			continue
		}
		wg.Go(try)
		time.Sleep(time.Duration(100+mrand.IntN(300)) * time.Millisecond)
	}
	wg.Wait()
}
