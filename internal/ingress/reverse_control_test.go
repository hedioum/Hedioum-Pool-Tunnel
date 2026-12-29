//go:build linux

package ingress

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

func TestReverseControlUsesPrivateUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "hedioum-reverse-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	manager := pool.NewHubManager()
	t.Cleanup(manager.Close)
	path := filepath.Join(dir, reverseControlName)
	listener, err := listenReverseControl(path, manager)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
		t.Fatalf("unexpected control socket mode: %s", info.Mode())
	}
	if duplicate, err := listenReverseControl(path, manager); err == nil {
		duplicate.Close()
		t.Fatal("second listener replaced an active control socket")
	}
	_, err = requestReverseControl(path, reverseControlRequest{Node: "missing", Direction: tunproto.SpeedDown, Seconds: 1})
	if err == nil || !strings.Contains(err.Error(), "does not have a reverse pool") {
		t.Fatalf("unexpected missing-node response: %v", err)
	}
}
