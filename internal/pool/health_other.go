//go:build !linux

package pool

import (
	"net"
	"time"
)

// tcpStats: the kernel does not tell here; the health check falls back to the stall
// timer.
func tcpStats(net.Conn) (segs, retrans uint32, rtt time.Duration, ok bool) { return 0, 0, 0, false }
