package pairing

import (
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

func TestFromForeign(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	for name, c := range map[string]struct {
		cfg config.AppConfig
		sni string
		eps map[string]int
	}{
		"current": {config.AppConfig{AuthToken: key, Domain: "vpn.example", Mimics: []config.MimicListener{{Type: "ssh", Port: 22}, {Type: "tls", Port: 4443}}}, "vpn.example", map[string]int{"ssh": 22, "tls": 4443}},
		"sni":     {config.AppConfig{AuthToken: key, Domain: "d", Mimics: []config.MimicListener{{Type: "tls", Port: 443, ServerName: "s"}}}, "s", map[string]int{"tls": 443}},
		"v0.6":    {config.AppConfig{AuthToken: key, ForeignListenPort: 2200}, "", map[string]int{"ssh": 2200}},
		"oldest":  {config.AppConfig{AuthToken: key}, "", map[string]int{"ssh": 22}},
	} {
		got, v2, err := Decode(Encode(FromForeign(&c.cfg, "203.0.113.1")))
		if err != nil || !v2 || got.SNI != c.sni || got.AuthKey != key || len(got.Endpoints) != len(c.eps) {
			t.Errorf("%s: %+v %v", name, got, err)
			continue
		}
		for ty, port := range c.eps {
			if got.Endpoints[ty] != port {
				t.Errorf("%s: %s on %d, want %d", name, ty, got.Endpoints[ty], port)
			}
		}
	}
}
