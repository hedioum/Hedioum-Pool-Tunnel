package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// TestRenderUnitCapabilities verifies the hub gains CAP_NET_ADMIN (for TUN) while
// the foreign stays bound to just CAP_NET_BIND_SERVICE.
func TestRenderUnitCapabilities(t *testing.T) {
	hub := renderUnit(true)
	if !strings.Contains(hub, "CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_ADMIN") {
		t.Errorf("hub unit missing CAP_NET_ADMIN in bounding set:\n%s", hub)
	}
	if !strings.Contains(hub, "AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_ADMIN") {
		t.Errorf("hub unit missing CAP_NET_ADMIN in ambient set:\n%s", hub)
	}

	foreign := renderUnit(false)
	// The directive lines (not the explanatory comment) must be bind-service only.
	if !strings.Contains(foreign, "CapabilityBoundingSet=CAP_NET_BIND_SERVICE\n") {
		t.Errorf("foreign bounding set must be CAP_NET_BIND_SERVICE only:\n%s", foreign)
	}
	if !strings.Contains(foreign, "AmbientCapabilities=CAP_NET_BIND_SERVICE\n") {
		t.Errorf("foreign ambient set must be CAP_NET_BIND_SERVICE only:\n%s", foreign)
	}
	if strings.Contains(foreign, "CAP_NET_BIND_SERVICE CAP_NET_ADMIN") {
		t.Errorf("foreign unit must NOT grant CAP_NET_ADMIN on a directive line:\n%s", foreign)
	}
	// The template must not leak Go template syntax into the rendered unit.
	for _, u := range []string{hub, foreign} {
		if strings.Contains(u, "{{") || strings.Contains(u, "}}") {
			t.Errorf("unrendered template directive left in unit:\n%s", u)
		}
	}
}

// TestRenderUnitHardening (O4/O6): restart policy and sandbox directives.
func TestRenderUnitHardening(t *testing.T) {
	for _, tun := range []bool{false, true} {
		u := renderUnit(tun)
		for _, want := range []string{
			"Restart=on-failure\n", "StartLimitBurst=10\n", "UMask=0077\n",
			"ReadWritePaths=-/etc/hedioum/tls\n", "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK\n",
			"SystemCallFilter=@system-service\n", "MemoryDenyWriteExecute=true\n", "RestrictNamespaces=true\n",
			"ProtectKernelLogs=true\n", "ExecStartPre=+/usr/local/bin/hedioum-tunnel --open-firewall\n",
		} {
			if !strings.Contains(u, want) {
				t.Errorf("tun=%v: unit lacks %q", tun, want)
			}
		}
		if strings.Contains(u, "Restart=always") || strings.Contains(u, "ReadWritePaths=/etc/hedioum\n") {
			t.Errorf("tun=%v: old restart policy or writable config dir left", tun)
		}
		if tun != strings.Contains(u, "DeviceAllow=/dev/net/tun rw\n") || tun == strings.Contains(u, "PrivateDevices=true\n") {
			t.Errorf("tun=%v: device policy wrong:\n%s", tun, u)
		}
	}
}

// TestWriteUnitIfChanged: an outdated unit is replaced once; a current one is
// left alone, so the pre-start self-heal cannot loop.
func TestWriteUnitIfChanged(t *testing.T) {
	reloads := 0
	old := daemonReload
	daemonReload = func() { reloads++ }
	defer func() { daemonReload = old }()
	path := filepath.Join(t.TempDir(), "hedioum.service")
	if writeUnitIfChanged(path, "foreign") {
		t.Fatal("a missing unit (not installed) must not be created")
	}
	if err := os.WriteFile(path, []byte("[Service]\nRestart=always\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if !writeUnitIfChanged(path, "foreign") {
		t.Fatal("an outdated unit was not replaced")
	}
	if got, _ := os.ReadFile(path); string(got) != renderUnit(false) {
		t.Fatal("unit content is not the rendered one")
	}
	if bak, _ := os.ReadFile(path + ".bak"); string(bak) != "[Service]\nRestart=always\n" {
		t.Fatalf("the replaced unit was not kept: %q", bak)
	}
	if writeUnitIfChanged(path, "foreign") {
		t.Fatal("a current unit was rewritten (would loop)")
	}
	if !writeUnitIfChanged(path, "iran") {
		t.Fatal("a role change did not rewrite the unit")
	}
	if reloads != 2 {
		t.Fatalf("%d reloads, want 2", reloads)
	}
}

func TestUsesLocalSSHDecoy(t *testing.T) {
	cases := []struct {
		mimics []config.MimicListener
		want   bool
	}{
		{[]config.MimicListener{{Type: "ssh", Port: 22}}, true},
		{[]config.MimicListener{{Type: "ssh", Port: 22, Decoy: "127.0.0.1:2222"}}, true},
		{[]config.MimicListener{{Type: "ssh", Port: 22, Decoy: "[::1]:2222"}}, true},
		{[]config.MimicListener{{Type: "ssh", Port: 22, Decoy: "10.0.0.5:22"}}, false},
		{[]config.MimicListener{{Type: "tls", Port: 443}}, false},
	}
	for i, c := range cases {
		if got := usesLocalSSHDecoy(&config.AppConfig{Mimics: c.mimics}); got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}
