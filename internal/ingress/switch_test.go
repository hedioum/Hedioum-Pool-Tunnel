package ingress

import (
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// Switch closes the old pool before the new one dials: no dial towards the old node
// starts after it, and the failure count starts again.
func TestSwitchClosesFirst(t *testing.T) {
	var mu sync.Mutex
	var dials []string
	switched := false
	late := ""
	held := make(chan struct{}) // the new node's dials fail only once the count was read
	SetPhysicalDialer(func(addr string, _ time.Duration) (net.Conn, error) {
		mu.Lock()
		dials = append(dials, addr)
		if switched && strings.HasPrefix(addr, "192.0.2.1:") {
			late = addr
		}
		mu.Unlock()
		if strings.HasPrefix(addr, "192.0.2.2:") {
			<-held
		}
		return nil, errors.New("refused")
	})
	defer SetPhysicalDialer(nil)
	node := func(ip string) config.ForeignNode {
		return config.ForeignNode{Alias: "server", TargetIP: ip, AuthToken: "0123456789abcdef0123456789abcdef", MinConnections: 3, MaxConnections: 5,
			Endpoints: []config.Endpoint{{Target: ip + ":443", Mimic: "tls"}}}
	}
	h := StartLocalHub(node("192.0.2.1"), 0, 0, nil)
	defer h.Close()
	var once sync.Once
	release := func() { once.Do(func() { close(held) }) }
	defer release()
	deadline := time.Now().Add(20 * time.Second)
	for h.DialFailures() < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if h.DialFailures() < 2 {
		t.Fatal("no failed dials counted")
	}
	h.Switch(node("192.0.2.2"))
	mu.Lock()
	switched = true
	mu.Unlock()
	if h.DialFailures() != 0 {
		t.Error("the new node inherited the failures")
	}
	release()
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(dials)
		got := n > 0 && strings.HasPrefix(dials[n-1], "192.0.2.2:")
		mu.Unlock()
		if got {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(3 * time.Second) // dials the old pool had scheduled would run by now
	mu.Lock()
	defer mu.Unlock()
	if late != "" {
		t.Errorf("dialed the old node after the switch: %v", dials)
	}
	if ports, _ := h.Ports(); len(ports) != 1 || h.cur.Load().dialer.node.TargetIP != "192.0.2.2" {
		t.Errorf("%+v", ports)
	}
}
