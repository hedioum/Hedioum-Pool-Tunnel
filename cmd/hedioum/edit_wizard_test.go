package main

import (
	"reflect"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// TestEditedNodeKeepsUnaskedSettings (O3): the interactive node edit must not
// drop the SOCKS bind, TUN, DNS or gateway settings it does not ask about.
func TestEditedNodeKeepsUnaskedSettings(t *testing.T) {
	node := config.ForeignNode{
		Alias: "b", LocalSocksPort: 40001, SocksBind: "172.17.0.2", AuthToken: "old",
		TunEnabled: true, TunName: "hedioum1", TunAddr: "10.200.1.1/24", DNSEnabled: true,
		GatewayEnabled: true, GatewayIface: "eth0", GatewayLAN: []string{"192.168.88.0/24"},
		Endpoints:      []config.Endpoint{{Target: "1.2.3.4:443", Mimic: "tls"}},
		MinConnections: 4, MaxConnections: 10, BandwidthLimitMbps: 50, BandwidthJitterMbps: 5,
	}
	eps := []config.Endpoint{{Target: "5.6.7.8:443", Mimic: "tls"}}
	got := editedNode(node, 40005, "new", eps, 2, 8, 0, 0)

	want := node
	want.LocalSocksPort, want.AuthToken, want.Endpoints = 40005, "new", eps
	want.MinConnections, want.MaxConnections, want.BandwidthLimitMbps, want.BandwidthJitterMbps = 2, 8, 0, 0
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("edited node:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseCIDRList(t *testing.T) {
	got, err := parseCIDRList(" 2001:db8:5::/64, 203.0.113.7/32 ,,")
	if err != nil || len(got) != 2 || got[0] != "2001:db8:5::/64" {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := parseCIDRList(""); err != nil || got != nil {
		t.Fatalf("empty: %v %v", got, err)
	}
	if _, err := parseCIDRList("203.0.113.7"); err == nil {
		t.Fatal("a bare address must be refused (CIDR required)")
	}
}
