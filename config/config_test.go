package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyIranConfigSynthesizesEndpoint(t *testing.T) {
	const j = `{"role":"iran","foreign_nodes":[{"alias":"a","target_ip":"1.2.3.4","target_port":22,"local_socks_port":40001,"auth_token":"x"}]}`
	cfg, err := parseConfig([]byte(j))
	if err != nil {
		t.Fatal(err)
	}
	eps := cfg.ForeignNodes[0].Endpoints
	if len(eps) != 1 || eps[0].Mimic != "ssh" || eps[0].Target != "1.2.3.4:22" {
		t.Fatalf("synthesized endpoints = %+v", eps)
	}
}

func TestLegacyForeignConfigSynthesizesMimic(t *testing.T) {
	const j = `{"role":"foreign","foreign_listen_port":8443,"decoy_port":2022,"auth_token":"x"}`
	cfg, err := parseConfig([]byte(j))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Mimics) != 1 {
		t.Fatalf("mimics = %+v", cfg.Mimics)
	}
	m := cfg.Mimics[0]
	if m.Type != "ssh" || m.Port != 8443 || m.Decoy != "127.0.0.1:2022" {
		t.Fatalf("synthesized mimic = %+v", m)
	}
}

func TestExplicitEndpointsPreserved(t *testing.T) {
	const j = `{"role":"iran","foreign_nodes":[{"alias":"a","local_socks_port":40001,"auth_token":"x",
	  "endpoints":[{"target":"1.2.3.4:22","mimic":"ssh"},{"target":"1.2.3.4:443","mimic":"tls"}]}]}`
	cfg, err := parseConfig([]byte(j))
	if err != nil {
		t.Fatal(err)
	}
	eps := cfg.ForeignNodes[0].Endpoints
	if len(eps) != 2 || eps[1].Mimic != "tls" || eps[1].Target != "1.2.3.4:443" {
		t.Fatalf("endpoints = %+v", eps)
	}
}

