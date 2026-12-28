package egress

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/reverse"
)

const reverseStableAge = 10 * time.Second

func runReverseHub(ctx context.Context, settings config.ReverseHub) {
	ended := make(chan bool, settings.Pipes)
	active := 0
	backoff := time.Duration(0)
	update := func(failed bool) {
		active--
		if failed {
			backoff = reverseBackoff(backoff)
		} else {
			backoff = 0
		}
	}
	for ctx.Err() == nil {
		if active == settings.Pipes {
			select {
			case failed := <-ended:
				update(failed)
			case <-ctx.Done():
				return
			}
			continue
		}
		select {
		case failed := <-ended:
			update(failed)
			continue
		default:
		}
		if backoff > 0 {
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		session, control, err := dialReverseHub(ctx, settings)
		if err != nil {
			backoff = reverseBackoff(backoff)
			if ctx.Err() == nil {
				slog.Warn("reverse pipe unavailable", "hub", settings.Address, "retry_in", backoff, "err", err)
			}
			continue
		}
		active++
		started := time.Now()
		go func() {
			stop := context.AfterFunc(ctx, func() { session.Close() })
			defer stop()
			handleYamuxSession(session, nil)
		}()
		go func() {
			retiring := readReverseSignal(control, reverse.Retiring) == nil
			control.Close()
			if !retiring {
				session.Close()
			}
			select {
			case ended <- !retiring && time.Since(started) < reverseStableAge:
			case <-ctx.Done():
			}
		}()
	}
}

func reverseBackoff(previous time.Duration) time.Duration {
	return min(time.Minute, max(2*time.Second, 2*previous))
}

func dialReverseHub(ctx context.Context, settings config.ReverseHub) (*yamux.Session, *yamux.Stream, error) {
	dialer := net.Dialer{Timeout: reverse.ControlTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", settings.Address)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	netx.SetKeepAlive(conn)
	host, _, _ := net.SplitHostPort(settings.Address)
	mimicClient := &mimic.TLSClient{Token: settings.Token, ServerName: host}
	secure, err := mimicClient.Dial(conn)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	session, err := yamux.Server(netx.CoalesceYamux(netx.IdleTimeout(secure, pipeIdleTimeout)), foreignYamuxConfig())
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	timer := time.AfterFunc(reverse.ControlTimeout, func() { session.Close() })
	control, err := session.AcceptStream()
	if err == nil {
		err = readReverseSignal(control, reverse.Admitted)
	}
	if !timer.Stop() || err != nil {
		session.Close()
		return nil, nil, fmt.Errorf("hub did not admit reverse pipe")
	}
	return session, control, nil
}

func readReverseSignal(control io.Reader, expected byte) error {
	var data [1]byte
	if _, err := io.ReadFull(control, data[:]); err != nil {
		return err
	}
	if data[0] != expected {
		return fmt.Errorf("unexpected reverse pipe control message")
	}
	return nil
}
