package ingress

import (
	"bytes"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"net"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// feedSocks writes a full SOCKS5 greeting + request to the client side of a pipe
// and returns what the server wrote back (the method reply + any REP).
func TestReadSocksRequestConnect(t *testing.T) {
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()

	go func() {
		// greeting: VER=5, NMETHODS=1, METHOD=0
		c.Write([]byte{0x05, 0x01, 0x00})
		// method reply (2 bytes) is read by us below
		buf := make([]byte, 2)
		c.Read(buf)
		// request: VER,CMD=CONNECT,RSV,ATYP=domain,len,"example.com",port 443
		req := []byte{0x05, cmdConnect, 0x00, addrTypeDomain, byte(len("example.com"))}
		req = append(req, []byte("example.com")...)
		req = append(req, 0x01, 0xBB) // 443
		c.Write(req)
	}()

	cmd, dst, err := readSocksRequest(s)
	if err != nil {
		t.Fatal(err)
	}
	if cmd != cmdConnect {
		t.Fatalf("cmd = %#x", cmd)
	}
	if dst != "example.com:443" {
		t.Fatalf("dst = %q", dst)
	}
}

func TestReadSocksRequestUDPAssociateIPv4(t *testing.T) {
	c, s := net.Pipe()
	defer c.Close()
	defer s.Close()

	go func() {
		c.Write([]byte{0x05, 0x01, 0x00})
		buf := make([]byte, 2)
		c.Read(buf)
		// UDP ASSOCIATE with IPv4 0.0.0.0:0 (typical client "don't know yet")
		c.Write([]byte{0x05, cmdUDPAssociate, 0x00, addrTypeIPv4, 0, 0, 0, 0, 0, 0})
	}()

	cmd, dst, err := readSocksRequest(s)
	if err != nil {
		t.Fatal(err)
	}
	if cmd != cmdUDPAssociate {
		t.Fatalf("cmd = %#x", cmd)
	}
	if dst != "0.0.0.0:0" {
		t.Fatalf("dst = %q", dst)
	}
}

func TestSendSocksReply(t *testing.T) {
	var buf bytes.Buffer
	if err := sendSocksReply(&buf, repSuccess, net.IPv4(127, 0, 0, 1), 40000); err != nil {
		t.Fatal(err)
	}
	got := buf.Bytes()
	want := []byte{0x05, 0x00, 0x00, addrTypeIPv4, 127, 0, 0, 1, 0x9C, 0x40} // 40000 = 0x9C40
	if !bytes.Equal(got, want) {
		t.Fatalf("reply = %v, want %v", got, want)
	}
}

// TestRelayUDP drives the relay pump end-to-end with a fake tunnel stream.
func TestRelayUDP(t *testing.T) {
	relay, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()

	streamHub, streamEgress := net.Pipe() // fake tunnel stream
	ctrlA, ctrlB := net.Pipe()            // fake SOCKS control conn
	defer ctrlA.Close()

	go relayUDP(ctrlB, relay, streamHub)

	// A UDP "client" (stands in for Xray) sends a datagram to the relay socket.
	client, err := net.DialUDP("udp", nil, relay.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// SOCKS UDP header: RSV,FRAG,ATYP=IPv4 8.8.8.8:53 + "ping"
	pkt := []byte{0x00, 0x00, 0x00, addrTypeIPv4, 8, 8, 8, 8, 0x00, 0x35}
	pkt = append(pkt, []byte("ping")...)
	if _, err := client.Write(pkt); err != nil {
		t.Fatal(err)
	}

	// The egress side of the tunnel should receive a tunproto datagram for 8.8.8.8:53.
	streamEgress.SetReadDeadline(time.Now().Add(3 * time.Second))
	addr, payload, err := tunproto.ReadDatagram(streamEgress)
	if err != nil {
		t.Fatalf("read tunnel datagram: %v", err)
	}
	if addr.HostPort() != "8.8.8.8:53" || string(payload) != "ping" {
		t.Fatalf("got addr=%q payload=%q", addr.HostPort(), payload)
	}

	// Now the egress replies with a datagram; the client should get it as a SOCKS reply.
	if err := tunproto.WriteDatagram(streamEgress, tunproto.Addr{IP: net.ParseIP("8.8.8.8"), Port: 53}, []byte("pong")); err != nil {
		t.Fatal(err)
	}
	client.SetReadDeadline(time.Now().Add(3 * time.Second))
	rbuf := make([]byte, 512)
	n, err := client.Read(rbuf)
	if err != nil {
		t.Fatalf("client read: %v", err)
	}
	// Expect SOCKS UDP header (10 bytes for IPv4) + "pong".
	if n < 10 || string(rbuf[10:n]) != "pong" {
		t.Fatalf("client got %d bytes: %v", n, rbuf[:n])
	}

	// Closing the control conn should tear the association down.
	ctrlA.Close()
}

// TestUDPAssociateBindsControlAddress (N2): the relay binds and advertises the
// address the client used to reach the SOCKS port, and only the control peer's
// host may send through it.
func TestUDPAssociateBindsControlAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err != nil {
			return
		}
		if got := relayBindIP(c); !got.Equal(net.IPv4(127, 0, 0, 1)) {
			t.Errorf("bind IP = %v", got)
		}
		if got := controlPeerIP(c); !got.Equal(net.IPv4(127, 0, 0, 1)) {
			t.Errorf("peer IP = %v", got)
		}
		c.Close()
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	<-done
	c.Close()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if got := relayBindIP(a); !got.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("non-TCP control conn: bind IP = %v, want loopback", got)
	}
	if controlPeerIP(a) != nil {
		t.Fatal("non-TCP control conn must not restrict")
	}
}

// TestIsLocalClient (S5): a non-loopback SOCKS bind serves only local ranges.
func TestIsLocalClient(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "10.1.2.3": true, "172.17.0.2": true, "192.168.88.1": true, "100.64.1.1": true,
		"169.254.1.1": true, "::1": true, "fd00::5": true, "fe80::1": true, "::ffff:192.168.1.5": true,
		"8.8.8.8": false, "5.160.1.1": false, "2606:4700::1111": false,
	} {
		if got := isLocalClient(&net.TCPAddr{IP: net.ParseIP(ip)}); got != want {
			t.Errorf("%s: %v, want %v", ip, got, want)
		}
	}
}

// TestSocksAllow: socks_allow adds networks (a LAN with global IPv6, a panel
// on another server); the host's own public address is always served.
func TestSocksAllow(t *testing.T) {
	old := isOwnAddress
	isOwnAddress = func(ip net.IP) bool { return ip.Equal(net.ParseIP("198.51.100.4")) }
	defer func() { isOwnAddress = old }()
	allow := parseAllow(config.ForeignNode{SocksAllow: []string{"2001:db8:5::/64", "203.0.113.7/32", "bad"}})
	if len(allow) != 2 {
		t.Fatalf("parsed %d networks, want 2", len(allow))
	}
	for ip, want := range map[string]bool{
		"2001:db8:5::99": true, "203.0.113.7": true, "198.51.100.4": true, "192.168.1.9": true,
		"2001:db8:6::1": false, "203.0.113.8": false, "8.8.8.8": false,
	} {
		if got := isAllowedClient(&net.TCPAddr{IP: net.ParseIP(ip)}, allow); got != want {
			t.Errorf("%s: %v, want %v", ip, got, want)
		}
	}
}