func TestForeignDefaults(t *testing.T) {
	cfg, err := parseConfig([]byte(`{"role":"foreign","auth_token":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EgressIPMode != "ipv4" || cfg.DecoyPort != 2022 {
		t.Fatalf("defaults: mode=%q decoy=%d", cfg.EgressIPMode, cfg.DecoyPort)
	}
	if cfg.DecoyStyle != "apache" {
		t.Fatalf("decoy_style default = %q, want apache", cfg.DecoyStyle)
	}
	if cfg.Domain != "" {
		t.Fatalf("domain should default empty, got %q", cfg.Domain)
	}
}

// TestForeignDomainConfig: an explicit domain/style/email round-trips through parse.
func TestForeignDomainConfig(t *testing.T) {
	cfg, err := parseConfig([]byte(`{"role":"foreign","auth_token":"x","domain":"vpn.example.com","acme_email":"a@b.c","decoy_style":"directadmin"}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Domain != "vpn.example.com" || cfg.ACMEEmail != "a@b.c" || cfg.DecoyStyle != "directadmin" {
		t.Fatalf("domain config not parsed: %+v", cfg)
	}
}

func TestUpdateForeignNode(t *testing.T) {
	cfg := &AppConfig{Role: "iran"}
	// Append when absent.
	cfg.UpdateForeignNode(ForeignNode{Alias: "a", LocalSocksPort: 40001})
	cfg.UpdateForeignNode(ForeignNode{Alias: "b", LocalSocksPort: 40002})
	if len(cfg.ForeignNodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(cfg.ForeignNodes))
	}
	// Update in place (same alias) must not append.
	cfg.UpdateForeignNode(ForeignNode{Alias: "a", LocalSocksPort: 49999})
	if len(cfg.ForeignNodes) != 2 {
		t.Fatalf("update should not append; got %d nodes", len(cfg.ForeignNodes))
	}
	for _, n := range cfg.ForeignNodes {
		if n.Alias == "a" && n.LocalSocksPort != 49999 {
			t.Fatalf("node a not updated: port=%d", n.LocalSocksPort)
		}
	}
}

func TestRemoveForeignNode(t *testing.T) {
	cfg := &AppConfig{ForeignNodes: []ForeignNode{{Alias: "a"}, {Alias: "b"}, {Alias: "c"}}}
	if !cfg.RemoveForeignNode("b") || len(cfg.ForeignNodes) != 2 {
		t.Fatalf("remove b failed: %+v", cfg.ForeignNodes)
	}
	if cfg.ForeignNodes[0].Alias != "a" || cfg.ForeignNodes[1].Alias != "c" {
		t.Fatalf("wrong remaining order: %+v", cfg.ForeignNodes)
	}
	if cfg.RemoveForeignNode("missing") {
		t.Fatal("removing a missing alias should return false")
	}
}

func TestHTTPDecoyDefaults(t *testing.T) {
	// Foreign with no field -> defaulted to 80.
	cfg, _ := parseConfig([]byte(`{"role":"foreign","auth_token":"x"}`))
	if cfg.HTTPDecoyPort != 80 {
		t.Fatalf("default http_decoy_port = %d, want 80", cfg.HTTPDecoyPort)
	}
	// A negative sentinel (disabled) must be preserved, not re-defaulted.
	cfg, _ = parseConfig([]byte(`{"role":"foreign","auth_token":"x","http_decoy_port":-1}`))
	if cfg.HTTPDecoyPort != -1 {
		t.Fatalf("disabled http_decoy_port = %d, want -1", cfg.HTTPDecoyPort)
	}
}

// TestSaveLoadAtomicWithBackup (O2): saves are atomic and keep the previous
// file; a missing file is ErrNoConfig; a corrupt file is a different error and
// is left untouched.
func TestSaveLoadAtomicWithBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hedioum.json")
	old := configPath
	configPath = func() string { return path }
	defer func() { configPath = old }()

	if _, err := LoadConfig(); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("missing file: %v, want ErrNoConfig", err)
	}
	a := &AppConfig{Role: "iran", AuthToken: "aaaa"}
	if err := SaveConfig(a); err != nil {
		t.Fatal(err)
	}
	b := &AppConfig{Role: "iran", AuthToken: "bbbb"}
	if err := SaveConfig(b); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig()
	if err != nil || got.AuthToken != "bbbb" {
		t.Fatalf("load: %+v %v", got, err)
	}
	bak, _ := os.ReadFile(path + ".bak")
	if !strings.Contains(string(bak), `"aaaa"`) {
		t.Fatalf("backup does not hold the previous config: %s", bak)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 2 {
		t.Fatalf("temp files left behind: %v", ents)
	}

	// A corrupt file is reported, not treated as absent.
	_ = os.WriteFile(path, []byte("{not json"), 0600)
	if _, err := LoadConfig(); err == nil || errors.Is(err, ErrNoConfig) {
		t.Fatalf("corrupt file: %v", err)
	}
	// Replacing it on purpose keeps the corrupt text in a dated copy and leaves
	// the last good .bak alone, however often it is saved again.
	for i := 0; i < 2; i++ {
		if err := SaveConfig(&AppConfig{Role: "iran", AuthToken: "cccc"}); err != nil {
			t.Fatal(err)
		}
	}
	matches, _ := filepath.Glob(path + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("corrupt copies: %v", matches)
	}
	if c, _ := os.ReadFile(matches[0]); string(c) != "{not json" {
		t.Fatalf("corrupt copy holds %q", c)
	}
	if bak, _ := os.ReadFile(path + ".bak"); !strings.Contains(string(bak), `"bbbb"`) && !strings.Contains(string(bak), `"cccc"`) {
		t.Fatalf(".bak lost the last good config: %s", bak)
	}
}

