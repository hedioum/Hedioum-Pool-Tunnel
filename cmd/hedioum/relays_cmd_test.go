package main

import (
	"errors"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

func relayTestCfg() *config.AppConfig {
	return &config.AppConfig{Role: "foreign", AuthToken: "00112233445566778899aabbccddeeff",
		Mimics: []config.MimicListener{{Type: "ssh", Port: 22}, {Type: "tls", Port: 443}}}
}

func TestParseRelayPorts(t *testing.T) {
	cfg := relayTestCfg()
	if eps, err := parseRelayPorts("", cfg); err != nil || eps["ssh"] != 22 || eps["tls"] != 443 {
		t.Fatalf("default ports: %v %v", eps, err)
	}
	if eps, err := parseRelayPorts("tls=8443, ssh=2200", cfg); err != nil || eps["tls"] != 8443 || eps["ssh"] != 2200 || len(eps) != 2 {
		t.Fatalf("ports: %v %v", eps, err)
	}
	for _, bad := range []string{"tls", "tls=0", "nope=443", "tls=443,tls=444", "tls=x"} {
		if _, err := parseRelayPorts(bad, cfg); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseRoutes(t *testing.T) {
	for in, want := range map[string]string{"all": config.RoutesAll, "": config.RoutesAll, "relay": config.RoutesRelay,
		"Relays": config.RoutesRelay, "direct": config.RoutesDirect} {
		if got, err := parseRoutes(in); err != nil || got != want {
			t.Errorf("parseRoutes(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := parseRoutes("both"); err == nil {
		t.Error("parseRoutes accepted both")
	}
}

func TestNewRelayAndTokens(t *testing.T) {
	cfg := relayTestCfg()
	host, ips, ports, sni, pub := "r.example.ir", "203.0.113.5,203.0.113.6", "tls=443", "", ""
	noQR := true
	f := relayFlagSet{host: &host, ips: &ips, ports: &ports, sni: &sni, publicIP: &pub, noQR: &noQR}
	r, err := newRelay(cfg, nil, "tehran", f)
	if err != nil || len(r.Key) != 32 || len(r.IPs) != 2 || r.Eps["tls"] != 443 {
		t.Fatalf("relay %+v %v", r, err)
	}
	if err := config.ValidateRelays(cfg.AuthToken, nil, []config.Relay{r}); err != nil {
		t.Fatal(err)
	}
	if _, err := newRelay(cfg, []config.Relay{r}, "TEHRAN", f); err == nil {
		t.Fatal("the same relay name twice")
	}
	empty := ""
	if _, err := newRelay(cfg, nil, "x", relayFlagSet{host: &empty, ips: &empty, ports: &ports, sni: &sni}); err == nil {
		t.Fatal("a relay without an address")
	}

	// The relay token is the foreign's own address and ports, with the relay's key.
	rt, _, err := pairing.Decode(foreignPairingTokenFor(cfg, "198.51.100.9", r.Key))
	if err != nil || rt.AuthKey != r.Key || rt.ExitIP != "198.51.100.9" || rt.Endpoints["ssh"] != 22 {
		t.Fatalf("relay token %+v %v", rt, err)
	}

	key := users.NewKey()
	decode := func(s string, err error) *pairing.Token {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		tok, _, err := pairing.Decode(s)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	// No relays: the token is the one of v0.13.
	tok := decode(userToken(cfg, config.User{Name: "ali", Key: key}, "198.51.100.9", nil))
	if tok.Routes != nil || tok.ExitIP != "198.51.100.9" {
		t.Fatalf("token without relays: %+v", tok)
	}
	// Every route: this server first.
	tok = decode(userToken(cfg, config.User{Name: "ali", Key: key}, "198.51.100.9", []config.Relay{r}))
	if len(tok.Routes) != 2 || tok.Routes[0].Host != "198.51.100.9" || tok.Routes[1].Name != "tehran" || tok.ExitIP != "198.51.100.9" || tok.AuthKey != key {
		t.Fatalf("all routes: %+v", tok)
	}
	// Relay-only: the token never names this server.
	tok = decode(userToken(cfg, config.User{Name: "only", Key: key, Routes: config.RoutesRelay}, "198.51.100.9", []config.Relay{r}))
	if len(tok.Routes) != 1 || tok.ExitIP != "r.example.ir" || tok.Endpoints["ssh"] != 0 {
		t.Fatalf("relay-only: %+v", tok)
	}
	if _, err := userToken(cfg, config.User{Name: "only", Key: key, Routes: config.RoutesRelay}, "198.51.100.9", nil); !errors.Is(err, users.ErrNoRelayRoute) {
		t.Fatalf("relay-only without relays: %v", err)
	}
}
