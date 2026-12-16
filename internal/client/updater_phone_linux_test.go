package client

import (
	"os"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

func TestUpdaterPhone(t *testing.T) {
	r := newReleases(t)
	setVersion(t, "1.0.0")
	state, dir := t.TempDir(), t.TempDir()
	plat := phoneUpdates(dir)
	plat.key = update.AndroidARM64
	u := testUpdater(t, r, state, plat)
	r.publish("1.0.1", update.AndroidARM64, []byte("apk"))
	if st := wait(t, u, jobInstall); st.State != UpdateReady || st.Version != "1.0.1" {
		t.Fatalf("%+v", st)
	}
	if b, _ := os.ReadFile(UpdateFile(dir)); string(b) != "apk" {
		t.Fatal("no file for the installer")
	}
	// Still waiting after a restart of the app; a check does not lose it.
	u = testUpdater(t, r, state, plat)
	if st := wait(t, u, jobCheck); st.State != UpdateReady {
		t.Fatalf("%+v", st)
	}
	// A file changed meanwhile is dropped.
	os.WriteFile(UpdateFile(dir), []byte("evil"), 0o600)
	u = testUpdater(t, r, state, plat)
	if st := u.status(); st.State != "" {
		t.Fatalf("%+v", st)
	}
	if _, err := os.Stat(UpdateFile(dir)); err == nil {
		t.Fatal("a changed file was kept")
	}
	// Installed by the user: the file goes.
	wait(t, u, jobInstall)
	setVersion(t, "1.0.1")
	u = testUpdater(t, r, state, plat)
	if _, err := os.Stat(UpdateFile(dir)); err == nil || u.status().State != "" {
		t.Fatal("the installed file was kept")
	}
}
