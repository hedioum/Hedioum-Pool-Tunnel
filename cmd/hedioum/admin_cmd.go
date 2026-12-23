package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/logging"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/serveradmin"
)

// cmdAdminHelper is run by hedioum-admin.service (as root, outside the daemon's sandbox)
// when the daemon left a request of the owner: an update or a restart. Internal.
func cmdAdminHelper() {
	if os.Geteuid() != 0 {
		fail("admin-helper must run as root")
	}
	logging.Init(false)
	if err := serveradmin.NewHelper(Version).Serve(context.Background()); err != nil {
		fail("%v", err)
	}
}

// adminLayout is where an update through the tunnel keeps the program it replaced (a
// variable for tests).
var adminLayout = serveradmin.Default

// restoreUnconfirmedUpdate runs before the daemon starts, as root: an update through the
// tunnel that a reboot or crash cut off before its confirmation is taken back.
func restoreUnconfirmedUpdate() bool {
	return serveradmin.RestoreAfterReboot(adminLayout, daemonReload)
}

// unitDir is where systemd units are installed; systemctl runs systemctl. Variables so
// tests never touch the host's systemd.
var (
	unitDir   = "/etc/systemd/system"
	systemctl = func(args ...string) error { return exec.Command("systemctl", args...).Run() }
)

// reconcileAdminUnits installs the helper's units on a foreign server under systemd and
// keeps them current, so the owner can update and restart it through the tunnel. Every
// way a new program arrives reaches this: the unit's privileged pre-start step (an
// update over SSH only swaps the program), "reconcile-unit" (update) and install. A
// hub needs no helper; there the units are removed. Best-effort, and it never blocks:
// it may run inside the start of the daemon.
func reconcileAdminUnits(role string) {
	if _, err := os.Stat(filepath.Join(unitDir, "hedioum.service")); err != nil {
		return // not installed under systemd (a container, a dev run)
	}
	pathUnit := filepath.Join(unitDir, serveradmin.PathUnit)
	service := filepath.Join(unitDir, serveradmin.ServiceUnit)
	wants := filepath.Join(unitDir, "paths.target.wants", serveradmin.PathUnit)
	if role != "foreign" {
		if _, err := os.Stat(pathUnit); err == nil {
			_ = systemctl("disable", "--now", "--no-block", serveradmin.PathUnit)
			_ = os.Remove(pathUnit)
			_ = os.Remove(service)
			daemonReload()
		}
		return
	}
	changed := false
	for p, text := range map[string]string{service: serveradmin.ServiceUnitText, pathUnit: serveradmin.PathUnitText} {
		if cur, err := os.ReadFile(p); err == nil && string(cur) == text {
			continue
		}
		if os.WriteFile(p, []byte(text), 0o644) != nil {
			return
		}
		changed = true
	}
	_, linked := os.Lstat(wants)
	if !changed && linked == nil {
		return
	}
	daemonReload()
	_ = systemctl("enable", serveradmin.PathUnit)
	_ = systemctl("restart", "--no-block", serveradmin.PathUnit)
}
