package ingress

import (
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/inbound"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/reverse"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

type reverseListener struct {
	net.Listener
	serve func()
}

func bindReverse(node config.ForeignNode, manager *pool.HubManager, certDir string) (*reverseListener, error) {
	settings := node.ReverseListener
	address, err := netip.ParseAddrPort(settings.Bind)
	if err != nil {
		return nil, err
	}
	allowed, err := netip.ParsePrefix(settings.Allow)
	if err != nil {
		return nil, err
	}
	cert, err := tlscert.NewCertManager(certDir, "", "", "")
	if err != nil {
		return nil, err
	}
	ml := config.MimicListener{Type: "tls", Port: int(address.Port())}
	server := &inbound.Server{
		Cfg:     &config.AppConfig{AuthToken: settings.Token},
		Filter:  securestream.NewReplayFilter(0),
		CertMgr: cert,
		Compat:  mimic.NewCompat("off", ""),
		OnPipe:  func(pipe inbound.Pipe) { adoptReverse(pipe, node.Alias, manager) },
	}
	handler, err := server.BuildMimic(ml)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", settings.Bind)
	if err != nil {
		return nil, fmt.Errorf("reverse listener %s: %w", settings.Bind, err)
	}
	pre := inbound.NewPreAuth(nil)
	return &reverseListener{Listener: ln, serve: func() {
		netx.AcceptLoop(ln, "reverse", func(conn net.Conn) {
			source, err := netip.ParseAddr(inbound.PeerIP(conn))
			if err != nil || (!allowed.Contains(source) && !allowed.Contains(source.Unmap())) {
				conn.Close()
				return
			}
			release := pre.Admit(netx.SourceKey(source.String()), conn)
			go server.HandleConn(conn, conn, handler, "tls", release)
		})
	}}, nil
}

func adoptReverse(pipe inbound.Pipe, alias string, manager *pool.HubManager) {
	netx.SetKeepAlive(pipe.Raw)
	wire := pool.NewWireConn(netx.CoalesceYamux(pipe.Conn))
	wire.Raw = pipe.Raw
	session, err := yamux.Client(wire, hubYamuxConfig())
	if err != nil {
		pipe.Conn.Close()
		return
	}
	control, err := session.OpenStream()
	if err != nil {
		session.Close()
		return
	}
	retiring, err := manager.AdoptReverse(alias, session)
	if err != nil {
		session.Close()
		return
	}
	slog.Info("reverse pipe admitted", "node", alias, "peer", pipe.ClientIP)
	go keepAlive(session, wire, func(time.Duration) {})
	defer control.Close()
	control.SetWriteDeadline(time.Now().Add(reverse.ControlTimeout))
	if _, err := control.Write([]byte{reverse.Admitted}); err != nil {
		session.Close()
		return
	}
	select {
	case <-session.CloseChan():
	case <-retiring:
		control.SetWriteDeadline(time.Now().Add(reverse.ControlTimeout))
		if _, err := control.Write([]byte{reverse.Retiring}); err != nil {
			session.Close()
		}
	}
}
