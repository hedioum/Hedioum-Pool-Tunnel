package ingress

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

const reverseControlName = "reverse.sock"

type reverseControlRequest struct {
	Node      string
	Direction byte
	Seconds   int
	Retire    bool
}

type reverseControlReply struct {
	Mbps  float64
	Error string
}

func reverseControlPath() string {
	dir := os.Getenv("STATE_DIRECTORY")
	if dir == "" {
		dir = "/var/lib/hedioum"
	}
	return filepath.Join(dir, reverseControlName)
}

func listenReverseControl(path string, manager *pool.HubManager) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%s must be a private state directory", dir)
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		existing, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			existing.Close()
			return nil, errors.New("reverse control socket already in use")
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	go func() {
		// Allow a retirement request while an operator's speedtest is in flight.
		slot := make(chan struct{}, 2)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case slot <- struct{}{}:
				go func() {
					defer func() { <-slot }()
					handleReverseControl(conn, manager)
				}()
			default:
				_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
				_ = tunproto.WriteJSON(conn, reverseControlReply{Error: "reverse control is busy"})
				conn.Close()
			}
		}
	}()
	return ln, nil
}

func handleReverseControl(conn net.Conn, manager *pool.HubManager) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var req reverseControlRequest
	if err := tunproto.ReadJSON(conn, &req); err != nil {
		return
	}
	var reply reverseControlReply
	var err error
	if req.Retire {
		err = manager.RetireReverseTCP(req.Node)
		if err == nil {
			slog.Info("requested reverse pipe retirement", "node", req.Node, "pool", "tcp")
		}
	} else if !manager.IsReverse(req.Node) {
		err = errors.New("node does not have a reverse pool")
	} else if req.Seconds < 1 || req.Seconds > 30 || (req.Direction != tunproto.SpeedDown && req.Direction != tunproto.SpeedUp) {
		err = errors.New("invalid reverse speedtest direction or duration")
	} else {
		_ = conn.SetDeadline(time.Now().Add(time.Duration(req.Seconds+8) * time.Second))
		var stream net.Conn
		stream, err = manager.GetStreamControl(req.Node)
		if err == nil {
			defer stream.Close()
			reply.Mbps, err = measureReverseSpeedtest(stream, req.Direction, req.Seconds)
		}
	}
	if err != nil {
		reply.Error = err.Error()
	}
	_ = tunproto.WriteJSON(conn, reply)
}

func requestReverseControl(path string, req reverseControlRequest) (reverseControlReply, error) {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return reverseControlReply{}, fmt.Errorf("hub reverse control socket: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Duration(req.Seconds+10) * time.Second))
	if err := tunproto.WriteJSON(conn, req); err != nil {
		return reverseControlReply{}, err
	}
	var reply reverseControlReply
	if err := tunproto.ReadJSON(conn, &reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func ReverseSpeedtest(node string, direction byte, seconds int) (float64, error) {
	reply, err := requestReverseControl(reverseControlPath(), reverseControlRequest{Node: node, Direction: direction, Seconds: seconds})
	return reply.Mbps, err
}

func RetireReversePipe(node string) error {
	_, err := requestReverseControl(reverseControlPath(), reverseControlRequest{Node: node, Retire: true})
	return err
}

// measureReverseSpeedtest runs the existing speedtest protocol on a pool stream.
func measureReverseSpeedtest(stream net.Conn, direction byte, seconds int) (float64, error) {
	deadline := time.Now().Add(time.Duration(seconds+5) * time.Second)
	_ = stream.SetDeadline(deadline)
	if err := tunproto.WriteSpeedtestHeader(stream, direction, uint16(seconds)); err != nil {
		return 0, err
	}
	buf := make([]byte, 64*1024)
	var total int64
	start := time.Now()
	end := start.Add(time.Duration(seconds) * time.Second)
	_ = stream.SetDeadline(end)
	switch direction {
	case tunproto.SpeedDown:
		// A shaped stream may still have buffered bytes after the foreign
		// stops sending. Finish the sample on time instead of draining them.
		for time.Now().Before(end) {
			n, err := stream.Read(buf)
			total += int64(n)
			if err != nil {
				if time.Now().Before(end) && !errors.Is(err, io.EOF) {
					return 0, err
				}
				break
			}
		}
	case tunproto.SpeedUp:
		for i := 0; i+8 <= len(buf); i += 8 {
			binary.LittleEndian.PutUint64(buf[i:], rand.Uint64())
		}
		for time.Now().Before(end) {
			n, err := stream.Write(buf)
			total += int64(n)
			if err != nil {
				if time.Now().Before(end) {
					return 0, err
				}
				break
			}
		}
	}
	elapsed := time.Since(start)
	if total == 0 || elapsed <= 0 {
		return 0, errors.New("speedtest transferred no data")
	}
	return float64(total) * 8 / elapsed.Seconds() / 1e6, nil
}
