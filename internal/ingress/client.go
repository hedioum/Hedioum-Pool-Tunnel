package ingress

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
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
	return netx.Dialer(timeout).Dial("tcp", addr) // with the OS keep-alive
}

// LocalHub is a single-node hub embedded in another program (the desktop client):
// the same pool and SOCKS5 listener as StartIranHub, without signals or TUN. Without a
// listener only DialTCP and DialUDP reach it, so no other program on the device can.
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
	h.cur.Store(h.newCore(node))
	if ln == nil {
		return h
	}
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

func (h *LocalHub) newCore(node config.ForeignNode) *hubCore {
	m := pool.NewHubManager()
	if w := e2eWrap(node); w != nil {
		m.SetStreamWrap(w)
	}
	d := newEndpointDialer(node)
	d.cfg = clientYamuxConfig()
	m.RegisterNodeSized(node, d.dial, h.udpMin, h.udpMax)
	return &hubCore{m, d}
}

// clientYamuxConfig bounds what can queue inside one pipe. A download may have a whole
// window in flight; on a slow line that sits in the line's queue ahead of every other
// stream, and a video beside it freezes. In the stall lab (scripts/stall-lab.sh, 40/10
// Mbit/s, 120 ms, 1% loss, a bulk download beside two videos; 4 to 6 runs each) 4 MB
// froze 7-48% of the videos, 2 MB 0-5%, 1 MB 0-4%. One download got 29, 25 and 20
// Mbit/s there, and 57, 52 and 39 Mbit/s on an 80 Mbit/s line.
func clientYamuxConfig() *yamux.Config {
	c := hubYamuxConfig()
	c.MaxStreamWindowSize = 2 << 20
	c.StreamOpenTimeout = 20 * time.Second
	c.LogOutput = io.Discard
	return c
}

// Reset drops every pipe and dials fresh ones, forgetting endpoint cooldowns. Used
// after a network change or wake, when the old pipes are dead but not yet timed out.
func (h *LocalHub) Reset() { h.cur.Swap(h.newCore(h.cur.Load().dialer.node)).mgr.Close() }

// Switch moves the pool to another node with the same alias (another route or address of
// the same server). Every pipe of the old one is closed before the first new one is
// dialed, so the two never carry pipes at once; requests in between fail. The SOCKS
// listener stays.
func (h *LocalHub) Switch(node config.ForeignNode) {
	node.Alias = h.node.Alias
	h.cur.Load().mgr.Close()
	h.cur.Store(h.newCore(node))
}

// DialFailures is how many whole dials in a row (every port tried) failed since a pipe
// last opened.
func (h *LocalHub) DialFailures() int { return int(h.cur.Load().dialer.failRun.Load()) }

// Unreachable reports whether, on a relay route, the whole dials reached no port at
// all for unreachableAfter: every port tried timed out or was refused before a
// handshake began (a blocked relay).
func (h *LocalHub) Unreachable() bool { return h.cur.Load().dialer.unreachable.Load() }

// LastDialSilent reports whether, on a relay route, the last whole dial reached no port.
func (h *LocalHub) LastDialSilent() bool { return h.cur.Load().dialer.lastSilent.Load() }

// Suspend drops every pipe and dials none until Reset: there is no network.
func (h *LocalHub) Suspend() { h.cur.Load().mgr.Close() }

// Check drops the pipes that no longer answer and keeps the others.
func (h *LocalHub) Check() {
	c := h.cur.Load()
	c.dialer.freshStart() // a refusal run on another network says nothing now
	c.mgr.Check(h.node.Alias)
}

// Addr is the SOCKS5 listener address.
func (h *LocalHub) Addr() string { return h.ln.Addr().String() }

// Stats reports the pool's live connection counts.
func (h *LocalHub) Stats() pool.PoolStats { return h.cur.Load().mgr.GetStats(h.node.Alias) }

// Ping is a round trip to the server over a pipe that is already open.
func (h *LocalHub) Ping() (time.Duration, error) { return h.cur.Load().mgr.Ping(h.node.Alias) }

// Close stops the listener and drops every pipe.
func (h *LocalHub) Close() {
	if h.ln != nil {
		h.ln.Close()
	}
	h.cur.Load().mgr.Close()
}

// DialTCP opens a connection that leaves from the foreign node.
func (h *LocalHub) DialTCP(target string) (net.Conn, error) {
	s, err := h.cur.Load().mgr.GetStreamTCP(h.node.Alias)
	if err != nil {
		return nil, err
	}
	if err := tunproto.WriteTCPHeader(s, target); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// DialUDP opens a packet connection whose datagrams leave from the foreign node.
func (h *LocalHub) DialUDP() (net.PacketConn, error) {
	s, err := h.cur.Load().mgr.GetStreamUDP(h.node.Alias)
	if err != nil {
		return nil, err
	}
	if err := tunproto.WriteUDPHeader(s); err != nil {
		s.Close()
		return nil, err
	}
	c := &hubPacketConn{Conn: s, out: make(chan hubDatagram, udpQueueDepth), done: make(chan struct{})}
	go c.send()
	return c, nil
}

type hubDatagram struct {
	to   tunproto.Addr
	data []byte
}

// hubPacketConn carries datagrams over one tunnel stream.
type hubPacketConn struct {
	net.Conn
	out  chan hubDatagram
	done chan struct{}
	once sync.Once
}

func (c *hubPacketConn) send() {
	for {
		select {
		case <-c.done:
			return
		case d := <-c.out:
			if tunproto.WriteDatagram(c.Conn, d.to, d.data) != nil {
				c.Close()
				return
			}
		}
	}
}

// WriteTo never blocks: on a congested tunnel the datagram is lost, as on any network.
func (c *hubPacketConn) WriteTo(b []byte, to net.Addr) (int, error) {
	u, ok := to.(*net.UDPAddr)
	if !ok {
		return 0, errors.New("not a UDP address")
	}
	select {
	case <-c.done:
		return 0, net.ErrClosed
	case c.out <- hubDatagram{tunproto.AddrFromUDP(u), append([]byte(nil), b...)}:
	default:
	}
	return len(b), nil
}

func (c *hubPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	from, data, err := tunproto.ReadDatagram(c.Conn)
	if err != nil {
		return 0, nil, err
	}
	return copy(b, data), &net.UDPAddr{IP: from.IP, Port: int(from.Port)}, nil
}

func (c *hubPacketConn) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

// Silence is the run of streams in a row that closed without a byte back, and when it
// began (see pool.Answers): pipes that stay up while nothing answers, such as a relay
// whose foreign is down.
func (h *LocalHub) Silence() (int, time.Time) { return h.cur.Load().mgr.Silence(h.node.Alias) }
