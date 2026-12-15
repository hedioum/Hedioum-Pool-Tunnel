//go:build e2e && darwin

package egress

import (
	"net"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// The desktop client's system test runs server and client on one machine. Pinning the
// server's sockets to the real interface keeps its traffic out of the client's TUN.
func init() {
	ifi, err := net.InterfaceByName(os.Getenv("HEDIOUM_E2E_IFACE"))
	if err != nil {
		panic("HEDIOUM_E2E_IFACE: " + err.Error())
	}
	dialControl = func(network, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") { // IPv6 sockets take their own option
				serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, ifi.Index)
				return
			}
			serr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, ifi.Index)
		})
		if err != nil {
			return err
		}
		return serr
	}
}
