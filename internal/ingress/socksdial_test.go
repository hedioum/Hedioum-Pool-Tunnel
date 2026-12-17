package ingress

import (
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// The TUN/gateway engine must dial the SOCKS port where it listens: a port bound to a
// container's veth IP refuses 127.0.0.1 (every gateway client was refused on MikroTik).
func TestSocksDialAddr(t *testing.T) {
	for bind, want := range map[string]string{
		"":           "127.0.0.1:40001",
		"127.0.0.1":  "127.0.0.1:40001",
		"localhost":  "127.0.0.1:40001",
		"0.0.0.0":    "127.0.0.1:40001",
		"::":         "127.0.0.1:40001",
		"172.20.0.2": "172.20.0.2:40001",
		"fd00::2":    "[fd00::2]:40001",
	} {
		if got := socksDialAddr(config.ForeignNode{SocksBind: bind, LocalSocksPort: 40001}); got != want {
			t.Errorf("bind %q: dial %q, want %q", bind, got, want)
		}
	}
}
