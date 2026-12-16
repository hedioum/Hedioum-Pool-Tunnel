package ingress

import (
	"fmt"
	"net"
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
