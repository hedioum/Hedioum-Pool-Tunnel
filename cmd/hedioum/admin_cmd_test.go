package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/serveradmin"
)

// TestMain keeps every test away from the host's systemd and its unit folder.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hedioum-units-")
	if err != nil {
		panic(err)
	}
	unitDir = dir
	systemctl = func(...string) error { return nil }
	daemonReload = func() {}
	adminLayout = serveradmin.Layout{Dir: filepath.Join(dir, "admin"), Undo: filepath.Join(dir, "undo"),
		Undone: filepath.Join(dir, "undone"), Units: dir, Bin: filepath.Join(dir, "bin"), Keep: filepath.Join(dir, "keep")}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func fakeSystemd(t *testing.T) (dir string, calls *[]string) {
	dir = t.TempDir()
	var c []string
	oldDir, oldCtl, oldReload := unitDir, systemctl, daemonReload
	unitDir = dir
	systemctl = func(args ...string) error {
		c = append(c, strings.Join(args, " "))
		if args[0] == "enable" {
			_ = os.MkdirAll(filepath.Join(dir, "paths.target.wants"), 0o755)
			_ = os.Symlink(filepath.Join(dir, args[1]), filepath.Join(dir, "paths.target.wants", args[1]))
		}
		return nil
	}
	daemonReload = func() { c = append(c, "daemon-reload") }
	t.Cleanup(func() { unitDir, systemctl, daemonReload = oldDir, oldCtl, oldReload })
	return dir, &c
}

func TestAdminUnitsOnForeign(t *testing.T) {
	dir, calls := fakeSystemd(t)
	reconcileAdminUnits("foreign")
	if len(*calls) != 0 {
		t.Fatalf("installed without hedioum.service: %q", *calls)
	}
	if err := os.WriteFile(filepath.Join(dir, "hedioum.service"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	reconcileAdminUnits("foreign")
	for name, want := range map[string]string{serveradmin.PathUnit: serveradmin.PathUnitText, serveradmin.ServiceUnit: serveradmin.ServiceUnitText} {
		if b, _ := os.ReadFile(filepath.Join(dir, name)); string(b) != want {
			t.Fatalf("%s: %q", name, b)
		}
	}
	if !slices.Contains(*calls, "enable "+serveradmin.PathUnit) || !slices.Contains(*calls, "restart --no-block "+serveradmin.PathUnit) {
		t.Fatalf("%q", *calls)
	}
	// Current and enabled: nothing to do (it runs at every start of the daemon).
	*calls = nil
	reconcileAdminUnits("foreign")
	if len(*calls) != 0 {
		t.Fatalf("%q", *calls)
	}
	// A hub needs no helper.
	reconcileAdminUnits("iran")
	if _, err := os.Stat(filepath.Join(dir, serveradmin.PathUnit)); err == nil {
		t.Fatal("left on a hub")
	}
	if !slices.Contains(*calls, "disable --now --no-block "+serveradmin.PathUnit) {
		t.Fatalf("%q", *calls)
	}
}

// The helper acts only on the request file; its unit must start the fixed program.
func TestAdminUnitsText(t *testing.T) {
	if !strings.Contains(serveradmin.ServiceUnitText, "ExecStart=/usr/local/bin/hedioum-tunnel admin-helper\n") ||
		!strings.Contains(serveradmin.PathUnitText, "PathExists="+filepath.Join(serveradmin.Default.Dir, serveradmin.RequestFile)+"\n") {
		t.Fatal("unit text")
	}
	if !strings.Contains(systemdUnit, "StateDirectory=hedioum") || filepath.Dir(serveradmin.Default.Dir) != "/var/lib/hedioum" {
		t.Fatal("the request folder must be inside the daemon's state directory, the one place it writes")
	}
}
