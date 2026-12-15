package main

import (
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