func TestNormalizeEgressUpstream(t *testing.T) {
	for in, want := range map[string]string{
		"":                           "",
		"127.0.0.1:10808":            "127.0.0.1:10808",
		" socks5://127.0.0.1:10808 ": "127.0.0.1:10808",
		"[::1]:1080":                 "[::1]:1080",
		"127.0.0.2:01080":            "127.0.0.2:1080",
	} {
		if got, err := NormalizeEgressUpstream(in, false); err != nil || got != want {
			t.Errorf("%q -> %q, %v (want %q)", in, got, err, want)
		}
	}
	for _, bad := range []string{"10808", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:99999", ":1080", "http://x:1",
		"localhost:1080", "proxy.example.com:1080", "0.0.0.0:1080", "203.0.113.5:1080", "[2001:db8::1]:1080"} {
		if _, err := NormalizeEgressUpstream(bad, false); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
	// A remote proxy only with the explicit opt-in, and still as an IP literal.
	if got, err := NormalizeEgressUpstream("203.0.113.5:1080", true); err != nil || got != "203.0.113.5:1080" {
		t.Errorf("remote with opt-in: %q %v", got, err)
	}
	if _, err := NormalizeEgressUpstream("proxy.example.com:1080", true); err == nil {
		t.Error("a name must be rejected even with the remote opt-in")
	}
}

// SaveConfig refuses what the daemon would refuse at start.
func TestValidateEgressUpstream(t *testing.T) {
	base := func() *AppConfig {
		return &AppConfig{Role: "foreign", Mimics: []MimicListener{{Type: "ssh", Port: 22}}}
	}
	for _, c := range []struct {
		mod func(*AppConfig)
		ok  bool
	}{
		{func(c *AppConfig) { c.EgressUpstream = "127.0.0.1:10808" }, true},
		{func(c *AppConfig) { c.EgressUpstream = "203.0.113.5:1080" }, false},
		{func(c *AppConfig) { c.EgressUpstream, c.EgressUpstreamRemote = "203.0.113.5:1080", true }, true},
		{func(c *AppConfig) { c.EgressUpstream = "socks5://127.0.0.1:10808" }, false}, // not normalized
		{func(c *AppConfig) { c.EgressUpstreamNames = true }, false},
	} {
		cfg := base()
		c.mod(cfg)
		if err := cfg.Validate(); (err == nil) != c.ok {
			t.Errorf("%+v: %v, want ok=%v", cfg, err, c.ok)
		}
	}
}

func TestRelayConfig(t *testing.T) {
	cfg, err := parseConfig([]byte(`{"role":"relay","auth_token":"00000000000000000000000000000001",
		"mimics":[{"type":"ssh","port":22},{"type":"tls","port":443}],
		"foreign_nodes":[{"alias":"nl","auth_token":"0123456789abcdef0123456789abcdef","adaptive_mbps":true,
			"endpoints":[{"target":"192.0.2.1:443","mimic":"tls"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DecoyPort != 2022 || cfg.HTTPDecoyPort != 80 || cfg.DecoyStyle != "apache" || cfg.EgressIPMode != "" {
		t.Fatalf("relay defaults: %+v", cfg)
	}
	if n := cfg.ForeignNodes[0]; n.MinConnections != 6 || n.MaxConnections != 20 || !n.AdaptiveMbps {
		t.Fatalf("upstream defaults: %+v", n)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a good relay config: %v", err)
	}
	bad := func(what string, edit func(c *AppConfig)) {
		t.Helper()
		c := *cfg
		c.ForeignNodes = append([]ForeignNode(nil), cfg.ForeignNodes...)
		c.Mimics = append([]MimicListener(nil), cfg.Mimics...)
		edit(&c)
		if c.Validate() == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	bad("no upstream", func(c *AppConfig) { c.ForeignNodes = nil })
	bad("two upstreams of one name", func(c *AppConfig) { c.ForeignNodes = append(c.ForeignNodes, c.ForeignNodes[0]) })
	bad("a port used twice", func(c *AppConfig) { c.Mimics[1].Port = 22 })
	bad("the HTTP decoy on a mimic port", func(c *AppConfig) { c.HTTPDecoyPort = 443 })
	bad("an upstream without endpoints", func(c *AppConfig) { c.ForeignNodes[0].Endpoints = nil })
	bad("a short relay key", func(c *AppConfig) { c.ForeignNodes[0].AuthToken = "abc" })
	bad("the relay's own key as relay key", func(c *AppConfig) { c.ForeignNodes[0].AuthToken = c.AuthToken })
}
