package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	// Added again under the same name (after a remove): a new id, so new derived keys.
	if again, err := newRelay(cfg, nil, "tehran", f); err != nil || again.ID == "" || again.ID == r.ID || again.Key == r.Key {
		t.Fatalf("added again: %+v %v", again, err)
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
	if len(tok.Routes) != 2 || tok.Routes[0].Host != "198.51.100.9" || tok.Routes[1].Name != "tehran" || tok.Routes[1].ID != r.ID || tok.ExitIP != "198.51.100.9" || tok.AuthKey != key {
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

// 'relays set' changes only the flags given and keeps the relay's key and date.
func TestSetRelay(t *testing.T) {
	cfg := relayTestCfg()
	host, ips, ports, sni, pub := "r.example.ir", "203.0.113.5", "", "", ""
	noQR := false
	f := relayFlagSet{host: &host, ips: &ips, ports: &ports, sni: &sni, publicIP: &pub, noQR: &noQR}
	r, err := newRelay(cfg, nil, "tehran", f)
	if err != nil {
		t.Fatal(err)
	}
	ports = "ssh=2200,postgres=5432"
	got, err := setRelay(cfg, r, f, map[string]bool{"ports": true})
	if err != nil || got.Key != r.Key || r.ID == "" || got.ID != r.ID || !got.Created.Equal(r.Created) || got.Host != "r.example.ir" || len(got.IPs) != 1 ||
		got.Eps["ssh"] != 2200 || got.Eps["postgres"] != 5432 || len(got.Eps) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	if err := config.ValidateRelays(cfg.AuthToken, nil, []config.Relay{got}); err != nil {
		t.Fatal(err)
	}
	ips, host = "", "198.51.100.9"
	if got, err = setRelay(cfg, got, f, map[string]bool{"ip": true, "host": true}); err != nil || got.Host != "198.51.100.9" || got.IPs != nil || got.Eps["ssh"] != 2200 {
		t.Fatalf("%+v %v", got, err)
	}
	host = ""
	if _, err := setRelay(cfg, got, f, map[string]bool{"host": true}); err == nil {
		t.Error("a relay left with no address")
	}
	for _, given := range []map[string]bool{{}, {"public-ip": true, "sni": true}, {"no-qr": true, "sni": true}} {
		if _, err := setRelay(cfg, got, f, given); err == nil {
			t.Errorf("%v accepted", given)
		}
	}
	ports = "nope=1"
	if _, err := setRelay(cfg, got, f, map[string]bool{"ports": true}); err == nil {
		t.Error("an unknown mimic accepted")
	}
}

// The relay box prints the exact line, with its name from the relay token.
func TestRelaySetLine(t *testing.T) {
	cfg := &config.AppConfig{Role: "relay", Mimics: []config.MimicListener{{Type: "tls", Port: 443}, {Type: "ssh", Port: 22}}}
	if got := relaySetLine(cfg, "203.0.113.7", "tehran"); got != "hedioum-tunnel relays set tehran --host 203.0.113.7 --ports ssh=22,tls=443" {
		t.Error(got)
	}
	// No address given: the host set at 'relays add' stays.
	if got := relaySetLine(cfg, "", "tehran"); got != "hedioum-tunnel relays set tehran --ports ssh=22,tls=443" {
		t.Error(got)
	}
	cfg.Domain = "r.example.ir"
	if got := relaySetLine(cfg, "203.0.113.7", ""); got != "hedioum-tunnel relays set NAME --host r.example.ir --ports ssh=22,tls=443 --sni r.example.ir" {
		t.Error(got)
	}
	tok := pairing.Token{Version: pairing.Version, ExitIP: "198.51.100.1", AuthKey: "00112233445566778899aabbccddeeff", Endpoints: map[string]int{"ssh": 22}, Relay: "tehran"}
	enc := pairing.Encode(tok)
	uf := relayUpstreamFlags{token: &enc}
	if uf.relayName() != "tehran" {
		t.Error("the relay token lost the name")
	}
}

// 'relays remove' works when the users file cannot be read.
func TestRemoveRelayWithBrokenUsers(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(config.OverridePath(filepath.Join(dir, "hedioum.json")))
	cfg := relayTestCfg()
	r := config.Relay{Name: "tehran", Key: "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4", Host: "r.example.ir", Eps: map[string]int{"tls": 443}}
	if err := config.SaveRelayFile(cfg.AuthToken, nil, config.RelayFile{Relays: []config.Relay{r}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.UsersPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := config.LoadRelays()
	if err != nil || len(list) != 1 {
		t.Fatalf("relays: %v %v", list, err)
	}
	removeRelay(cfg, nil, list[0])
	if list, err := config.LoadRelays(); err != nil || len(list) != 0 {
		t.Fatalf("not removed: %v %v", list, err)
	}
}

// 'relays remove' takes the relay out of the lists of the users given it: one who had
// only it has none (never all), one on every relay stays so.
func TestRemoveRelayFromUsers(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(config.OverridePath(filepath.Join(dir, "hedioum.json")))
	cfg := relayTestCfg()
	r := config.Relay{Name: "tehran", Key: "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4", ID: "e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4e4", Host: "r.example.ir", Eps: map[string]int{"tls": 443}}
	if err := config.SaveRelayFile(cfg.AuthToken, nil, config.RelayFile{Relays: []config.Relay{r}}); err != nil {
		t.Fatal(err)
	}
	ul := []config.User{{Name: "ali", Key: "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", Relays: []string{r.ID}}, {Name: "bob", Key: "b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"}}
	if err := config.SaveUsers(cfg.AuthToken, ul); err != nil {
		t.Fatal(err)
	}
	removeRelay(cfg, nil, r)
	got, err := config.LoadUsers()
	if err != nil || got[0].Relays == nil || len(got[0].Relays) != 0 || got[1].Relays != nil {
		t.Fatalf("%+v %v", got, err)
	}
	if l, all := parseRelayList("tehran, tabriz"); all || len(*l) != 2 {
		t.Fatal("a list")
	}
	if l, all := parseRelayList("all"); !all || l != nil {
		t.Fatal("all")
	}
	if l, all := parseRelayList("none"); all || l == nil || len(*l) != 0 {
		t.Fatal("none")
	}
}

// relays add warns of the users the new relay serves at once: those on every relay.
func TestEveryRelayUsers(t *testing.T) {
	got := everyRelayUsers([]config.User{
		{Name: "all"},
		{Name: "some", Relays: []string{"e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"}},
		{Name: "none", Relays: []string{}},
		{Name: "home", Routes: config.RoutesDirect},
		{Name: "only", Routes: config.RoutesRelay},
	})
	if strings.Join(got, ",") != "all,only" {
		t.Fatalf("%v", got)
	}
}

// users show says so when a user who may use relays has none of the server's.
func TestNoRelayAssigned(t *testing.T) {
	relays := []config.Relay{{Name: "tehran", ID: "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"}}
	for _, c := range []struct {
		u    config.User
		want bool
	}{
		{config.User{Name: "all"}, false},
		{config.User{Name: "none", Relays: []string{}}, true},
		{config.User{Name: "gone", Relays: []string{"e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9e9"}}, true},
		{config.User{Name: "home", Routes: config.RoutesDirect, Relays: []string{}}, false},
		{config.User{Name: "some", Relays: []string{"e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1"}}, false},
	} {
		if got := noRelayAssigned(c.u, relays); got != c.want {
			t.Errorf("%s: %v", c.u.Name, got)
		}
	}
	if noRelayAssigned(config.User{Name: "none", Relays: []string{}}, nil) {
		t.Error("a server without relays")
	}
}
