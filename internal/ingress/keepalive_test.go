package ingress

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// TestKeepAliveClosesDeadPipe: a pipe whose peer stops answering pings (a
// black-holed path) is closed by the first failed ping, not left in the pool.
func TestKeepAliveClosesDeadPipe(t *testing.T) {
	old := pingWait
	pingWait = func() time.Duration { return 10 * time.Millisecond }
	defer func() { pingWait = old }()

	a, b := net.Pipe()
	defer b.Close()
	go func() { _, _ = io.Copy(io.Discard, b) }() // swallows everything, answers nothing
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.ConnectionWriteTimeout = 200 * time.Millisecond
	cfg.LogOutput = io.Discard
	s, err := yamux.Client(a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { keepAlive(s, func(time.Duration) {}); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("keepAlive did not give up on a dead pipe")
	}
	if !s.IsClosed() {
		t.Fatal("a pipe whose ping failed must be closed")
	}
}
