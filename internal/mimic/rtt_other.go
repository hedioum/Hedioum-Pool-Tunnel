//go:build !linux

package mimic

import (
	"net"
	"time"
)

func tcpRTT(net.Conn) (time.Duration, bool) { return 0, false }
