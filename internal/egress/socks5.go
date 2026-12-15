package egress

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// SOCKS5 client (RFC 1928, no authentication) used when egress_upstream is set: the
// foreign hands every outgoing TCP stream and UDP datagram to a SOCKS5 proxy on the same
// host (for example the mixed/socks inbound of 3x-ui or xray) instead of dialing the
// destination itself. The proxy then decides what is direct and what goes through WARP.
// There is no fallback: if the proxy is down the connection fails, so traffic meant for
// a proxy never leaves with the server's own address.
//
// The SSRF gate stays in front of the proxy and the proxy is handed the address the
// gate vetted, not the name, so a name that resolves to a public address for the gate
// and to an internal one for the proxy (DNS rebinding) cannot reach this host's
// services. egress_upstream_names opts into sending TCP names (see the docs).

const (
	socksVer      = 0x05
	socksCmdConn  = 0x01
	socksCmdUDP   = 0x03
	socksAtypIPv4 = 0x01
	socksAtypName = 0x03
	socksAtypIPv6 = 0x04
)

// Upstream policy, set once at StartForeignDaemon. egressUpstream is the "IP:port" of
// the SOCKS5 proxy, "" = direct.
var (
	egressUpstream      string
	egressUpstreamNames bool // send TCP destinations by name (opt-in)
)

// configureUpstream applies the upstream settings, refusing anything SaveConfig would
// refuse too, so a hand-edited config cannot point the egress at a remote proxy.
func configureUpstream(cfg *config.AppConfig) error {
	egressUpstream, egressUpstreamNames = "", false
	if cfg.EgressUpstream == "" {
		if cfg.EgressUpstreamNames || cfg.EgressUpstreamRemote {
			return errors.New("egress_upstream_names and egress_upstream_allow_remote need egress_upstream")
		}
		return nil
	}
	norm, err := config.NormalizeEgressUpstream(cfg.EgressUpstream, cfg.EgressUpstreamRemote)
	if err != nil {
		return fmt.Errorf("egress_upstream: %w", err)
	}
	egressUpstream, egressUpstreamNames = norm, cfg.EgressUpstreamNames
	return nil
}

// parsePort reads a destination port, refusing anything outside 1-65535.
func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("invalid port %q", s)
	}
	return p, nil
}

// socksAddr encodes ATYP ADDR PORT. A port of 0 is only meaningful in UDP ASSOCIATE.
func socksAddr(host string, port int) ([]byte, error) {
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("invalid port %d", port)
	}
	var b []byte
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			b = append([]byte{socksAtypIPv4}, ip4...)
		} else {
			b = append([]byte{socksAtypIPv6}, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return nil, fmt.Errorf("invalid host %q", host)
		}
		b = append([]byte{socksAtypName, byte(len(host))}, host...)
	}
	return binary.BigEndian.AppendUint16(b, uint16(port)), nil
}

// socksHandshake dials the proxy, negotiates "no auth" and sends one request. It returns
// the control connection and the address the proxy reported (BND.ADDR:BND.PORT); BND
// is the zero value when the proxy answered with a name.
func socksHandshake(proxy string, cmd byte, host string, port int) (net.Conn, netip.AddrPort, error) {
	var none netip.AddrPort
	addr, err := socksAddr(host, port)
	if err != nil {
		return nil, none, err
	}
	c, err := net.DialTimeout("tcp", proxy, dialTimeout)
	if err != nil {
		return nil, none, fmt.Errorf("upstream proxy: %w", err)
	}
	_ = c.SetDeadline(time.Now().Add(dialTimeout))
	fail := func(err error) (net.Conn, netip.AddrPort, error) {
		c.Close()
		return nil, none, err
	}
	if _, err := c.Write([]byte{socksVer, 1, 0x00}); err != nil {
		return fail(err)
	}
	var sel [2]byte
	if _, err := io.ReadFull(c, sel[:]); err != nil {
		return fail(fmt.Errorf("upstream proxy greeting: %w", err))
	}
	if sel[0] != socksVer || sel[1] != 0x00 {
		return fail(errors.New("upstream proxy requires authentication or is not SOCKS5"))
	}
	if _, err := c.Write(append([]byte{socksVer, cmd, 0x00}, addr...)); err != nil {
		return fail(err)
	}
	var h [4]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return fail(fmt.Errorf("upstream proxy reply: %w", err))
	}
	if h[0] != socksVer || h[2] != 0x00 {
		return fail(errors.New("upstream proxy sent a bad reply"))
	}
	if h[1] != 0x00 {
		return fail(fmt.Errorf("upstream proxy refused (code %d)", h[1]))
	}
	var bnd netip.Addr
	switch h[3] {
	case socksAtypIPv4:
		var a [4]byte
		if _, err := io.ReadFull(c, a[:]); err != nil {
			return fail(err)
		}
		bnd = netip.AddrFrom4(a)
	case socksAtypIPv6:
		var a [16]byte
		if _, err := io.ReadFull(c, a[:]); err != nil {
			return fail(err)
		}
		bnd = netip.AddrFrom16(a).Unmap()
	case socksAtypName:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return fail(err)
		}
		if _, err := io.CopyN(io.Discard, c, int64(l[0])); err != nil {
			return fail(err)
		}
	default:
		return fail(errors.New("upstream proxy sent an unknown address type"))
	}
	var pb [2]byte
	if _, err := io.ReadFull(c, pb[:]); err != nil {
		return fail(err)
	}
	_ = c.SetDeadline(time.Time{})
	var out netip.AddrPort
	if bnd.IsValid() {
		out = netip.AddrPortFrom(bnd, binary.BigEndian.Uint16(pb[:]))
	}
	return c, out, nil
}

