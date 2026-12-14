package client

import (
	"context"
	"errors"
	"net"
	"time"

	M "github.com/xjasonlyu/tun2socks/v2/metadata"
	"github.com/xjasonlyu/tun2socks/v2/proxy"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
)

var errBlocked = errors.New("blocked by client policy")

// splitProxy decides, per connection arriving from the TUN, between the local
// resolver, the physical interface and the tunnel.
type splitProxy struct {
	tunnel    proxy.Proxy // the hub's SOCKS5 listener
	rules     *Rules
	dns       *Resolver
	physical  *Physical
	blockQUIC bool
}

var _ proxy.Proxy = (*splitProxy)(nil)

func (s *splitProxy) DialContext(ctx context.Context, m *M.Metadata) (net.Conn, error) {
	switch {
	case !m.DstIP.Unmap().Is4():
		return nil, errBlocked
	case m.DstPort == 53:
		here, there := net.Pipe()
		go s.dns.ServeStream(there)
		return here, nil
	case m.DstIP == tunPeer:
		return nil, errBlocked
	case s.rules.DirectIP(m.DstIP):
		return s.physical.DialContext(ctx, "tcp4", m.DestinationAddress())
	}
	return s.tunnel.DialContext(ctx, m)
}

func (s *splitProxy) DialUDP(m *M.Metadata) (net.PacketConn, error) {
	switch {
	case !m.DstIP.Unmap().Is4():
		return nil, errBlocked
	case m.DstPort == 53:
		return s.dns.packetConn(m.UDPAddr()), nil
	case m.DstIP == tunPeer:
		return nil, errBlocked
	case s.rules.DirectIP(m.DstIP):
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.physical.ListenPacket(ctx)
	case s.blockQUIC && m.DstPort == 443:
		return nil, errBlocked
	}
	return s.tunnel.DialUDP(m)
}

// hubProxy hands connections to the hub directly, without a local port that other
// programs could find.
type hubProxy struct{ hub *ingress.LocalHub }

func (h hubProxy) DialContext(_ context.Context, m *M.Metadata) (net.Conn, error) {
	return h.hub.DialTCP(m.DestinationAddress())
}

func (h hubProxy) DialUDP(*M.Metadata) (net.PacketConn, error) { return h.hub.DialUDP() }
