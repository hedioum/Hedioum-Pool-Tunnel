package egress

import (
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// echoServer answers every datagram with "<tag>:<source port>:<payload>".
func echoServer(t *testing.T, tag string) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, src, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = c.WriteToUDP([]byte(tag+":"+strconv.Itoa(src.Port)+":"+string(buf[:n])), src)
		}
	}()
	return c
}

// allowLoopback lets the tests target loopback echo servers through the gate;
// the name "echo.test" resolves to 127.0.0.1.
func allowLoopback(t *testing.T) {
	orig := vetUDPHost
	vetUDPHost = func(host string) (net.IP, bool, error) {
		if host == "echo.test" {
			return net.IPv4(127, 0, 0, 1).To4(), true, nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return ip.To4(), true, nil
		}
		return orig(host)
	}
	t.Cleanup(func() { vetUDPHost = orig })
}

func udpRoundTrip(t *testing.T, hub net.Conn, to tunproto.Addr, payload string) (tunproto.Addr, string) {
	t.Helper()
	if err := tunproto.WriteDatagram(hub, to, []byte(payload)); err != nil {
		t.Fatal(err)
	}
	_ = hub.SetReadDeadline(time.Now().Add(3 * time.Second))
	addr, got, err := tunproto.ReadDatagram(hub)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return addr, string(got)
}

func TestHandleUDPStreamRelay(t *testing.T) {
	allowLoopback(t)
	e := echoServer(t, "e")
	port := uint16(e.LocalAddr().(*net.UDPAddr).Port)
	hub, egress := net.Pipe()
	defer hub.Close()
	go handleUDPStream(egress)

	to := tunproto.Addr{IP: net.IPv4(127, 0, 0, 1), Port: port}
	from, got := udpRoundTrip(t, hub, to, "hello-udp")
	if from.HostPort() != to.HostPort() || got[len(got)-len("hello-udp"):] != "hello-udp" {
		t.Fatalf("response %q from %s", got, from.HostPort())
	}
	// A name target: the response is reported under the name, as before.
	named := tunproto.Addr{Domain: "echo.test", Port: port}
	if from, _ := udpRoundTrip(t, hub, named, "x"); from.HostPort() != named.HostPort() {
		t.Fatalf("response source = %s, want %s", from.HostPort(), named.HostPort())
	}
}

// TestUDPEndpointIndependentMapping (N7): two destinations see the same source
// port, and a third party that was never contacted cannot inject.
func TestUDPEndpointIndependentMapping(t *testing.T) {
	allowLoopback(t)
	e1, e2 := echoServer(t, "a"), echoServer(t, "b")
	hub, egress := net.Pipe()
	defer hub.Close()
	go handleUDPStream(egress)

	_, r1 := udpRoundTrip(t, hub, tunproto.Addr{IP: net.IPv4(127, 0, 0, 1), Port: uint16(e1.LocalAddr().(*net.UDPAddr).Port)}, "1")
	_, r2 := udpRoundTrip(t, hub, tunproto.Addr{IP: net.IPv4(127, 0, 0, 1), Port: uint16(e2.LocalAddr().(*net.UDPAddr).Port)}, "2")
	p1, p2 := r1[2:len(r1)-2], r2[2:len(r2)-2]
	if p1 != p2 {
		t.Fatalf("source port differs per destination (%s vs %s): symmetric NAT", p1, p2)
	}

	// A stranger sends to the mapped port: it must not reach the hub.
	stranger, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	mapped, _ := strconv.Atoi(p1)
	_, _ = stranger.WriteToUDP([]byte("inject"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: mapped})
	_ = hub.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if _, got, err := tunproto.ReadDatagram(hub); err == nil {
		t.Fatalf("a datagram from an uncontacted peer was delivered: %q", got)
	}
}

// TestUDPBlocksSSRF ensures UDP targets get the same SSRF gate as TCP.
func TestUDPBlocksSSRF(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1", "192.168.1.1", "::1", "64:ff9b::a00:1"} {
		if _, _, err := vetUDPHost(host); !errors.Is(err, errBlockedTarget) {
			t.Errorf("UDP target %q err = %v, want errBlockedTarget", host, err)
		}
	}
}
