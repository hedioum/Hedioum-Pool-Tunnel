package client

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"
)

// peerUID returns the user on the other end of a unix socket, as the kernel knows it.
func peerUID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return -1, errors.New("not a unix socket")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return -1, err
	}
	uid, serr := -1, error(nil)
	err = rc.Control(func(fd uintptr) {
		var x *unix.Xucred
		if x, serr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED); serr == nil {
			uid = int(x.Uid)
		}
	})
	return uid, errors.Join(err, serr)
}
