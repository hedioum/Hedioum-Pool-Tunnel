//go:build !windows

package client

import (
	"errors"
	"fmt"
	"net"
	"os"
	"time"
)

func dialService(socket string) (net.Conn, error) {
	return net.DialTimeout("unix", socket, 3*time.Second)
}

func listenService(socket string) (net.Listener, error) {
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0o666); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// caller names the user at the other end of c, with an error if the service does not take
// orders from them.
func (h *Helper) caller(c net.Conn) (string, error) {
	uid, err := peerUID(c)
	if err != nil {
		return "", err
	}
	if !h.obeys(uid) {
		return fmt.Sprint(uid), errors.New("not the owner")
	}
	return fmt.Sprint(uid), nil
}

// Privileged reports whether this process may change the system.
func Privileged() bool { return os.Geteuid() == 0 }
