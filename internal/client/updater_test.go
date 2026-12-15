package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// releases serves signed releases like GitHub, with a key made for the test.
type releases struct {
	t      *testing.T
	priv   ed25519.PrivateKey
	id     [8]byte
	mu     sync.Mutex
	latest string
	files  map[string]map[string][]byte // version: name: bytes
	signed map[string][2][]byte         // version: manifest, signature
	srv    *httptest.Server
}

func newReleases(t *testing.T) *releases {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &releases{t: t, priv: priv, files: map[string]map[string][]byte{}, signed: map[string][2][]byte{}}
	_, _ = rand.Read(r.id[:])
	old := update.PublicKey
	update.PublicKey = base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), r.id[:]...), priv.Public().(ed25519.PublicKey)...))
	t.Cleanup(func() { update.PublicKey = old })
	mux := http.NewServeMux()
	mux.HandleFunc("/latest/download/{file}", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		v := r.latest
		r.mu.Unlock()
		http.Redirect(w, req, "/download/v"+v+"/"+req.PathValue("file"), http.StatusFound)
	})
	mux.HandleFunc("/download/{tag}/{file}", func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		v := req.PathValue("tag")[1:]
		switch f := req.PathValue("file"); f {
		case update.ManifestName, update.SignatureName:
			s, ok := r.signed[v]
			if !ok {
				http.NotFound(w, req)
				return
			}
			if f == update.ManifestName {
				w.Write(s[0])
			} else {
				w.Write(s[1])
			}
		default:
			b, ok := r.files[v][f]
			if !ok {
				http.NotFound(w, req)
				return
			}
			w.Write(b)
		}
	})
	r.srv = httptest.NewServer(mux)
	t.Cleanup(r.srv.Close)
	return r
}

// publish signs a release with one file for platform key.
func (r *releases) publish(v, key string, file []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := "hedioum-" + v + ".pkg"
	sum := sha256.Sum256(file)
	m := update.Manifest{Version: v, Date: time.Now(), Assets: map[string]update.Asset{key: {Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(file))}}}
	body, _ := json.Marshal(m)
	sig := ed25519.Sign(r.priv, body)
	trusted := "hedioum " + v
	global := ed25519.Sign(r.priv, append(append([]byte{}, sig...), trusted...))
	sigFile := fmt.Sprintf("untrusted comment: test\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(append(append([]byte("Ed"), r.id[:]...), sig...)), trusted, base64.StdEncoding.EncodeToString(global))
	r.signed[v] = [2][]byte{body, []byte(sigFile)}
	r.files[v] = map[string][]byte{name: file}
	r.latest = v
}

func (r *releases) tamper(v string, file []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range r.files[v] {
		r.files[v][name] = file
	}
}

// fakeInstall records what the platform was asked to install.
type fakeInstall struct {
	mu    sync.Mutex
	files [][]byte
	err   error
}

func (f *fakeInstall) apply(_ context.Context, file string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files = append(f.files, b)
	return f.err
}

func (f *fakeInstall) got() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files
}

