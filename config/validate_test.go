package config

import "testing"

func TestValidate(t *testing.T) {
	ok := []*AppConfig{
		{Role: "foreign", Mimics: []MimicListener{{Type: "ssh", Port: 22}, {Type: "tls", Port: 443}}, HTTPDecoyPort: 80, DecoyPort: 2022},
		{Role: "foreign", Mimics: []MimicListener{{Type: "tls", Port: 443}}, HTTPDecoyPort: -1},
		{Role: "iran", ForeignNodes: []ForeignNode{{Alias: "a", LocalSocksPort: 40001}, {Alias: "b", LocalSocksPort: 40001, SocksBind: "172.17.0.2"}}},
		// Two types behind a front proxy share the public port 443.
		{Role: "foreign", Mimics: []MimicListener{{Type: "tls", Port: 443}, {Type: "smtps", Port: 443}},
			FrontProxy: map[string]int{"tls": 20443, "smtps": 20465}},
	}
	for i, c := range ok {
		if err := c.Validate(); err != nil {
			t.Errorf("valid config %d rejected: %v", i, err)
		}
	}
	bad := []*AppConfig{
		{Role: "foreign", Mimics: []MimicListener{{Type: "tls", Port: 443}, {Type: "https-alt", Port: 443}}},
		{Role: "foreign", Mimics: []MimicListener{{Type: "tls", Port: 80}}, HTTPDecoyPort: 80},
		{Role: "foreign", Mimics: []MimicListener{{Type: "ssh", Port: 22}}, DecoyPort: 22},
		{Role: "foreign", Mimics: []MimicListener{{Type: "tls", Port: 70000}}},
		{Role: "iran", ForeignNodes: []ForeignNode{{Alias: "a", LocalSocksPort: 40001}, {Alias: "a", LocalSocksPort: 40002}}},
		{Role: "iran", ForeignNodes: []ForeignNode{{Alias: "a", LocalSocksPort: 40001}, {Alias: "b", LocalSocksPort: 40001}}},
		{Role: "iran", ForeignNodes: []ForeignNode{{Alias: "a", LocalSocksPort: 0}}},
	}
	for i, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("invalid config %d accepted", i)
		}
	}
}
