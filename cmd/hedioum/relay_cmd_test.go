package main

import (
	"flag"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

func TestRelayUpstreamFromToken(t *testing.T) {
	tok := pairing.Encode(pairing.Token{ExitIP: "192.0.2.7", AuthKey: "0123456789abcdef0123456789abcdef", SNI: "vpn.example.com",
		Endpoints: map[string]int{"ssh": 22, "tls": 443, "imaps": 993}})
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	uf := addRelayUpstreamFlags(fs)
	if err := fs.Parse([]string{"--token", tok}); err != nil {
		t.Fatal(err)
	}
	n := uf.node("ffffffffffffffffffffffffffffffff")
	if n.Alias != "192.0.2.7" || n.AuthToken != "0123456789abcdef0123456789abcdef" || !n.AdaptiveMbps {
		t.Fatalf("node %+v", n)
	}
	if n.MinConnections != 12 || n.MaxConnections != 24 || n.BandwidthLimitMbps != 32 || n.BandwidthJitterMbps != 8 {
		t.Fatalf("pool %+v", n)
	}
	if len(n.Endpoints) != 3 || n.Endpoints[0].Mimic != "ssh" || n.Endpoints[0].ServerName != "" {
		t.Fatalf("endpoints %+v", n.Endpoints)
	}
	for _, ep := range n.Endpoints[1:] {
		if ep.ServerName != "vpn.example.com" {
			t.Fatalf("a TLS endpoint without the foreign's SNI: %+v", ep)
		}
	}

	fs = flag.NewFlagSet("t", flag.ContinueOnError)
	uf = addRelayUpstreamFlags(fs)
	_ = fs.Parse([]string{"--token", tok, "--cap", "40", "--name", "nl-1"})
	if n := uf.node("ffffffffffffffffffffffffffffffff"); n.AdaptiveMbps || n.BandwidthLimitMbps != 40 || n.Alias != "nl-1" {
		t.Fatalf("a fixed cap: %+v", n)
	}
}

// The relay's persona comes from its own seed: the port flags are setup-foreign's.
func TestRelayMimicsFromItsOwnSeed(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	mf := addMimicFlags(fs)
	_ = fs.Parse([]string{"--persona", "devops", "--tls-port", "8443", "--listen-port", "2200", "--decoy-port", "2022"})
	list, types, persona := mf.resolve("11111111111111111111111111111111")
	if persona != "devops" || len(list) != len(types) || len(list) == 0 {
		t.Fatalf("persona %q, %d listeners for %d types", persona, len(list), len(types))
	}
	for _, ml := range list {
		switch ml.Type {
		case "ssh":
			if ml.Port != 2200 || ml.Decoy != "127.0.0.1:2022" {
				t.Fatalf("ssh listener %+v", ml)
			}
		case "tls":
			if ml.Port != 8443 {
				t.Fatalf("tls listener %+v", ml)
			}
		}
	}
	if mf.httpDecoy() != 80 {
		t.Fatal("the HTTP decoy defaults to 80")
	}
}
