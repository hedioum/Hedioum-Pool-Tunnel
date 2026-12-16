package egress

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

const (
	udpIdleTimeout  = 60 * time.Second // forget a peer after this much silence
	udpMaxPeers     = 4096             // per-association peer table cap (memory guard)
	udpNameTTL      = 60 * time.Second // cache of vetted target names
	udpMaxLookups   = 16               // concurrent name lookups per association
	udpReadBufSize  = 64 * 1024
	udpJanitorEvery = 15 * time.Second

	udpUpstreamQueue = 32              // datagrams held while the proxy association opens
	udpUpstreamRetry = 2 * time.Second // after a failed association, drop until then
)

// vetUDPHost resolves and vets a UDP target host (the SSRF gate shared with
// TCP); a seam for tests that need a loopback target.
var vetUDPHost = vetted

// udpPeer is a remote endpoint this association has sent to. Only peers may
// answer (port-restricted filtering, like a typical home NAT).
type udpPeer struct {
	reply    tunproto.Addr // address reported as the source of responses
	lastSeen time.Time
}

type queuedDgram struct {
	dst     netip.AddrPort
	payload []byte
}

type udpName struct {
	ip      net.IP
	isV4    bool
	expires time.Time
}

// udpAssoc relays one SOCKS UDP association. All destinations share one socket
// per address family, so the egress has endpoint-independent mapping: every
// peer sees the same source port, which STUN-based hole punching (calls, games)
// relies on. A connected socket per destination, as before, made the egress a
// symmetric NAT.
type udpAssoc struct {
	stream  net.Conn
	writeMu sync.Mutex // response readers share the stream

	mu      sync.Mutex
	socks   map[bool]*net.UDPConn // keyed by "is IPv4"
	peers   map[netip.AddrPort]*udpPeer
	names   map[string]udpName
	lookups int
	closed  bool

	// Upstream proxy (egress_upstream, "" = direct): one UDP association per
	// stream, opened on the first datagram outside a.mu, which only guards the
	// state below.
	upstream    string
	relay       *socksRelay
	relayDial   bool          // an association is being opened
	relayQueue  []queuedDgram // datagrams waiting for it
	relayFailed time.Time     // last failure; datagrams are dropped for udpUpstreamRetry

	drops atomic.Uint64
}

// handleUDPStream relays a UDP association's datagrams to the internet and
// writes responses back on the stream as tunproto datagrams. Every destination
// passes the same SSRF gate as TCP.
func handleUDPStream(stream net.Conn) {
	a := &udpAssoc{
		stream: stream,
		socks:  map[bool]*net.UDPConn{},
		peers:  map[netip.AddrPort]*udpPeer{},
		names:  map[string]udpName{},

		upstream: egressUpstream,
	}
	defer a.close()
	stop := make(chan struct{})
	defer close(stop)
	go a.janitor(stop)

	for {
		addr, payload, err := tunproto.ReadDatagram(stream)
		if err != nil {
			return
		}
		a.send(addr, payload)
	}
}

func (a *udpAssoc) close() {
	a.mu.Lock()
	a.closed = true
	for _, c := range a.socks {
		c.Close()
	}
	if a.relay != nil {
		a.relay.Close()
	}
	a.relayQueue = nil
	a.mu.Unlock()
	if n := a.drops.Load(); n > 0 {
		slog.Debug("udp association dropped datagrams", "count", n)
	}
}

