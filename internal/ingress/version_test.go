package ingress

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// fakeServer is an SSH-mimic egress whose streams answer the version question, or,
// like a server from before it, close every stream they do not know.
func fakeServer(t *testing.T, token string, answers bool) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sm := &mimic.SSHMimic{Token: token, Filter: securestream.NewReplayFilter(0)}
				authed, _, err := sm.Accept(conn)
				if err != nil {
					return
				}
				sess, err := yamux.Server(authed, hubYamuxConfig())
				if err != nil {
					return
				}
				for {
					s, err := sess.AcceptStream()
					if err != nil {
						return
					}
					go func() {
						defer s.Close()
						if ty, err := tunproto.ReadStreamType(s); err != nil || ty != tunproto.StreamVersion || !answers {
							return
						}
						if _, err := tunproto.ReadVersionRequest(s); err == nil {
							_ = tunproto.WriteVersionReply(s, 5, "v1.2.3")
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func TestServerVersion(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		answers bool
		proto   int
		release string
	}{{true, 5, "v1.2.3"}, {false, 1, ""}} {
		node := config.ForeignNode{Alias: "n", AuthToken: token, MinConnections: 1, MaxConnections: 1,
			BandwidthLimitMbps: 60, Endpoints: []config.Endpoint{{Target: fakeServer(t, token, c.answers), Mimic: "ssh"}}}
		socks, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		h := StartLocalHub(node, 0, 1, socks)
		deadline := time.Now().Add(10 * time.Second)
		for h.Stats().ActiveConns == 0 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		p, v, err := h.ServerVersion(context.Background())
		h.Close()
		if err != nil || p != c.proto || v != c.release {
			t.Errorf("answers=%v: got %d %q %v, want %d %q", c.answers, p, v, err, c.proto, c.release)
		}
	}
}
