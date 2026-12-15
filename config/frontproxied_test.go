package config

import "testing"

func TestFrontProxyLocal(t *testing.T) {
	if _, ok := (&AppConfig{}).FrontProxyLocal("tls"); ok {
		t.Fatal("no front proxy settings means no proxied listener")
	}
	c := &AppConfig{FrontProxy: map[string]int{"tls": 20443, "ssh": 20022}}
	if p, ok := c.FrontProxyLocal("tls"); !ok || p != 20443 {
		t.Fatalf("tls = %d %v", p, ok)
	}
	if _, ok := c.FrontProxyLocal("smtps"); ok {
		t.Fatal("only listed types are behind the proxy")
	}
	if _, ok := c.FrontProxyLocal("ssh"); ok {
		t.Fatal("SSH has no SNI and must never be proxied")
	}
	if c.FrontProxyBind() != "127.0.0.1" {
		t.Fatalf("default bind = %q", c.FrontProxyBind())
	}
	c.ListenBind = "10.0.0.5"
	if c.FrontProxyBind() != "10.0.0.5" {
		t.Fatalf("bind = %q", c.FrontProxyBind())
	}
}

// The front-proxy and pass-through settings survive a save/load round trip, and a config
// without them parses exactly as before.
func TestFrontProxyConfigRoundTrip(t *testing.T) {
	raw := []byte(`{"role":"foreign","auth_token":"x","mimics":[{"type":"tls","port":443}],` +
		`"front_proxy":{"tls":20443},"proxy_protocol":true,` +
		`"sni_passthrough":{"https-alt":{"panel.example.com":"127.0.0.1:2053"}}}`)
	c, err := parseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.FrontProxy["tls"] != 20443 || !c.ProxyProtocol || c.SNIPassthrough["https-alt"]["panel.example.com"] != "127.0.0.1:2053" {
		t.Fatalf("parsed %+v", c)
	}
	old, err := parseConfig([]byte(`{"role":"foreign","auth_token":"x","mimics":[{"type":"tls","port":443}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if old.FrontProxy != nil || old.ListenBind != "" || old.ProxyProtocol || old.SNIPassthrough != nil {
		t.Fatalf("an existing config must not gain sharing settings: %+v", old)
	}
}
