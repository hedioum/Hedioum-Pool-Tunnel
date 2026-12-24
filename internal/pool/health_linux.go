//go:build linux

package pool

import (
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// tcpStats returns the data segments a TCP connection sent, those it sent again, and
// its smoothed round trip, as the kernel counts them. c may wrap the socket (see
// socketOf).
func tcpStats(c net.Conn) (segs, retrans uint32, rtt time.Duration, ok bool) {
	sc := socketOf(c)
	if sc == nil {
		return 0, 0, 0, false
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return 0, 0, 0, false
	}
	var info *unix.TCPInfo
	var serr error
	if err := raw.Control(func(fd uintptr) {
		info, serr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
	}); err != nil || serr != nil || info == nil {
		return 0, 0, 0, false
	}
	return info.Data_segs_out, info.Total_retrans, time.Duration(info.Rtt) * time.Microsecond, true
}
