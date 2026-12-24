//go:build linux

package client

import (
	"net"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

// The apps' pipes are counted connections: the pool's health check still reads the
// socket's TCP counters through them.
func TestCountedPipeShowsTCPCounters(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			buf := make([]byte, 1024)
			for {
				if _, err := c.Read(buf); err != nil {
					return
				}
			}
		}
	}()
	c, err := (&Physical{}).DialPipe(ln.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if segs, _, _, ok := pool.TCPStats(c); !ok || segs == 0 {
		t.Fatalf("segs %d ok %v", segs, ok)
	}
}
