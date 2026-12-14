package ingress

import (
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

// PhysicalDialer opens the raw TCP connection a tunnel pipe runs on.
type PhysicalDialer func(addr string, timeout time.Duration) (net.Conn, error)

var physicalDialer atomic.Pointer[PhysicalDialer]

// SetPhysicalDialer overrides how pipes reach the foreign node. The desktop client
// uses it to pin them to the real network interface, so a full-system tunnel never
// carries its own transport. nil restores the default.
func SetPhysicalDialer(d PhysicalDialer) {
	if d == nil {
		physicalDialer.Store(nil)
		return
	}
	physicalDialer.Store(&d)
}

func dialPhysical(addr string, timeout time.Duration) (net.Conn, error) {
	if d := physicalDialer.Load(); d != nil {
		return (*d)(addr, timeout)
	}
	return net.DialTimeout("tcp", addr, timeout)
}

// LocalHub is a single-node hub embedded in another program (the desktop client):
// the same pool and SOCKS5 listener as StartIranHub, without signals or TUN.
type LocalHub struct {
	node   config.ForeignNode
	udpMin int
	udpMax int
	cur    atomic.Pointer[hubCore]
	ln     net.Listener

	probing atomic.Bool
}

// hubCore is what a Reset replaces as a whole.
type hubCore struct {
	mgr    *pool.HubManager
	dialer *endpointDialer
}

// StartLocalHub starts the pool for node and serves SOCKS5 on ln.
func StartLocalHub(node config.ForeignNode, udpMin, udpMax int, ln net.Listener) *LocalHub {
	h := &LocalHub{node: node, udpMin: udpMin, udpMax: udpMax, ln: ln}
	h.cur.Store(h.newCore())
	go func() {
		for {
			c, err := ln.Accept()
			if errors.Is(err, net.ErrClosed) {
				return
			}
			if err != nil {
				time.Sleep(50 * time.Millisecond) // transient, e.g. out of descriptors
				continue
			}
			go handleClientTraffic(c, node.Alias, h.cur.Load().mgr)
		}
	}()
	return h
}

func (h *LocalHub) newCore() *hubCore {
	m := pool.NewHubManager()
	d := newEndpointDialer(h.node)
	d.cfg = clientYamuxConfig()
	m.RegisterNodeSized(h.node, d.dial, h.udpMin, h.udpMax)
	return &hubCore{m, d}
}

// clientYamuxConfig bounds what can queue inside one pipe. The hub's 16 MB window lets
// a download park seconds of data on a slow line, ahead of everything else in the pipe;
// 4 MB still fills a pipe at 250 ms.
func clientYamuxConfig() *yamux.Config {
	c := hubYamuxConfig()
	c.MaxStreamWindowSize = 4 << 20
	c.StreamOpenTimeout = 20 * time.Second
	c.LogOutput = io.Discard
	return c
}

// Reset drops every pipe and dials fresh ones, forgetting endpoint cooldowns. Used
// after a network change or wake, when the old pipes are dead but not yet timed out.
func (h *LocalHub) Reset() { h.cur.Swap(h.newCore()).mgr.Close() }

// Addr is the SOCKS5 listener address.
func (h *LocalHub) Addr() string { return h.ln.Addr().String() }

// Stats reports the pool's live connection counts.
func (h *LocalHub) Stats() pool.PoolStats { return h.cur.Load().mgr.GetStats(h.node.Alias) }

// Ping is a round trip to the server over a pipe that is already open.
func (h *LocalHub) Ping() (time.Duration, error) { return h.cur.Load().mgr.Ping(h.node.Alias) }

// Close stops the listener and drops every pipe.
func (h *LocalHub) Close() {
	h.ln.Close()
	h.cur.Load().mgr.Close()
}
