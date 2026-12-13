package ingress

import (
	"errors"
	"net"
	"sync/atomic"
	"time"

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
	mgr    atomic.Pointer[pool.HubManager]
	ln     net.Listener
}

// StartLocalHub starts the pool for node and serves SOCKS5 on ln.
func StartLocalHub(node config.ForeignNode, udpMin, udpMax int, ln net.Listener) *LocalHub {
	h := &LocalHub{node: node, udpMin: udpMin, udpMax: udpMax, ln: ln}
	h.mgr.Store(h.newManager())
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
			go handleClientTraffic(c, node.Alias, h.mgr.Load())
		}
	}()
	return h
}

func (h *LocalHub) newManager() *pool.HubManager {
	m := pool.NewHubManager()
	m.RegisterNodeSized(h.node, newEndpointDialer(h.node).dial, h.udpMin, h.udpMax)
	return m
}

// Reset drops every pipe and dials fresh ones, forgetting endpoint cooldowns. Used
// after a network change or wake, when the old pipes are dead but not yet timed out.
func (h *LocalHub) Reset() { h.mgr.Swap(h.newManager()).Close() }

// Addr is the SOCKS5 listener address.
func (h *LocalHub) Addr() string { return h.ln.Addr().String() }

// Stats reports the pool's live connection counts.
func (h *LocalHub) Stats() pool.PoolStats { return h.mgr.Load().GetStats(h.node.Alias) }

// Close stops the listener and drops every pipe.
func (h *LocalHub) Close() {
	h.ln.Close()
	h.mgr.Load().Close()
}
