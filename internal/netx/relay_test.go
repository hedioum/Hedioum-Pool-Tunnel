package netx

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

func tcpPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ch := make(chan net.Conn, 1)
	go func() { c, _ := ln.Accept(); ch <- c }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return c.(*net.TCPConn), (<-ch).(*net.TCPConn)
}

// TestRelayHalfClose (N1): the client sends its request and half-closes; the
// server answers only after seeing EOF; the whole answer must reach the client.
func TestRelayHalfClose(t *testing.T) {
	client, relayA := tcpPair(t)
	relayB, server := tcpPair(t)
	defer client.Close()
	defer server.Close()
	go func() {
		Relay(relayA, relayB)
		relayA.Close()
		relayB.Close()
	}()
	go func() {
		req, _ := io.ReadAll(server) // until the client's FIN arrives through the relay
		time.Sleep(100 * time.Millisecond)
		_, _ = server.Write(append([]byte("echo:"), req...))
		server.Close()
	}()
	_, _ = client.Write([]byte("request"))
	_ = client.CloseWrite()
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	got, err := io.ReadAll(client)
	if err != nil || string(got) != "echo:request" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// TestRelayHalfCloseIdle: after a half-close, a silent peer is cut after
// HalfCloseIdle instead of pinning the relay forever.
func TestRelayHalfCloseIdle(t *testing.T) {
	client, relayA := tcpPair(t)
	relayB, server := tcpPair(t)
	defer client.Close()
	defer server.Close()
	done := make(chan struct{})
	go func() {
		relay(relayA, relayB, 200*time.Millisecond)
		relayA.Close()
		relayB.Close()
		close(done)
	}()
	_ = client.CloseWrite()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("relay still running after the idle bound")
	}
}

// TestRelayHalfCloseThroughYamux: the tunnel's topology. client -> hub relay ->
// yamux stream -> egress relay -> target. The client half-closes; the target
// answers after EOF; the answer must arrive in full.
func TestRelayHalfCloseThroughYamux(t *testing.T) {
	c1, c2 := net.Pipe()
	cs, err := yamux.Client(c1, nil)
	if err != nil {
		t.Fatal(err)
	}
	ss, err := yamux.Server(c2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	defer ss.Close()

	client, hubSide := tcpPair(t)
	egressSide, target := tcpPair(t)
	defer client.Close()
	defer target.Close()

	go func() { // hub
		st, err := cs.Open()
		if err != nil {
			return
		}
		Relay(hubSide, st)
		hubSide.Close()
		st.Close()
	}()
	go func() { // egress
		st, err := ss.Accept()
		if err != nil {
			return
		}
		Relay(st, egressSide)
		st.Close()
		egressSide.Close()
	}()
	go func() { // target: answer after the request's EOF
		req, _ := io.ReadAll(target)
		_, _ = target.Write(bytes.Repeat(append([]byte("echo:"), req...), 20000))
		target.Close()
	}()
	_, _ = client.Write([]byte("request"))
	_ = client.CloseWrite()
	_ = client.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(client)
	if err != nil || len(got) != 20000*len("echo:request") {
		t.Fatalf("got %d bytes, %v", len(got), err)
	}
}
