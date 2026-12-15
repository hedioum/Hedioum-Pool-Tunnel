//go:build linux

package netx

import (
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func sockopt(t *testing.T, c net.Conn, level, opt int) int {
	t.Helper()
	raw, err := c.(*net.TCPConn).SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var v int
	var serr error
	if err := raw.Control(func(fd uintptr) { v, serr = syscall.GetsockoptInt(int(fd), level, opt) }); err != nil {
		t.Fatal(err)
	}
	if serr != nil {
		t.Fatal(serr)
	}
	return v
}

// TestListenPublicUsesKernelKeepAlive: a stranger's connection on a public port
// has SO_KEEPALIVE with the kernel's own idle time (as sshd and Apache), not
// Go's 15 s or the tunnel's 60-120 s; after auth it gets the tunnel's.
func TestListenPublicUsesKernelKeepAlive(t *testing.T) {
	b, err := os.ReadFile("/proc/sys/net/ipv4/tcp_keepalive_time")
	if err != nil {
		t.Skip(err)
	}
	kernelIdle, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	ln, err := ListenPublic("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			got <- c
		}
	}()
	d, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c := <-got
	defer c.Close()
	if sockopt(t, c, syscall.SOL_SOCKET, syscall.SO_KEEPALIVE) == 0 {
		t.Fatal("SO_KEEPALIVE is off on a public connection")
	}
	if idle := sockopt(t, c, syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE); idle != kernelIdle {
		t.Fatalf("keep-alive idle %d s, want the kernel's %d s", idle, kernelIdle)
	}
	SetKeepAlive(c)
	if idle := sockopt(t, c, syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE); idle < 60 || idle > 120 {
		t.Fatalf("after auth: keep-alive idle %d s, want 60-120 s", idle)
	}
}
