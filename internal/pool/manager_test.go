package pool

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// fakeDialer pairs a yamux client/server over an in-memory pipe and drains any
// streams the pool opens, standing in for a real egress. It reports "ssh" so the
// warm-up count stays stable during the test (SSH rotates only on a multi-hour
// schedule, so no pipe retires mid-test).
func fakeDialer() (*yamux.Session, string, error) {
	c, s := net.Pipe()
	go func() {
		srv, err := yamux.Server(s, yamux.DefaultConfig())
		if err != nil {
			s.Close()
			return
		}
		for {
			st, err := srv.AcceptStream()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, st)
		}
	}()
	sess, err := yamux.Client(c, yamux.DefaultConfig())
	return sess, "ssh", err
}

func TestSubPoolsTCPandUDP(t *testing.T) {
	hm := NewHubManager()
	cfg := config.ForeignNode{
		Alias:               "n1",
		TargetIP:            "1.2.3.4",
		MinConnections:      1,
		MaxConnections:      3,
		BandwidthLimitMbps:  50,
		BandwidthJitterMbps: 5,
	}
	hm.RegisterNode(cfg, fakeDialer)

	// Warm-up: TCP min (1) + UDP min (udpMinConns=2) = 3 physical connections.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if hm.GetStats("n1").ActiveConns >= 1+udpMinConns {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("pools did not warm up: %+v", hm.GetStats("n1"))
		}
		time.Sleep(100 * time.Millisecond)
	}

	tcpStream, err := hm.GetStreamTCP("n1")
	if err != nil {
		t.Fatalf("GetStreamTCP: %v", err)
	}
	defer tcpStream.Close()

	udpStream, err := hm.GetStreamUDP("n1")
	if err != nil {
		t.Fatalf("GetStreamUDP: %v", err)
	}
	defer udpStream.Close()

	if _, err := hm.GetStreamTCP("unknown"); err == nil {
		t.Fatal("expected an error for an unknown node")
	}
}

// A UDP stream asked while the UDP sub-pool has no pipe rides a TCP pipe, and the UDP
// sub-pool dials at once (not at the watchdog's next round).
func TestUDPWithoutAPipeRidesTCP(t *testing.T) {
	hm := NewHubManager()
	hm.RegisterRelayNode(config.ForeignNode{Alias: "n1", TargetIP: "1.2.3.4", MinConnections: 1, MaxConnections: 2,
		BandwidthLimitMbps: 50, AuthToken: "00112233445566778899aabbccddeeff"}, fakeDialer)
	defer hm.Close()
	np, _ := hm.lookup("n1")
	active := func(p *NodePool) int { return p.openCount() }
	deadline := time.Now().Add(10 * time.Second)
	for active(np.tcp) < 1 || active(np.udp) < 1 {
		if time.Now().After(deadline) {
			t.Fatal("pools did not warm up")
		}
		time.Sleep(50 * time.Millisecond)
	}
	np.udp.mu.Lock()
	for _, s := range np.udp.sessions {
		s.Close()
	}
	np.udp.mu.Unlock()
	for active(np.udp) != 0 {
		time.Sleep(10 * time.Millisecond)
	}
	st, err := hm.GetStreamUDPFor("n1", "ali")
	if err != nil {
		t.Fatalf("no UDP stream without a UDP pipe: %v", err)
	}
	st.Close()
	deadline = time.Now().Add(healthCheckFreq / 2)
	for active(np.udp) < 1 {
		if time.Now().After(deadline) {
			t.Fatal("the UDP sub-pool waited for the watchdog")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
