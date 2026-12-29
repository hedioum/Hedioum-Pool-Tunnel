package pool

import (
	"net"
	"testing"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

func TestReverseRetirementAllowsReplacementWhileDraining(t *testing.T) {
	manager := NewHubManager()
	t.Cleanup(manager.Close)
	manager.RegisterNode(config.ForeignNode{Alias: "hub"}, nil)
	pipe := func() *yamux.Session {
		t.Helper()
		local, peer := net.Pipe()
		t.Cleanup(func() { local.Close(); peer.Close() })
		cfg := yamux.DefaultConfig()
		cfg.EnableKeepAlive = false
		session, err := yamux.Client(local, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { session.Close() })
		return session
	}
	first := pipe()
	retiring, err := manager.AdoptReverse("hub", first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AdoptReverse("hub", pipe()); err != nil {
		t.Fatal(err)
	}
	node, err := manager.lookup("hub")
	if err != nil {
		t.Fatal(err)
	}
	node.udp.mu.Lock()
	node.udp.sessions[0].SetDraining()
	node.udp.mu.Unlock()
	select {
	case <-retiring:
	default:
		t.Fatal("retirement did not notify the reverse peer")
	}
	if _, err := manager.AdoptReverse("hub", pipe()); err != nil {
		t.Fatal(err)
	}
	node.udp.mu.RLock()
	defer node.udp.mu.RUnlock()
	if first.IsClosed() || node.udp.activeCountLocked() != udpMinConns {
		t.Fatal("the replacement must coexist with the original draining pipe")
	}
}
