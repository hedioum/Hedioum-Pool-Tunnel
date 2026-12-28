package egress

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/inbound"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

func TestReverseRedialBacksOffAfterRejectedPipe(t *testing.T) {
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
