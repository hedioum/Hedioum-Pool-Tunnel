package main

import (
	"bytes"
	"errors"
	"net"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

func foreignTestCfg() *config.AppConfig {
	return &config.AppConfig{
		Role: "foreign", AuthToken: "0123456789abcdef0123456789abcdef",
		DecoyPort: 2022, HTTPDecoyPort: 80,
		Mimics: []config.MimicListener{
			{Type: "ssh", Port: 22, Decoy: "127.0.0.1:2022"},
			{Type: "tls", Port: 443, ServerName: "i3.example.test"},
			{Type: "https-alt", Port: 8443, ServerName: "i3.example.test"},
			{Type: "imap", Port: 143, ServerName: "i3.example.test"},
		},
	}
}

// stubPorts makes every local port look free and the ephemeral range the kernel default.
func stubPorts(t *testing.T) {
	t.Helper()
	free, eph := localPortFree, ephemeralRange
	localPortFree = func(string, int) error { return nil }
	ephemeralRange = func() (int, int) { return 32768, 60999 }
	t.Cleanup(func() { localPortFree, ephemeralRange = free, eph })
}

func sortedInts(p []int) []int {
	out := append([]int(nil), p...)
	sort.Ints(out)
	return out
}

func TestParseTypePortList(t *testing.T) {
	got, err := parseTypePortList("tls=443, https-alt=8443,ssh=2222")
	if err != nil || got["tls"] != 443 || got["https-alt"] != 8443 || got["ssh"] != 2222 {
		t.Fatalf("got %v err=%v", got, err)
	}
	if m, err := parseTypePortList(""); err != nil || len(m) != 0 {
		t.Fatalf("empty must be an empty map: %v %v", m, err)
	}
	for _, bad := range []string{"tls", "tls=x", "tls=0", "nope=443"} {
		if _, err := parseTypePortList(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
	if got := formatTypePorts(map[string]int{"tls": 443, "https-alt": 8443}); got != "https-alt=8443,tls=443" {
		t.Fatalf("formatTypePorts = %q", got)
	}
}

// Every conventional implicit-TLS port maps to a distinct local port below the kernel's
// ephemeral range.
func TestFrontLocalPortStaysBelowEphemeralRange(t *testing.T) {
	seen := map[int]string{}
	for ty, p := range conventionalPorts() {
		if !implicitTLSTypes[ty] {
			continue
		}
		local := frontLocalPort(p)
		if local < 20000 || local >= 32768 {
			t.Errorf("%s: %d -> %d is outside 20000-32767", ty, p, local)
		}
		if other, dup := seen[local]; dup {
			t.Errorf("%s and %s both map to %d", ty, other, local)
		}
		seen[local] = ty
	}
	if frontLocalPort(443) != 20443 || frontLocalPort(8443) != 28443 || frontLocalPort(65535) != 25535 {
		t.Fatal("unexpected mapping")
	}
}

func TestAddFrontProxyKeepsPublicPorts(t *testing.T) {
	stubPorts(t)
	cfg := foreignTestCfg()
	before := foreignPairingToken(cfg, "198.51.100.7")
	if err := addFrontProxy(cfg, []string{"tls", "https-alt"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.FrontProxy, map[string]int{"tls": 20443, "https-alt": 28443}) {
		t.Fatalf("FrontProxy = %v", cfg.FrontProxy)
	}
	if err := validateSharing(cfg); err != nil {
		t.Fatal(err)
	}
	// The hub keeps dialling the public ports: the pairing token does not change.
	if after := foreignPairingToken(cfg, "198.51.100.7"); after != before {
		t.Fatal("putting a listener behind a proxy must not change the pairing token")
	}
	pt, _, err := pairing.Decode(before)
	if err != nil || pt.Endpoints["tls"] != 443 || pt.SNI != "i3.example.test" {
		t.Fatalf("token %+v %v", pt, err)
	}
	// Running it again keeps the local ports; an explicit local port overrides.
	if err := addFrontProxy(cfg, []string{"all"}); err != nil || cfg.FrontProxy["tls"] != 20443 {
		t.Fatalf("re-run: %v %v", err, cfg.FrontProxy)
	}
	if err := setFrontProxyLocal(cfg, map[string]int{"tls": 12443}); err != nil || cfg.FrontProxy["tls"] != 12443 {
		t.Fatalf("override: %v %v", err, cfg.FrontProxy)
	}
}

func TestAddFrontProxyRejects(t *testing.T) {
	stubPorts(t)
	for _, ty := range []string{"ssh", "imap", "smtps", "nope"} {
		if err := addFrontProxy(foreignTestCfg(), []string{ty}); err == nil {
			t.Errorf("%s must be rejected", ty)
		}
	}
	localPortFree = func(string, int) error { return errors.New("address already in use") }
	err := addFrontProxy(foreignTestCfg(), []string{"tls"})
	if err == nil || !strings.Contains(err.Error(), "--front-proxy-local") {
		t.Fatalf("a busy local port must be reported with the way out: %v", err)
	}
}

func TestValidateSharingErrors(t *testing.T) {
	stubPorts(t)
	proxied := func(mut func(*config.AppConfig)) error {
		cfg := foreignTestCfg()
		cfg.FrontProxy = map[string]int{"tls": 20443}
		mut(cfg)
		return validateSharing(cfg)
	}
	ok := []struct {
		name string
		mut  func(*config.AppConfig)
	}{
		{"plain", func(*config.AppConfig) {}},
		{"proxy protocol on default bind", func(c *config.AppConfig) { c.ProxyProtocol = true }},
		{"proxy protocol on ::1", func(c *config.AppConfig) { c.ProxyProtocol, c.ListenBind = true, "::1" }},
		{"remote proxy without PROXY", func(c *config.AppConfig) { c.ListenBind = "10.0.0.5" }},
		{"domain equals SNI", func(c *config.AppConfig) { c.Domain = "I3.example.test" }},
	}
	for _, tc := range ok {
		if err := proxied(tc.mut); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	bad := []struct {
		name, want string
		mut        func(*config.AppConfig)
	}{
		{"PROXY on a public bind", "loopback", func(c *config.AppConfig) { c.ProxyProtocol, c.ListenBind = true, "10.0.0.5" }},
		{"PROXY on all interfaces", "loopback", func(c *config.AppConfig) { c.ProxyProtocol, c.ListenBind = true, "0.0.0.0" }},
		{"no SNI", "SNI", func(c *config.AppConfig) {
			for i := range c.Mimics {
				c.Mimics[i].ServerName = ""
			}
		}},
		{"domain differs from SNI", "renewal", func(c *config.AppConfig) { c.Domain = "real.example.test" }},
		{"local is a public port", "public port of https-alt", func(c *config.AppConfig) { c.FrontProxy["tls"] = 8443 }},
		{"local is the HTTP decoy", "HTTP decoy", func(c *config.AppConfig) { c.FrontProxy["tls"] = 80 }},
		{"local is the decoy sshd", "decoy sshd", func(c *config.AppConfig) { c.FrontProxy["tls"] = 2022 }},
		{"two locals collide", "local port of", func(c *config.AppConfig) { c.FrontProxy["https-alt"] = 20443 }},
		{"STARTTLS type", "cannot be routed", func(c *config.AppConfig) { c.FrontProxy["imap"] = 20143 }},
		{"bad bind", "--bind", func(c *config.AppConfig) { c.ListenBind = "nope" }},
	}
	for _, tc := range bad {
		err := proxied(tc.mut)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error with %q", tc.name, err, tc.want)
		}
	}
	// Without a front proxy, --bind and --proxy-protocol would do nothing: rejected.
	for _, mut := range []func(*config.AppConfig){
		func(c *config.AppConfig) { c.ProxyProtocol = true },
		func(c *config.AppConfig) { c.ListenBind = "127.0.0.1" },
	} {
		cfg := foreignTestCfg()
		mut(cfg)
		if err := validateSharing(cfg); err == nil {
			t.Error("bind / PROXY protocol without a front proxy must be rejected")
		}
	}
	// A local port in the kernel's ephemeral range works but is warned about, using the
	// kernel's actual range.
	cfg := foreignTestCfg()
	cfg.FrontProxy = map[string]int{"tls": 48443}
	if err := validateSharing(cfg); err != nil {
		t.Fatalf("an ephemeral local port is a warning, not an error: %v", err)
	}
	if w := sharingWarnings(cfg); len(w) != 1 || !strings.Contains(w[0], "ephemeral") {
		t.Fatalf("warnings = %v", w)
	}
	cfg.FrontProxy["tls"] = 20443
	if w := sharingWarnings(cfg); len(w) != 0 {
		t.Fatalf("20443 must not be warned about: %v", w)
	}
	ephemeralRange = func() (int, int) { return 10000, 30000 }
	if w := sharingWarnings(cfg); len(w) != 1 {
		t.Fatalf("a wider kernel range must be honoured: %v", w)
	}
}

// edit-foreign applies the flags and checks only the final state.
func TestApplySharingFlags(t *testing.T) {
	stubPorts(t)
	cfg := foreignTestCfg()
	if err := applySharingFlags(cfg, sharingFlags{On: "tls", ProxyProtocol: true, ProxyProtocolSet: true}); err != nil {
		t.Fatalf("--front-proxy tls --proxy-protocol on a fresh config: %v", err)
	}
	if cfg.FrontProxy["tls"] != 20443 || !cfg.ProxyProtocol {
		t.Fatalf("%+v", cfg)
	}
	// edit-foreign --proxy-protocol with a non-loopback bind: a hard error, not a warning.
	c2 := foreignTestCfg()
	c2.FrontProxy, c2.ListenBind = map[string]int{"tls": 20443}, "203.0.113.5"
	if err := applySharingFlags(c2, sharingFlags{ProxyProtocol: true, ProxyProtocolSet: true}); err == nil {
		t.Fatal("PROXY protocol on a public bind must fail")
	}
	// A flagless edit keeps everything.
	if err := applySharingFlags(cfg, sharingFlags{}); err != nil || cfg.FrontProxy["tls"] != 20443 || !cfg.ProxyProtocol {
		t.Fatalf("a flagless edit must keep the settings: %v %+v", err, cfg)
	}
	// An edit that drops the tls mimic takes it out from behind the proxy.
	cfg.Mimics = cfg.Mimics[:1]
	if err := applySharingFlags(cfg, sharingFlags{}); err != nil || cfg.FrontProxy != nil || cfg.ProxyProtocol {
		t.Fatalf("a removed mimic must be pruned: %v %+v", err, cfg)
	}
	// Off with all clears bind and PROXY protocol.
	c3 := foreignTestCfg()
	c3.FrontProxy, c3.ProxyProtocol = map[string]int{"tls": 20443}, true
	if err := applySharingFlags(c3, sharingFlags{Off: "all"}); err != nil || c3.FrontProxy != nil || c3.ProxyProtocol || c3.ListenBind != "" {
		t.Fatalf("off all: %v %+v", err, c3)
	}
}

// Putting listeners behind the proxy and removing them again (CLI --front-proxy-off all
// and the menu's Remove) restores the original config and firewall.
func TestRemoveFrontProxyRoundTrip(t *testing.T) {
	stubPorts(t)
	orig := foreignTestCfg()
	cfg := foreignTestCfg()
	if err := addFrontProxy(cfg, []string{"all"}); err != nil {
		t.Fatal(err)
	}
	cfg.ListenBind, cfg.ProxyProtocol = "127.0.0.1", true
	if err := removeFrontProxy(cfg, []string{"https-alt"}); err != nil || len(cfg.FrontProxy) != 1 || !cfg.ProxyProtocol {
		t.Fatalf("partial remove: %v %+v", err, cfg)
	}
	if err := removeFrontProxy(cfg, []string{"https-alt"}); err == nil {
		t.Fatal("removing a type that is not proxied must fail")
	}
	if err := removeFrontProxy(cfg, []string{"all"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg, orig) {
		t.Fatalf("round trip changed the config:\n got %+v\nwant %+v", cfg, orig)
	}
	if !reflect.DeepEqual(sortedInts(firewallPorts(cfg)), sortedInts(firewallPorts(orig))) {
		t.Fatal("round trip changed the firewall ports")
	}
}

func TestFirewallPortsWithFrontProxy(t *testing.T) {
	cfg := foreignTestCfg()
	base := sortedInts(firewallPorts(cfg))
	if !reflect.DeepEqual(base, []int{22, 80, 143, 443, 8443}) {
		t.Fatalf("plain foreign = %v", base)
	}
	// Proxy on this host: the public ports the proxy listens on stay open (also after a
	// reboot, since the rules are re-added at daemon start), and 80; the local ports not.
	cfg.FrontProxy = map[string]int{"tls": 20443, "https-alt": 28443}
	if got := sortedInts(firewallPorts(cfg)); !reflect.DeepEqual(got, base) {
		t.Fatalf("loopback front proxy = %v, want %v", got, base)
	}
	cfg.ListenBind = "::1"
	if got := sortedInts(firewallPorts(cfg)); !reflect.DeepEqual(got, base) {
		t.Fatalf("::1 front proxy = %v, want %v", got, base)
	}
	// Proxy on another host: it must reach the local listener ports.
	cfg.ListenBind = "10.0.0.5"
	if got := sortedInts(firewallPorts(cfg)); !reflect.DeepEqual(got, []int{22, 80, 143, 20443, 28443}) {
		t.Fatalf("remote front proxy = %v", got)
	}
	// A disabled HTTP decoy adds nothing; duplicates are opened once.
	cfg.HTTPDecoyPort, cfg.ListenBind = -1, ""
	cfg.Mimics = append(cfg.Mimics, config.MimicListener{Type: "smtps", Port: 443})
	if got := sortedInts(firewallPorts(cfg)); !reflect.DeepEqual(got, []int{22, 143, 443, 8443}) {
		t.Fatalf("got %v", got)
	}
}

func testPlan(pp bool, backends map[int]string) frontPlan {
	return frontPlan{SNI: "i3.example.test", ProxyProtocol: pp, Backends: backends, Entries: []frontEntry{
		{Type: "tls", Public: 443, Upstream: "127.0.0.1:20443"},
		{Type: "https-alt", Public: 8443, Upstream: "127.0.0.1:28443"},
	}}
}

func TestNginxConfig(t *testing.T) {
	ng := nginxConfig(testPlan(false, nil))
	for _, want := range []string{
		"map $ssl_preread_server_name $hedioum_443 {",
		"i3.example.test  127.0.0.1:20443;",
		"default  127.0.0.1:20443;",
		"default  127.0.0.1:28443;",
		"listen 443;", "listen [::]:443;", "listen 8443;", "listen [::]:8443;",
		"proxy_pass $hedioum_443;", "proxy_pass $hedioum_8443;",
		"ssl_preread on;", "proxy_timeout 10m;",
	} {
		if !strings.Contains(ng, want) {
			t.Errorf("nginx config lacks %q:\n%s", want, ng)
		}
	}
	if strings.Contains(ng, "proxy_protocol") || strings.Contains(ng, "8444") {
		t.Errorf("unexpected PROXY protocol or placeholder:\n%s", ng)
	}
	if strings.Count(ng, "{") != strings.Count(ng, "}") {
		t.Errorf("unbalanced braces:\n%s", ng)
	}
	ng = nginxConfig(testPlan(true, map[int]string{443: "127.0.0.1:10001"}))
	if !strings.Contains(ng, "default  127.0.0.1:10001;") || !strings.Contains(ng, "default  127.0.0.1:28443;") ||
		strings.Count(ng, "        proxy_protocol on;\n") != 2 || !strings.Contains(ng, "acceptProxyProtocol") {
		t.Errorf("nginx with backend and PROXY protocol:\n%s", ng)
	}
}

func TestHAProxyConfig(t *testing.T) {
	for _, tc := range []struct {
		pp       bool
		backends map[int]string
	}{{false, nil}, {true, nil}, {true, map[int]string{443: "127.0.0.1:10001", 8443: "[::1]:10002"}}} {
		hp := haproxyConfig(testPlan(tc.pp, tc.backends))
		// Every backend a frontend names is defined.
		defined := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^backend (\S+)$`).FindAllStringSubmatch(hp, -1) {
			defined[m[1]] = true
		}
		for _, m := range regexp.MustCompile(`(?m)(?:use_backend|default_backend) (\S+)`).FindAllStringSubmatch(hp, -1) {
			if !defined[m[1]] {
				t.Errorf("backend %s is used but not defined:\n%s", m[1], hp)
			}
		}
		for _, want := range []string{"bind :::443 v4v6", "bind :::8443 v4v6", "mode tcp", "timeout client 10m", "timeout server 10m", "timeout connect 5s",
			"use_backend hedioum_tls if { req_ssl_sni -i i3.example.test }", "use_backend hedioum_https_alt if"} {
			if !strings.Contains(hp, want) {
				t.Errorf("haproxy lacks %q:\n%s", want, hp)
			}
		}
		if strings.Contains(hp, " web") {
			t.Errorf("placeholder backend survived:\n%s", hp)
		}
		sends := strings.Count(hp, "send-proxy")
		if (tc.pp && sends != 2) || (!tc.pp && sends != 0) {
			t.Errorf("send-proxy must be on the Hedioum servers only (pp=%v, got %d):\n%s", tc.pp, sends, hp)
		}
		if tc.backends != nil && (!strings.Contains(hp, "default_backend other_443") || !strings.Contains(hp, "server s1 127.0.0.1:10001\n")) {
			t.Errorf("other backend missing:\n%s", hp)
		}
		if tc.backends == nil && !strings.Contains(hp, "default_backend hedioum_tls") {
			t.Errorf("without --backend the default must be Hedioum:\n%s", hp)
		}
	}
}

func TestParseBackends(t *testing.T) {
	cfg := foreignTestCfg()
	entries := testPlan(false, nil).Entries
	all, err := parseBackends(cfg, "127.0.0.1:10001", entries)
	if err != nil || all[443] != "127.0.0.1:10001" || all[8443] != "127.0.0.1:10001" {
		t.Fatalf("%v %v", all, err)
	}
	per, err := parseBackends(cfg, "443=127.0.0.1:10001", entries)
	if err != nil || len(per) != 1 || per[443] != "127.0.0.1:10001" {
		t.Fatalf("%v %v", per, err)
	}
	if none, err := parseBackends(cfg, "", entries); err != nil || len(none) != 0 {
		t.Fatalf("%v %v", none, err)
	}
	for _, bad := range []string{"nope", "127.0.0.1:0", "993=127.0.0.1:10001", "x=127.0.0.1:1", "127.0.0.1:443"} {
		if _, err := parseBackends(cfg, bad, entries); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestPrintFrontProxy(t *testing.T) {
	stubPorts(t)
	cfg := foreignTestCfg()
	var out bytes.Buffer
	if err := printFrontProxy(&out, cfg, "nginx", nil, nil); err == nil {
		t.Fatal("nothing proxied: must fail")
	}
	cfg.FrontProxy = map[string]int{"tls": 20443}
	cfg.Domain = "i3.example.test"
	out.Reset()
	if err := printFrontProxy(&out, cfg, "both", nil, nil); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"stream {", "frontend hedioum_443", "--tls-servername i3.example.test", "Let's Encrypt", "HTTP-01", "No --backend given"} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	cfg.Domain = "other.example.test"
	if err := printFrontProxy(&out, cfg, "nginx", nil, nil); err == nil {
		t.Fatal("an invalid config must not be printed")
	}
}

func TestPassthroughSpec(t *testing.T) {
	m, err := parsePassthrough("Panel.Example.com=127.0.0.1:2053, https-alt:*=127.0.0.1:8080")
	if err != nil || m["tls"]["panel.example.com"] != "127.0.0.1:2053" || m["https-alt"]["*"] != "127.0.0.1:8080" {
		t.Fatalf("%v %v", m, err)
	}
	if got := formatPassthrough(m); got != "https-alt:*=127.0.0.1:8080,tls:panel.example.com=127.0.0.1:2053" {
		t.Fatalf("format = %q", got)
	}
	if again, _ := parsePassthrough(formatPassthrough(m)); !reflect.DeepEqual(again, m) {
		t.Fatal("format/parse round trip")
	}
	if m, err := parsePassthrough(""); err != nil || m != nil {
		t.Fatal("empty clears")
	}
	for _, bad := range []string{"panel", "panel=", "bad name=127.0.0.1:1", ".x=127.0.0.1:1"} {
		if _, err := parsePassthrough(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestValidatePassthrough(t *testing.T) {
	stubPorts(t)
	with := func(spec string, mut func(*config.AppConfig)) error {
		cfg := foreignTestCfg()
		m, err := parsePassthrough(spec)
		if err != nil {
			return err
		}
		cfg.SNIPassthrough = m
		if mut != nil {
			mut(cfg)
		}
		return validateSharing(cfg)
	}
	local := isLocalAddr
	isLocalAddr = func(ip net.IP) bool { return ip.Equal(net.ParseIP("198.51.100.7")) }
	defer func() { isLocalAddr = local }()
	if err := with("panel.example.com=127.0.0.1:2053,*=198.51.100.7:2053", nil); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		spec string
		mut  func(*config.AppConfig)
	}{
		"tunnel SNI":       {"i3.example.test=127.0.0.1:2053", nil},
		"ACME domain":      {"real.example.test=127.0.0.1:2053", func(c *config.AppConfig) { c.Domain = "real.example.test" }},
		"STARTTLS mimic":   {"imap:panel.example.com=127.0.0.1:2053", nil},
		"unknown mimic":    {"smtps:panel.example.com=127.0.0.1:2053", nil},
		"front-proxied":    {"panel.example.com=127.0.0.1:2053", func(c *config.AppConfig) { c.FrontProxy = map[string]int{"tls": 20443} }},
		"loop":             {"panel.example.com=127.0.0.1:8443", nil},
		"bad backend":      {"panel.example.com=nowhere", nil},
		"bad port":         {"panel.example.com=127.0.0.1:70000", nil},
		"localhost loop":   {"panel.example.com=localhost:443", nil},
		"unspecified loop": {"panel.example.com=0.0.0.0:22", nil},
		"own public IP":    {"panel.example.com=198.51.100.7:443", nil},
	} {
		if err := with(tc.spec, tc.mut); err == nil {
			t.Errorf("%s: must be rejected", name)
		}
	}
}

// A foreign whose HTTP decoy is disabled stores -1, and the --http-decoy-port flag
// defaults to the stored value: editing anything else must not trip on it.
func TestNormalizeHTTPDecoyPort(t *testing.T) {
	for in, want := range map[int]int{-1: -1, 0: -1, 80: 80, 8080: 8080} {
		got, err := normalizeHTTPDecoyPort(in)
		if err != nil || got != want {
			t.Errorf("normalizeHTTPDecoyPort(%d) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := normalizeHTTPDecoyPort(70000); err == nil {
		t.Error("an out-of-range port must be rejected")
	}
	// Round trip through the config loader: -1 stays disabled, 0 would become 80.
	cfg := foreignTestCfg()
	cfg.HTTPDecoyPort, _ = normalizeHTTPDecoyPort(cfg.HTTPDecoyPort)
	if cfg.HTTPDecoyPort != 80 {
		t.Fatal("an enabled decoy must stay")
	}
	cfg.HTTPDecoyPort, _ = normalizeHTTPDecoyPort(0)
	for _, p := range firewallPorts(cfg) {
		if p == 80 {
			t.Fatal("a disabled decoy must not be opened")
		}
	}
}

// The edit wizard refuses an edit that breaks the front proxy, and can restore the
// config it started from.
func TestWizardSharingCheck(t *testing.T) {
	stubPorts(t)
	cfg := foreignTestCfg()
	cfg.FrontProxy = map[string]int{"tls": 20443}
	cfg.SNIPassthrough = map[string]map[string]string{"https-alt": {"panel.example.test": "127.0.0.1:2053"}}
	orig := cloneSharingState(cfg)
	if !checkSharingAfterEdit(cfg) {
		t.Fatal("a valid config must pass")
	}
	cfg.Domain = "other.example.test" // the wizard changed the domain, not the SNI
	cfg.Mimics = cfg.Mimics[:2]       // and dropped https-alt
	if checkSharingAfterEdit(cfg) {
		t.Fatal("a domain that differs from the tunnel SNI must be refused")
	}
	if cfg.SNIPassthrough != nil || orig.SNIPassthrough["https-alt"] == nil || len(orig.Mimics) != 4 {
		t.Fatal("the snapshot must not share state with the edited config")
	}
	*cfg = *orig
	if cfg.Domain != "" || cfg.FrontProxy["tls"] != 20443 || len(cfg.Mimics) != 4 {
		t.Fatalf("restore failed: %+v", cfg)
	}
}
