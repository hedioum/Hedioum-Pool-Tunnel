package egress

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
)

// TestLivingPipeRenewsTrust (R3-3): while a hub's pipe lives, its source's
// trust is renewed, so long-lived pipes keep the hub exempt after the first hour.
func TestLivingPipeRenewsTrust(t *testing.T) {
	oldSet, oldEvery := authedSources, trustRefresh
	authedSources, trustRefresh = netx.NewTrustSet(), 20*time.Millisecond
	defer func() { authedSources, trustRefresh = oldSet, oldEvery }()

	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	s, err := yamux.Server(a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := yamux.Client(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	done := make(chan struct{})
	go func() { keepTrusted(s, "198.51.100.9"); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for !authedSources.Has("198.51.100.9") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !authedSources.Has("198.51.100.9") {
		t.Fatal("a living pipe did not renew its source's trust")
	}
	s.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("trust renewal did not stop with the pipe")
	}
}
