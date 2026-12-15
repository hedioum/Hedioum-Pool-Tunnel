package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// Routing by source IP lets the tunnel share an SNI with a real service: the listed
// addresses go to the tunnel, everyone else follows the SNI map, whose default is still
// Hedioum unless a --backend is named.
func TestFrontProxyBySource(t *testing.T) {
	p := testPlan(true, map[int]string{443: "127.0.0.1:10001"})
	p.Sources = []string{"203.0.113.10", "2001:db8::1"}
	ng := nginxConfig(p)
	for _, want := range []string{
		"map $remote_addr $hedioum_src_443 {", "203.0.113.10  127.0.0.1:20443;", "2001:db8::1  127.0.0.1:20443;",
		"default  $hedioum_443;", "proxy_pass $hedioum_src_443;", "default  127.0.0.1:10001;",
		"proxy_pass $hedioum_src_8443;", "default  127.0.0.1:28443;",
	} {
		if !strings.Contains(ng, want) {
			t.Errorf("nginx by-source config lacks %q:\n%s", want, ng)
		}
	}
	if strings.Contains(ng, "# the tunnel") || strings.Contains(ng, "8444") {
		t.Errorf("by source, the SNI map must not name the tunnel and no placeholder may remain:\n%s", ng)
	}
	hp := haproxyConfig(p)
	if !strings.Contains(hp, "use_backend hedioum_tls if { src 203.0.113.10 2001:db8::1 }") || strings.Contains(hp, "req_ssl_sni") ||
		!strings.Contains(hp, "default_backend other_443") || strings.Contains(hp, " web") {
		t.Errorf("haproxy by-source config wrong:\n%s", hp)
	}
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^backend (\S+)$`).FindAllStringSubmatch(hp, -1) {
		defined[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`(?m)(?:use_backend|default_backend) (\S+)`).FindAllStringSubmatch(hp, -1) {
		if !defined[m[1]] {
			t.Errorf("backend %s used but not defined:\n%s", m[1], hp)
		}
	}
	p.Sources = nil
	if strings.Contains(nginxConfig(p), "$remote_addr") {
		t.Error("SNI routing must not mention the source address")
	}
}

func TestParseSourceIPs(t *testing.T) {
	got, err := parseSourceIPs("203.0.113.10, 203.0.113.10,2001:db8::1")
	if err != nil || len(got) != 2 || got[1] != "2001:db8::1" {
		t.Fatalf("got %v err %v", got, err)
	}
	for _, bad := range []string{"nope", "10.0.0.0/8", "1.2.3"} {
		if _, err := parseSourceIPs(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

// The command line and the menu share runFrontProxy: it refuses source routing with no
// proxied listener, prints the three trade-offs, warns when no real service is named and
// does not claim that Let's Encrypt reaches Hedioum when the SNI is shared.
func TestRunFrontProxyBySource(t *testing.T) {
	stubPorts(t)
	cfg := foreignTestCfg()
	var out bytes.Buffer
	err := runFrontProxy(&out, cfg, frontProxyRequest{Kind: "nginx", SourceIPs: "203.0.113.10"})
	if err == nil || !strings.Contains(err.Error(), "--source-ips needs a listener behind the front proxy") {
		t.Fatalf("no proxied listener: want a clear error, got %v", err)
	}
	for _, bad := range []frontProxyRequest{
		{Kind: "nginx", SourceIPs: " , "},
		{Kind: "nginx", SourceIPs: "10.0.0.0/8"},
		{Kind: "caddy", SourceIPs: "203.0.113.10"},
	} {
		if err := runFrontProxy(&out, cfg, bad); err == nil {
			t.Errorf("%+v must be rejected", bad)
		}
	}

	cfg.FrontProxy = map[string]int{"tls": 20443}
	cfg.Domain = "i3.example.test"
	out.Reset()
	if err := runFrontProxy(&out, cfg, frontProxyRequest{Kind: "nginx", SourceIPs: "203.0.113.10"}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{
		"# WARNING: routed by source address: EVERY connection",
		"# WARNING: routed by source address: the same IP, port and SNI now answer with two different TLS servers",
		"# WARNING: routed by source address: if the hub's outgoing address changes",
		"# WARNING: no --backend given",
		"# WARNING: Let's Encrypt (i3.example.test): the TLS-ALPN-01 check comes from Let's Encrypt's addresses",
		"map $remote_addr $hedioum_src_443",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "so the proxy routes it to Hedioum") || strings.Contains(s, "the hub must send the SNI") {
		t.Errorf("shared-SNI output must not repeat the SNI-routing notes:\n%s", s)
	}
	// Every warning stays a comment, so the printed text can be pasted as is.
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "WARNING") && !strings.HasPrefix(line, "# ") {
			t.Errorf("warning is not a comment: %q", line)
		}
	}

	out.Reset()
	if err := runFrontProxy(&out, cfg, frontProxyRequest{Kind: "haproxy", SourceIPs: "203.0.113.10", Backend: "127.0.0.1:10001"}); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); strings.Contains(s, "no --backend given") || !strings.Contains(s, "server s1 127.0.0.1:10001") {
		t.Errorf("with a backend: no backend warning, real service as default:\n%s", s)
	}

	// Plain SNI routing prints none of the source-routing warnings.
	out.Reset()
	if err := runFrontProxy(&out, cfg, frontProxyRequest{Kind: "nginx"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "routed by source address") {
		t.Errorf("SNI routing must not print source warnings:\n%s", out.String())
	}
}
