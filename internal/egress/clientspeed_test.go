package egress

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/client"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

// TestClientSpeedTest runs the clients' speed test against this server's own handling of
// a connection, unchanged: the test needs nothing new on the server.
func TestClientSpeedTest(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m := &mimic.TLSMimic{Token: key, Filter: securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleIncomingConnection(c, c, m, "tls", func() {})
		}
	}()

	node := config.ForeignNode{Alias: "server", TargetIP: "127.0.0.1", AuthToken: key, MinConnections: 3, MaxConnections: 20,
		BandwidthLimitMbps: 60, BandwidthJitterMbps: 15, Endpoints: []config.Endpoint{{Target: ln.Addr().String(), Mimic: "tls"}}}
	hub := ingress.StartLocalHub(node, 1, 2, nil)
	defer hub.Close()
	for end := time.Now().Add(15 * time.Second); hub.Stats().ActiveConns < 3; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no pipes")
		}
	}
	r := client.MeasureSpeed(context.Background(), hub, 2*time.Second)
	t.Logf("%+v", r)
	if r.Code != "" || r.LineDown <= 0 || r.LineUp <= 0 || r.TunnelDown <= 0 || r.TunnelUp <= 0 || r.Running || r.Done == 0 {
		t.Fatalf("incomplete: %+v", r)
	}
	// Four streams over at most four pipes, each held to 60±15 Mbit/s with a burst.
	if r.TunnelDown > 4*75*1.3 {
		t.Errorf("the tunnel figure is not limited: %+v", r)
	}
	if ports, _ := hub.Ports(); len(ports) != 1 || ports[0].Pipes < 3 {
		t.Errorf("the pool lost pipes: %+v", ports)
	}
	// The apps' "test all ports" (LocalHub.Probe) dials each port with ProbeEndpoint and
	// must find this server working, every time: a probe that failed against a real
	// server would show good ports as down. Each try is a fresh login for the replay filter.
	for i := range 3 {
		if rtt, err := ingress.ProbeEndpoint(node.Endpoints[0], key); err != nil || rtt <= 0 {
			t.Errorf("probe %d of a working server: %v, %v", i, rtt, err)
		}
	}
}
