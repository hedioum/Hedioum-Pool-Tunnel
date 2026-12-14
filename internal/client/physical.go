package client

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Physical dials out of the machine's real network interface, around the tunnel's
// own routes. Both the tunnel's pipes and direct traffic use it.
type Physical struct {
	ifIndex atomic.Int64 // 0 = unbound (proxy mode, where no routes are changed)
	rx, tx  atomic.Uint64
}

// SetInterface pins new sockets to the interface with this index; 0 unpins.
func (p *Physical) SetInterface(index int) { p.ifIndex.Store(int64(index)) }

// Traffic returns the bytes the tunnel's pipes received and sent.
func (p *Physical) Traffic() (rx, tx uint64) { return p.rx.Load(), p.tx.Load() }

func (p *Physical) control(network, address string, c syscall.RawConn) error {
	index := int(p.ifIndex.Load())
	if index == 0 {
		return nil
	}
	// A socket pinned to a physical interface cannot reach loopback.
	if ap, err := netip.ParseAddrPort(address); err == nil && ap.Addr().IsLoopback() {
		return nil
	}
	var serr error
	if err := c.Control(func(fd uintptr) { serr = bindToInterface(int(fd), network, index) }); err != nil {
		return err
	}
	return serr
}

// DialContext opens a connection outside the tunnel.
func (p *Physical) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 8 * time.Second, Control: p.control}
	return d.DialContext(ctx, network, addr)
}

// ListenPacket opens an unconnected UDP socket outside the tunnel.
func (p *Physical) ListenPacket(ctx context.Context) (net.PacketConn, error) {
	lc := net.ListenConfig{Control: p.control}
	return lc.ListenPacket(ctx, "udp4", "0.0.0.0:0")
}

// DialPipe opens a tunnel pipe and counts its traffic.
func (p *Physical) DialPipe(addr string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c, err := p.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// Keep little unsent data in the kernel: what is queued there goes out before
	// anything newer, and on a slow uplink the default buffer holds seconds of it.
	if sc, ok := c.(syscall.Conn); ok {
		if raw, err := sc.SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) {
				_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, 64<<10)
			})
		}
	}
	return &countedConn{c, p}, nil
}

type countedConn struct {
	net.Conn
	p *Physical
}

func (c *countedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.p.rx.Add(uint64(n))
	return n, err
}

func (c *countedConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.p.tx.Add(uint64(n))
	return n, err
}
