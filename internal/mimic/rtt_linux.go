//go:build linux

package mimic

import (
	"net"
	"time"

	"golang.org/x/sys/unix"
)

// tcpTimers returns the kernel's smoothed RTT and retransmission timeout of a
// TCP connection.
func tcpTimers(conn net.Conn) (rtt, rto time.Duration, ok bool) {
	info := tcpInfo(conn)
	if info == nil || info.Rtt == 0 {
		return 0, 0, false
	}
	return time.Duration(info.Rtt) * time.Microsecond, time.Duration(info.Rto) * time.Microsecond, true
}

func tcpInfo(conn net.Conn) *unix.TCPInfo {
	tc, ok := conn.(*net.TCPConn)
	if !ok {
		return nil
	}
	raw, err := tc.SyscallConn()
	if err != nil {
		return nil
	}
	var info *unix.TCPInfo
	var serr error
	if err := raw.Control(func(fd uintptr) {
		info, serr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
	}); err != nil || serr != nil {
		return nil
	}
	return info
}
