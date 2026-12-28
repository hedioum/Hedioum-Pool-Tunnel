package egress

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/inbound"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/reverse"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

func reverseTestHub(t *testing.T) (net.Listener, mimic.ServerMimic, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	token := strings.Repeat("a", 64)
	cert, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	server := inbound.Server{
		Cfg:     &config.AppConfig{AuthToken: token},
		Filter:  securestream.NewReplayFilter(0),
		CertMgr: cert,
		Compat:  mimic.NewCompat("off", ""),
	}
	handler, err := server.BuildMimic(config.MimicListener{Type: "tls", Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	return ln, handler, token
}

func TestReverseRedialBacksOffAfterRejectedPipe(t *testing.T) {
	ln, handler, token := reverseTestHub(t)
	arrivals := make(chan time.Time, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			secure, _, err := handler.Accept(conn)
			if err != nil {
				conn.Close()
				return
			}
			// A full hub authenticates the foreign but sends no pool admission.
			secure.Close()
			select {
			case arrivals <- time.Now():
			default:
			}
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runReverseHub(ctx, config.ReverseHub{Address: ln.Addr().String(), Token: token, Pipes: 3})
	}()
	arrival := func() time.Time {
		t.Helper()
		select {
		case ts := <-arrivals:
			return ts
		case <-time.After(5 * time.Second):
			t.Fatal("reverse pipe was not dialed")
			return time.Time{}
		}
	}
	first := arrival()
	second := arrival()
	if delay := second.Sub(first); delay < 2*time.Second {
		t.Fatalf("reverse dial retried after %v", delay)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("dialer did not stop during backoff")
	}
}

func TestReverseRetirementRedialsWhileExistingStreamStaysOpen(t *testing.T) {
	ln, handler, token := reverseTestHub(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go runReverseHub(ctx, config.ReverseHub{Address: ln.Addr().String(), Token: token, Pipes: 3})

	type pipe struct {
		session *yamux.Session
		control *yamux.Stream
	}
	arrivals := make(chan pipe, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			secure, _, err := handler.Accept(conn)
			if err != nil {
				conn.Close()
				return
			}
			cfg := yamux.DefaultConfig()
			cfg.EnableKeepAlive = false
			session, err := yamux.Client(secure, cfg)
			if err != nil {
				conn.Close()
				return
			}
			control, err := session.OpenStream()
			if err == nil {
				_, err = control.Write([]byte{reverse.Admitted})
			}
			if err != nil {
				session.Close()
				return
			}
			select {
			case arrivals <- pipe{session, control}:
			case <-ctx.Done():
				session.Close()
				return
			}
		}
	}()
	accept := func(timeout time.Duration) pipe {
		t.Helper()
		select {
		case p := <-arrivals:
			t.Cleanup(func() { p.session.Close() })
			return p
		case <-time.After(timeout):
			t.Fatal("expected another admitted reverse pipe")
			return pipe{}
		}
	}
	first := accept(5 * time.Second)
	accept(5 * time.Second)
	accept(5 * time.Second)
	stream, err := first.session.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := first.control.Write([]byte{reverse.Retiring}); err != nil {
		t.Fatal(err)
	}
	accept(2 * time.Second)
	if first.session.IsClosed() {
		t.Fatal("retirement closed the original pipe before its stream finished")
	}
	stream.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := stream.Write([]byte{tunproto.StreamAccount}); err != nil {
		t.Fatal(err)
	}
	var account users.Account
	if err := tunproto.ReadJSON(stream, &account); err != nil {
		t.Fatalf("existing stream lost after replacement: %v", err)
	}
}
