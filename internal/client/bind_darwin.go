package client

import (
	"strings"

	"golang.org/x/sys/unix"
)

func bindToInterface(fd int, network string, index int) error {
	if strings.HasSuffix(network, "6") {
		return unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, index)
	}
	return unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_BOUND_IF, index)
}

// watchRoutes signals ch whenever the kernel's routing or interface state changes.
func watchRoutes(ch chan<- struct{}) {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err != nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		if _, err := unix.Read(fd, buf); err != nil && err != unix.EINTR {
			unix.Close(fd)
			return
		}
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