// send forwards one datagram. A literal IP is vetted inline; a name is served
// from the cache or resolved in the background so one slow lookup does not
// stall the other datagrams of the association.
func (a *udpAssoc) send(addr tunproto.Addr, payload []byte) {
	if addr.Domain == "" {
		ip, isV4, err := vetUDPHost(addr.IP.String())
		if err != nil {
			a.blocked(addr, err)
			return
		}
		a.write(ip, isV4, addr, payload)
		return
	}
	a.mu.Lock()
	n, ok := a.names[addr.Domain]
	if ok && time.Now().Before(n.expires) {
		a.mu.Unlock()
		a.write(n.ip, n.isV4, addr, payload)
		return
	}
	if a.lookups >= udpMaxLookups {
		a.mu.Unlock()
		a.drops.Add(1)
		return
	}
	a.lookups++
	a.mu.Unlock()
	go func() {
		ip, isV4, err := vetUDPHost(addr.Domain)
		a.mu.Lock()
		a.lookups--
		if err == nil {
			a.names[addr.Domain] = udpName{ip: ip, isV4: isV4, expires: time.Now().Add(udpNameTTL)}
		}
		a.mu.Unlock()
		if err != nil {
			a.blocked(addr, err)
			return
		}
		a.write(ip, isV4, addr, payload)
	}()
}

func (a *udpAssoc) blocked(addr tunproto.Addr, err error) {
	a.drops.Add(1)
	if errors.Is(err, errBlockedTarget) {
		slog.Warn("blocked SSRF attempt (UDP)", "target", addr.HostPort())
	}
}

// write sends payload to ip:port from the association's socket of that family,
// registering the destination as a peer allowed to answer.
func (a *udpAssoc) write(ip net.IP, isV4 bool, orig tunproto.Addr, payload []byte) {
	nip, ok := netip.AddrFromSlice(ip)
	if !ok {
		return
	}
	dst := netip.AddrPortFrom(nip.Unmap(), orig.Port)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	p := a.peers[dst]
	if p == nil {
		if len(a.peers) >= udpMaxPeers {
			a.mu.Unlock()
			a.drops.Add(1)
			return
		}
		p = &udpPeer{}
		a.peers[dst] = p
	}
	// Report responses under the name the client used, as before.
	p.reply = orig
	p.lastSeen = time.Now()
	if a.upstream != "" {
		// Through the proxy, never directly: no socket of our own is opened.
		r := a.relayLocked(dst, payload)
		a.mu.Unlock()
		if r != nil {
			if err := r.writeTo(dst, payload); err != nil {
				a.drops.Add(1)
			}
		}
		return
	}
	sock, err := a.socketLocked(isV4)
	a.mu.Unlock()
	if err != nil {
		a.drops.Add(1)
		return
	}
	if _, err := sock.WriteToUDPAddrPort(payload, dst); err != nil {
		a.drops.Add(1)
	}
}

// socketLocked returns the association's socket of one family, opening it (and
// its response reader) on first use. a.mu must be held.
func (a *udpAssoc) socketLocked(isV4 bool) (*net.UDPConn, error) {
	if c := a.socks[isV4]; c != nil {
		return c, nil
	}
	network := "udp6"
	if isV4 {
		network = "udp4"
	}
	var laddr *net.UDPAddr
	if egressBindIP != nil && (egressBindIP.To4() != nil) == isV4 {
		laddr = &net.UDPAddr{IP: egressBindIP}
	}
	c, err := listenUDP(network, laddr)
	if err != nil {
		return nil, err
	}
	a.socks[isV4] = c
	go a.readResponses(c)
	return c, nil
}

// readResponses forwards datagrams from known peers back to the hub; anything
// from an address this association never sent to is dropped.
func (a *udpAssoc) readResponses(c *net.UDPConn) {
	buf := make([]byte, udpReadBufSize)
	for {
		n, src, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		src = netip.AddrPortFrom(src.Addr().Unmap(), src.Port())
		a.mu.Lock()
		p := a.peers[src]
		var reply tunproto.Addr
		if p != nil {
			p.lastSeen = time.Now()
			reply = p.reply
		}
		a.mu.Unlock()
		if p == nil {
			a.drops.Add(1)
			continue
		}
		a.writeMu.Lock()
		werr := tunproto.WriteDatagram(a.stream, reply, buf[:n])
		a.writeMu.Unlock()
		if werr != nil {
			return
		}
	}
}

