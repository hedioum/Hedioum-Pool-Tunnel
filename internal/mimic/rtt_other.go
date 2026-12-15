//go:build !linux

package mimic

import (
	"net"
	"time"
)

func tcpTimers(net.Conn) (time.Duration, time.Duration, bool) { return 0, 0, false }