func setVersion(t *testing.T, v string) {
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

func testUpdater(t *testing.T, r *releases, state string, plat updatePlatform) *updater {
	u := newUpdater(state, plat)
	if u == nil {
		t.Fatal("no updater")
	}
	u.base = r.srv.URL + "/"
	u.client = func() (*http.Client, error) { return r.srv.Client(), nil }
	u.settings = DefaultSettings
	u.idle = func() bool { return true }
	return u
}

// wait runs a job as the app would and waits for it to end.
func wait(t *testing.T, u *updater, job string) UpdateStatus {
	t.Helper()
	if err := u.start(job); err != nil {
		t.Fatal(err)
	}
	for range 500 {
		u.mu.Lock()
		busy := u.busy
		u.mu.Unlock()
		if !busy {
			return u.status()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the job did not end")
	return UpdateStatus{}
}

func TestUpdaterOffWithoutKey(t *testing.T) {
	old := update.PublicKey
	update.PublicKey = ""
	defer func() { update.PublicKey = old }()
	if u := newUpdater(t.TempDir(), updatePlatform{key: "x", dir: t.TempDir(), apply: (&fakeInstall{}).apply}); u != nil {
		t.Fatal("an updater without a key")
	}
	var u *updater
	if st := u.status(); st.Enabled {
		t.Fatal("enabled")
	}
	if u.start(jobInstall) == nil {
		t.Fatal("a disabled updater started a job")
	}
	u.attempted()
	u.connected()
	u.run(context.Background())
}

func TestUpdaterDesktop(t *testing.T) {
	r := newReleases(t)
	setVersion(t, "1.0.0")
	state, dir := t.TempDir(), t.TempDir()
	fi := &fakeInstall{}
	plat := updatePlatform{key: "test", dir: dir, apply: fi.apply, keepOld: true, auto: true}
	u := testUpdater(t, r, state, plat)
	if st := u.status(); !st.Enabled || st.State != "" || st.Version != "" {
		t.Fatalf("fresh: %+v", st)
	}

	// Nothing newer, or something older: nothing to do.
	r.publish("1.0.0", "test", []byte("v1"))
	if st := wait(t, u, jobCheck); st.State != UpdateCurrent || st.Checked == 0 {
		t.Fatalf("same version: %+v", st)
	}
	r.publish("0.9.0", "test", []byte("v0.9"))
	if st := wait(t, u, jobInstall); st.State != UpdateCurrent || len(fi.got()) != 0 {
		t.Fatalf("older version: %+v", st)
	}

	// A newer release whose file was changed after signing is never installed.
	r.publish("1.1.0-beta.1", "test", []byte("v1.1b"))
	r.publish("1.1.0", "test", []byte("v1.1"))
	if st := wait(t, u, jobCheck); st.State != "" || st.Version != "1.1.0" {
		t.Fatalf("newer: %+v", st)
	}
	r.tamper("1.1.0", []byte("evil"))
	if st := wait(t, u, jobInstall); st.State != UpdateFailed || st.Code != update.CodeBadSignature || len(fi.got()) != 0 {
		t.Fatalf("tampered: %+v", st)
	}
	r.publish("1.1.0", "test", []byte("v1.1"))
	if st := wait(t, u, jobInstall); st.State != UpdateInstalling || st.Version != "1.1.0" {
		t.Fatalf("install: %+v", st)
	}
	if got := fi.got(); len(got) != 1 || string(got[0]) != "v1.1" {
		t.Fatalf("installed %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "old", "hedioum-1.0.0.pkg")); err != nil {
		t.Fatal("the running version was not kept")
	}

	// The installer restarted the service in the new version.
	setVersion(t, "1.1.0")
	u = testUpdater(t, r, state, plat)
	st := u.status()
	if st.State != "" || st.Rollback == nil || *st.Rollback != (UpdateRollback{From: "1.1.0", To: "1.0.0"}) || st.OfferRollback {
		t.Fatalf("after the update: %+v", st)
	}
	now := time.Now()
	u.now = func() time.Time { return now }
	u.attempted()
	now = now.Add(rollbackGrace - time.Second)
	if u.status().OfferRollback {
		t.Fatal("offered too early")
	}
	now = now.Add(2 * time.Second)
	if !u.status().OfferRollback {
		t.Fatal("not offered after the grace time")
	}
	// A rollback whose installer fails can be tried again.
	fi.mu.Lock()
	fi.err = fmt.Errorf("dpkg: locked")
	fi.mu.Unlock()
	if st := wait(t, u, jobRollback); st.State != UpdateFailed || st.Rollback == nil {
		t.Fatalf("failed rollback: %+v", st)
	}
	fi.mu.Lock()
	fi.err, fi.files = nil, fi.files[:1]
	fi.mu.Unlock()
	if st := wait(t, u, jobRollback); st.State != UpdateInstalling || st.Version != "1.0.0" {
		t.Fatalf("rollback: %+v", st)
	}
	if got := fi.got(); len(got) != 2 || string(got[1]) != "v1" {
		t.Fatalf("rolled back to %q", got)
	}

	// Back in the old version: no further rollback, and the bad one is not installed
	// by itself again.
	setVersion(t, "1.0.0")
	u = testUpdater(t, r, state, plat)
	if st := u.status(); st.Rollback != nil || st.State != "" {
		t.Fatalf("after the rollback: %+v", st)
	}
	if u.start(jobRollback) == nil {
		t.Fatal("a second rollback")
	}
	if m, _ := u.check(context.Background()); m == nil || m.Version != "1.1.0" {
		t.Fatal("check")
	}
	u.install(context.Background(), true)
	if len(fi.got()) != 2 {
		t.Fatal("installed the version rolled back from by itself")
	}
	if _, err := os.Stat(filepath.Join(dir, "old")); err == nil {
		t.Fatal("the kept package was not removed")
	}
}

func TestUpdaterInstallerFailed(t *testing.T) {
	r := newReleases(t)
	setVersion(t, "1.0.0")
	state, dir := t.TempDir(), t.TempDir()
	fi := &fakeInstall{}
	plat := updatePlatform{key: "test", dir: dir, apply: fi.apply, keepOld: true}
	u := testUpdater(t, r, state, plat)
	// The release of the running version has no manifest: no rollback, still an update.
	r.publish("2.0.0", "test", []byte("v2"))
	if st := wait(t, u, jobInstall); st.State != UpdateInstalling {
		t.Fatalf("%+v", st)
	}
	// The service came back in the old version.
	u = testUpdater(t, r, state, plat)
	if st := u.status(); st.State != UpdateFailed || st.Rollback != nil {
		t.Fatalf("%+v", st)
	}
	// And an installer that fails at once.
	fi.err = fmt.Errorf("dpkg: broken")
	if st := wait(t, u, jobInstall); st.State != UpdateFailed || st.Code != update.CodeFailed {
		t.Fatalf("%+v", st)
	}
	if u.start(jobRollback) == nil {
		t.Fatal("a rollback without a kept version")
	}
}

func TestUpdaterNoAsset(t *testing.T) {
	r := newReleases(t)
	setVersion(t, "1.0.0")
	u := testUpdater(t, r, t.TempDir(), updatePlatform{key: "test", dir: t.TempDir(), apply: (&fakeInstall{}).apply})
	r.publish("1.2.0", "other", []byte("x"))
	if st := wait(t, u, jobInstall); st.State != UpdateFailed || st.Code != update.CodeNoAsset || st.Version != "1.2.0" {
		t.Fatalf("%+v", st)
	}
	u.client = func() (*http.Client, error) { return nil, fmt.Errorf("waiting for the connection") }
	if st := wait(t, u, jobCheck); st.Code != update.CodeOffline {
		t.Fatalf("%+v", st)
	}
}

func TestIdleWatch(t *testing.T) {
	var w idleWatch
	if !w.idle(Status{Event: Event{State: StateDisconnected}}) {
		t.Fatal("disconnected is idle")
	}
	if w.idle(Status{Event: Event{State: StateDisconnected}, Locked: true}) {
		t.Fatal("under the lock")
	}
	if w.idle(Status{Event: Event{State: StateConnecting}}) {
		t.Fatal("connecting")
	}
	var rx uint64
	for i := range idleSamples {
		if w.idle(Status{Event: Event{State: StateConnected, Rx: rx}}) != (i == idleSamples-1) {
			t.Fatalf("sample %d", i)
		}
		rx += 10 << 10
	}
	rx += 50 << 20
	if w.idle(Status{Event: Event{State: StateConnected, Rx: rx}}) {
		t.Fatal("busy")
	}
}

func TestUpdateSettings(t *testing.T) {
	s := DefaultSettings()
	for _, v := range []string{"", UpdateDaily, UpdateWeekly, UpdateNever} {
		s.UpdateCheck = v
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	s.UpdateCheck = "hourly"
	if s.Validate() == nil {
		t.Fatal("hourly accepted")
	}
	if interval(Settings{}) != 24*time.Hour || interval(Settings{UpdateCheck: UpdateWeekly}) != 7*24*time.Hour || interval(Settings{UpdateCheck: UpdateNever}) != 0 {
		t.Fatal("interval")
	}
}