// socksDialTCP opens a TCP stream to host:port through the SOCKS5 proxy.
func socksDialTCP(proxy, host, port string) (net.Conn, error) {
	p, err := parsePort(port)
	if err != nil {
		return nil, err
	}
	c, _, err := socksHandshake(proxy, socksCmdConn, host, p)
	return c, err
}

// socksRelay is one UDP ASSOCIATE: a UDP socket connected to the proxy's relay, alive
// while its TCP control connection is. Every datagram names its destination, so one
// relay serves every peer of a UDP association (same mapping as the direct path).
type socksRelay struct {
	conn *net.UDPConn // connected to the relay: nothing else can send to it
	ctl  net.Conn
}

// socksAssociate opens a UDP association on the proxy. The relay address it reports
// must be the proxy's own address (or unspecified, meaning the same host): a proxy
// cannot steer the datagrams to a third host.
func socksAssociate(proxy string) (*socksRelay, error) {
	pap, err := netip.ParseAddrPort(proxy)
	if err != nil {
		return nil, fmt.Errorf("upstream proxy address %q: %w", proxy, err)
	}
	ctl, bnd, err := socksHandshake(proxy, socksCmdUDP, "0.0.0.0", 0)
	if err != nil {
		return nil, err
	}
	paddr := pap.Addr().Unmap()
	relayIP := bnd.Addr()
	switch {
	case !bnd.IsValid() || bnd.Port() == 0:
		ctl.Close()
		return nil, errors.New("upstream proxy did not report a UDP relay address")
	case relayIP.IsUnspecified():
		relayIP = paddr
	case relayIP == paddr, relayIP.IsLoopback() && paddr.IsLoopback():
	default:
		ctl.Close()
		return nil, fmt.Errorf("upstream proxy put its UDP relay on %s, not on the proxy's own address %s", relayIP, paddr)
	}
	u, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(relayIP, bnd.Port())))
	if err != nil {
		ctl.Close()
		return nil, fmt.Errorf("upstream proxy UDP relay: %w", err)
	}
	r := &socksRelay{conn: u, ctl: ctl}
	// The association ends when the control connection closes; then the relay is dead.
	go func() {
		_, _ = io.Copy(io.Discard, ctl)
		u.Close()
	}()
	return r, nil
}

// writeTo sends payload to dst through the relay.
func (r *socksRelay) writeTo(dst netip.AddrPort, payload []byte) error {
	hdr, err := socksAddr(dst.Addr().Unmap().String(), int(dst.Port()))
	if err != nil {
		return err
	}
	pkt := make([]byte, 0, 3+len(hdr)+len(payload))
	pkt = append(append(append(pkt, 0, 0, 0), hdr...), payload...) // RSV RSV FRAG
	_, err = r.conn.Write(pkt)
	return err
}

// errBadDatagram marks a relay datagram that is dropped (not a fatal read error).
var errBadDatagram = errors.New("malformed SOCKS5 UDP datagram")

// parseSocksDatagram splits a relay datagram into its source and payload. RSV must be
// zero, fragments are not supported, and the source must be an address: replies are
// matched against the peers the association sent to, which are always addresses.
func parseSocksDatagram(b []byte) (netip.AddrPort, []byte, error) {
	var none netip.AddrPort
	if len(b) < 4 || b[0] != 0 || b[1] != 0 || b[2] != 0 {
		return none, nil, errBadDatagram
	}
	var addr netip.Addr
	off := 4
	switch b[3] {
	case socksAtypIPv4:
		if len(b) < off+4+2 {
			return none, nil, errBadDatagram
		}
		addr = netip.AddrFrom4([4]byte(b[off : off+4]))
		off += 4
	case socksAtypIPv6:
		if len(b) < off+16+2 {
			return none, nil, errBadDatagram
		}
		addr = netip.AddrFrom16([16]byte(b[off : off+16])).Unmap()
		off += 16
	default:
		return none, nil, errBadDatagram
	}
	port := binary.BigEndian.Uint16(b[off:])
	return netip.AddrPortFrom(addr, port), b[off+2:], nil
}

func (r *socksRelay) Close() {
	r.ctl.Close()
	r.conn.Close()
}
