package ingress

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"net"
	"os"
	"strings"
	"sync/atomic"

	"github.com/hashicorp/yamux"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/e2e"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// deviceSecret is this installation's secret; nil sends no device id.
var deviceSecret atomic.Pointer[[]byte]

// SetDeviceSecret makes every new pipe name this device to its server (see
// tunproto.StreamDevice). Each server gets its own id, derived from the secret and
// the server's key, so two servers cannot tell they see the same device.
func SetDeviceSecret(secret []byte) {
	if len(secret) == 0 {
		deviceSecret.Store(nil)
		return
	}
	deviceSecret.Store(&secret)
}

// deviceID is this device's id for the server that key opens, or nil.
func deviceID(key string) []byte {
	p := deviceSecret.Load()
	if p == nil {
		return nil
	}
	m := hmac.New(sha256.New, *p)
	m.Write([]byte("hedioum-device-v1\x00"))
	m.Write([]byte(key))
	return m.Sum(nil)[:tunproto.DeviceIDLen]
}

// nameDevice opens the pipe's first stream to say which device it belongs to.
// Nothing is awaited: an older server drops the stream.
func nameDevice(s *yamux.Session, key string) {
	id := deviceID(key)
	if id == nil {
		return
	}
	st, err := s.OpenStream()
	if err != nil {
		return
	}
	_, _ = st.Write(append([]byte{tunproto.StreamDevice}, id...))
	_ = st.Close()
}

// e2eWrap is the inner layer for node's streams, or nil when node is no relay route:
// each stream gets the user's own key, the relay's id and the device id inside.
func e2eWrap(node config.ForeignNode) func(net.Conn) net.Conn {
	if node.E2EKey == "" {
		return nil
	}
	key, id := node.E2EKey, node.E2ERelayID
	dev := deviceID(key)
	return func(c net.Conn) net.Conn { return e2e.Client(c, key, id, dev) }
}

// MachineDeviceSecret is a secret that stays the same on this machine: from its
// machine id when there is one, otherwise new for this run.
func MachineDeviceSecret() []byte {
	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(p); err == nil {
			if id := strings.TrimSpace(string(b)); len(id) >= 16 {
				sum := sha256.Sum256([]byte("hedioum-device-secret-v1\x00" + id))
				return sum[:]
			}
		}
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}
