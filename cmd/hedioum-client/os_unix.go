//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/client"
)

func install(exe string, uid int, _ string) error { return client.Install(exe, uid) }

// serveHelper runs the service until it is told to stop.
func serveHelper(run func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	return run(ctx)
}

func systemCommand(cmd string) error { return fmt.Errorf("%s is only for Windows", cmd) }

const installHint = "sudo hedioum-client install"
