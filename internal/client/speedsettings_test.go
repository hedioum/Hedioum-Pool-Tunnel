package client

import (
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

func TestSpeedSettings(t *testing.T) {
	base := DefaultSettings()
	for _, c := range []struct {
		pipes, mbps int
		ok          bool
	}{
		{20, 0, true}, {3, 0, true}, {40, 200, true}, {12, NoLimit, true}, {20, 20, true},
		{2, 0, false}, {41, 0, false}, {20, 19, false}, {20, 201, false}, {20, -2, false},
	} {
		s := base
		s.MaxPipes, s.PipeMbps = c.pipes, c.mbps
		if err := s.Validate(); (err == nil) != c.ok {
			t.Errorf("pipes %d mbps %d: err %v, want ok=%v", c.pipes, c.mbps, err, c.ok)
		}
	}

	node := func(s Settings, min int) config.ForeignNode {
		n := config.ForeignNode{MinConnections: min, BandwidthLimitMbps: pipeMbps, BandwidthJitterMbps: pipeJitter}
		s.applyTo(&n)
		return n
	}
	s := base
	if n := node(s, tcpMinPipes); n.BandwidthLimitMbps != pipeMbps || n.BandwidthJitterMbps != pipeJitter || n.MaxConnections != 20 {
		t.Errorf("default: %+v", n)
	}
	s.PipeMbps, s.MaxPipes = NoLimit, 3
	if n := node(s, tcpMinPipes); n.BandwidthLimitMbps != pool.Unlimited || n.BandwidthJitterMbps != 0 || n.MinConnections != 3 || n.MaxConnections != 3 {
		t.Errorf("no limit, 3 pipes: %+v", n)
	}
	s.PipeMbps = 100
	if n := node(s, phoneMinPipes); n.BandwidthLimitMbps != 100 || n.BandwidthJitterMbps != 25 {
		t.Errorf("100 Mbit/s: %+v", n)
	}
}
