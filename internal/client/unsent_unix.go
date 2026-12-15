//go:build !windows

package client

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// limitUnsent keeps little unsent data in the kernel: what is queued there goes out
// before anything newer, and on a slow uplink the default buffer holds seconds of it.
func limitUnsent(c net.Conn) {
	if sc, ok := c.(syscall.Conn); ok {
		if raw, err := sc.SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) {
				_ = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_NOTSENT_LOWAT, 64<<10)
			})
		}
	}
}
