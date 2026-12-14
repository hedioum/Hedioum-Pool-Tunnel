package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

func TestCleanDomain(t *testing.T) {
	for in, want := range map[string]string{
		"": "", " Panel.Example.COM. ": "panel.example.com", "https://a.example.org/": "a.example.org", "xn--mgba3a4f16a.ir": "xn--mgba3a4f16a.ir",
	} {
		if got, err := cleanDomain(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"203.0.113.1", "localhost", "a b.com", "a.com'; reboot; '", "$(id).com", "-a.com", "a..com", "a.com/x", "a.com\nb.com", "سایت.com", "*.a.com", "a_b.com"} {
		if got, err := cleanDomain(in); errorCode(err) != CodeBadDomain {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestDomainPoints(t *testing.T) {
	const own = "own 10.0.0.4\nown 2001:db8::4\n"
	for name, c := range map[string]struct{ out, code string }{
		"right":         {own + "points 203.0.113.1\npoints 203.0.113.1\n", ""},
		"both families": {own + "points 2001:db8::4\npoints 203.0.113.1\n", ""},
		"mapped":        {own + "points ::ffff:203.0.113.1\n", ""},
		"nothing":       {own, CodeDomainUnset},
		"a proxy":       {own + "points 198.51.100.7\n", CodeDomainElsewhere},
		"old IPv6":      {own + "points 2001:db8::9\npoints 203.0.113.1\n", CodeDomainElsewhere},
	} {
		if err := domainPoints(c.out, "a.example.com", "203.0.113.1"); (err == nil) != (c.code == "") || err != nil && errorCode(err) != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWithDomain(t *testing.T) {
	raw := `{"role":"foreign","auth_token":"k","future_field":{"n":12345678901234567},"http_decoy_port":-1,"mimics":[{"type":"ssh","port":22},{"type":"tls","port":443,"server_name":"old"}]}`
	out, err := withDomain([]byte(raw), "a.example.com")
	if err != nil {
		t.Fatal(err)
	}
	var cfg config.AppConfig
	if err := json.Unmarshal(out, &cfg); err != nil || cfg.Domain != "a.example.com" || cfg.Mimics[1].ServerName != "a.example.com" || cfg.Mimics[0].ServerName != "" || cfg.HTTPDecoyPort != -1 || cfg.AuthToken != "k" {
		t.Errorf("%s %v", out, err)
	}
	if !strings.Contains(string(out), "12345678901234567") {
		t.Error("an unknown field was changed")
	}
	if _, err := withDomain([]byte(strings.Replace(raw, "443", "4443", 1)), "a.example.com"); errorCode(err) != CodeNoCertPort {
		t.Error(err)
	}
}