// relayLocked returns the open proxy association, or queues the datagram (opening
// the association in the background) and returns nil. a.mu must be held; the dial
// itself runs without it, so a slow proxy never stalls the association.
func (a *udpAssoc) relayLocked(dst netip.AddrPort, payload []byte) *socksRelay {
	if a.relay != nil {
		return a.relay
	}
	if !a.relayDial && time.Since(a.relayFailed) < udpUpstreamRetry {
		a.drops.Add(1)
		return nil
	}
	if len(a.relayQueue) >= udpUpstreamQueue {
		a.drops.Add(1)
		return nil
	}
	a.relayQueue = append(a.relayQueue, queuedDgram{dst: dst, payload: append([]byte(nil), payload...)})
	if !a.relayDial {
		a.relayDial = true
		go a.openRelay()
	}
	return nil
}

// openRelay opens the stream's UDP association on the proxy and flushes the queue.
func (a *udpAssoc) openRelay() {
	r, err := socksAssociate(a.upstream)
	a.mu.Lock()
	a.relayDial = false
	q := a.relayQueue
	a.relayQueue = nil
	if err != nil || a.closed {
		if err != nil {
			a.relayFailed = time.Now()
		}
		a.mu.Unlock()
		a.drops.Add(uint64(len(q)))
		if err != nil {
			slog.Debug("upstream proxy UDP association failed", "err", err)
		} else {
			r.Close()
		}
		return
	}
	a.relay = r
	a.mu.Unlock()
	go a.readRelay(r)
	for _, d := range q {
		if err := r.writeTo(d.dst, d.payload); err != nil {
			a.drops.Add(1)
		}
	}
}

// readRelay forwards the proxy's datagrams back to the hub. A datagram is accepted
// only if its source is a peer this association sent to, as on the direct path; a
// malformed one, or one from any other address, is dropped. When the association
// dies the next datagram opens a new one.
func (a *udpAssoc) readRelay(r *socksRelay) {
	defer func() {
		a.mu.Lock()
		if a.relay == r {
			a.relay = nil
		}
		a.mu.Unlock()
		r.Close()
	}()
	buf := make([]byte, udpReadBufSize+262) // payload + the largest SOCKS5 UDP header
	for {
		n, err := r.conn.Read(buf)
		if err != nil {
			return
		}
		src, data, err := parseSocksDatagram(buf[:n])
		if err != nil {
			a.drops.Add(1)
			continue
		}
		a.mu.Lock()
		p := a.peers[src]
		var reply tunproto.Addr
		if p != nil {
			p.lastSeen = time.Now()
			reply = p.reply
		}
		a.mu.Unlock()
		if p == nil {
			a.drops.Add(1)
			continue
		}
		a.writeMu.Lock()
		werr := tunproto.WriteDatagram(a.stream, reply, data)
		a.writeMu.Unlock()
		if werr != nil {
			return
		}
	}
}

// janitor forgets idle peers (closing their filter hole) and expired names.
func (a *udpAssoc) janitor(stop <-chan struct{}) {
	t := time.NewTicker(udpJanitorEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-t.C:
			a.mu.Lock()
			for k, p := range a.peers {
				if now.Sub(p.lastSeen) > udpIdleTimeout {
					delete(a.peers, k)
				}
			}
			for k, n := range a.names {
				if now.After(n.expires) {
					delete(a.names, k)
				}
			}
			a.mu.Unlock()
		}
	}
}

// listenUDP opens an association's socket. Only the e2e build sets dialControl, to keep
// the server's own traffic off the interface of a client under test on the same machine.
func listenUDP(network string, laddr *net.UDPAddr) (*net.UDPConn, error) {
	if dialControl == nil {
		return net.ListenUDP(network, laddr)
	}
	addr := ":0"
	if laddr != nil {
		addr = laddr.String()
	}
	pc, err := (&net.ListenConfig{Control: dialControl}).ListenPacket(context.Background(), network, addr)
	if err != nil {
		return nil, err
	}
	return pc.(*net.UDPConn), nil
}
