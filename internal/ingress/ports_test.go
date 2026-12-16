package ingress

import (
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

func TestPortsAndProbe(t *testing.T) {
	// One port refuses, one accepts and hangs up: neither is our server. The refusing
	// one is port 1, which only root may bind: a port freed by this test could be taken
	// by a test of another package running alongside, which then answers.
	const closed = "127.0.0.1:1"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	node := config.ForeignNode{Alias: "n", AuthToken: "0123456789abcdef0123456789abcdef", MaxConnections: 1,
		Endpoints: []config.Endpoint{{Target: closed, Mimic: "tls"}, {Target: ln.Addr().String(), Mimic: "imaps"}}}
	socks, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := StartLocalHub(node, 0, 1, socks)
	defer h.Close()
	state := func() map[string]string {
		out := map[string]string{}
		ports, _ := h.Ports()
		for _, p := range ports {
			out[p.Mimic] = p.State + " " + p.Reason
		}
		return out
	}
	if got := fmt.Sprint(state()); got != "map[imaps:unknown  tls:unknown ]" {
		t.Error(got)
	}
	h.Probe()
	if got := fmt.Sprint(state()); got != "map[imaps:down handshake tls:down refused]" {
		t.Error(got)
	}
	d := h.cur.Load().dialer
	d.recordSuccess(closed)
	d.recordRTT(closed, 90*time.Millisecond)
	if got := state()["tls"]; got != "ready " {
		t.Error(got)
	}
	d.recordFailure(closed, errHandshake)
	if got := state()["tls"]; got != "unstable handshake" {
		t.Error(got)
	}
}

// Look visits, once, only the ports nobody has tried yet.
func TestLookTriesUnknownPortsOnce(t *testing.T) {
	defer func(f func() time.Duration) { lookPause = f }(lookPause)
	lookPause = func() time.Duration { return 0 }
	var hits [2]atomic.Int32
	var lns [2]net.Listener
	for i := range lns {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		lns[i] = ln
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				hits[i].Add(1)
				c.Close()
			}
		}()
	}
	node := config.ForeignNode{Alias: "n", AuthToken: "0123456789abcdef0123456789abcdef", MaxConnections: 1,
		Endpoints: []config.Endpoint{{Target: lns[0].Addr().String(), Mimic: "tls"}, {Target: lns[1].Addr().String(), Mimic: "imaps"}}}
	socks, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := StartLocalHub(node, 0, 0, socks)
	defer h.Close()
	time.Sleep(300 * time.Millisecond) // let the pool's own dials settle
	h.Close()                          // no more pool dials: count only what Look does
	d := h.cur.Load().dialer
	d.mu.Lock()
	d.health = map[string]*epHealth{}
	d.mu.Unlock()
	d.recordFailure(lns[0].Addr().String(), errHandshake) // known already
	b0, b1 := hits[0].Load(), hits[1].Load()
	h.Look()
	time.Sleep(100 * time.Millisecond)
	if a0, a1 := hits[0].Load(), hits[1].Load(); a0 != b0 || a1 != b1+1 {
		t.Fatalf("Look must try the unknown port once and leave the known one: %d,%d -> %d,%d", b0, b1, a0, a1)
	}
}
