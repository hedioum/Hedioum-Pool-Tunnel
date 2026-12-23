package serveradmin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// world is a server in a folder: no systemd, no network, nothing outside t.TempDir.
type world struct {
	t       *testing.T
	l       Layout
	now     time.Time
	runs    []string
	healthy bool
	fail    map[string]error // a run's first word(s) -> its error
	order   []string         // what happened, in order
}

func newWorld(t *testing.T) *world {
	root := t.TempDir()
	w := &world{t: t, now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC), healthy: true, fail: map[string]error{},
		l: Layout{Dir: filepath.Join(root, "state", "admin"), Undo: filepath.Join(root, "run", "hedioum-undo"),
			Units: filepath.Join(root, "units"), Bin: filepath.Join(root, "bin", "hedioum-tunnel"), Undone: filepath.Join(root, "run", "hedioum-undone"),
			Keep: filepath.Join(root, "lib", "hedioum-undo")}}
	for _, d := range []string{filepath.Dir(w.l.Undo), w.l.Units, filepath.Dir(w.l.Bin), filepath.Dir(w.l.Keep)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.write(w.l.Bin, "old program")
	w.write(filepath.Join(w.l.Units, "hedioum.service"), "old unit")
	return w
}

func (w *world) write(p, s string) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) daemon(version string) *Daemon {
	return &Daemon{L: w.l, Version: version, Boot: "boot1", Role: "foreign", CanVerify: true,
		Now: func() time.Time { return w.now }, Helper: func() bool { return true }}
}

func (w *world) helper(version string) *Helper {
	return &Helper{
		L: w.l, Version: version, Now: func() time.Time { return w.now },
		Sleep: func(time.Duration) { w.order = append(w.order, "sleep") },
		Run: func(name string, args ...string) error {
			line := strings.Join(append([]string{filepath.Base(name)}, args...), " ")
			w.runs = append(w.runs, line)
			w.order = append(w.order, line)
			for k, err := range w.fail {
				if strings.HasPrefix(line, k) {
					return err
				}
			}
			if line == "systemctl is-active -q hedioum-undo.service" {
				return errors.New("inactive")
			}
			return nil
		},
		Listening: func() []string { return []string{"0.0.0.0:443"} },
		Healthy:   func([]string) bool { w.order = append(w.order, "health"); return w.healthy },
		Fetch: func(_ context.Context, version, dir string) (string, error) {
			p := filepath.Join(dir, "hedioum-tunnel")
			return p, os.WriteFile(p, []byte("program "+version), 0o600)
		},
		Check: func(context.Context, string, string) error { return nil },
	}
}

// ask sends op to the daemon and delivers the reply.
func (w *world) ask(d *Daemon, req users.AdminRequest) users.AdminReply {
	r, commit := d.Do(req)
	w.order = append(w.order, "reply")
	if commit != nil {
		commit(true)
	}
	return r
}

func (w *world) job() *users.ServerJob { return w.l.effective(w.l.readJob(), w.now) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestValidate(t *testing.T) {
	now := time.Now()
	ok := Request{ID: "0123456789abcdef", Time: now}
	cases := []struct {
		r    Request
		good bool
	}{
		{withAct(ok, ActRestart, ""), true},
		{withAct(ok, ActConfirm, ""), true},
		{withAct(ok, ActUpdate, "0.14.0"), true},
		{withAct(ok, ActUpdate, "0.13.1"), false},              // the one that runs
		{withAct(ok, ActUpdate, "0.12.0"), false},              // no going back
		{withAct(ok, ActUpdate, "v0.14.0"), false},             // not a plain version
		{withAct(ok, ActUpdate, "0.14.0/../../x"), false},      // no paths
		{withAct(ok, ActUpdate, "https://evil/0.14.0"), false}, // no URLs
		{withAct(ok, ActUpdate, "0.14.0; reboot"), false},      // no shell
		{withAct(ok, ActRestart, "0.14.0"), false},
		{withAct(ok, "reboot", ""), false},
		{withAct(ok, "", ""), false},
		{Request{ID: "x", Action: ActRestart, Time: now}, false},
		{Request{ID: ok.ID, Action: ActRestart, Time: now.Add(-3 * time.Minute)}, false},
		{Request{ID: ok.ID, Action: ActRestart}, false},
	}
	for i, c := range cases {
		if err := c.r.Validate("0.13.1", now); (err == nil) != c.good {
			t.Errorf("%d %+v: %v", i, c.r, err)
		}
	}
}

func withAct(r Request, a, v string) Request { r.Action, r.Version = a, v; return r }

func TestUnsupportedServer(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	d.Helper = func() bool { return false }
	for _, op := range []string{users.OpServerRestart, users.OpServerUpdate} {
		r := w.ask(d, users.AdminRequest{Op: op, Version: "0.14.0"})
		if r.Code != users.ServerCodeUnsupported || exists(w.l.path(RequestFile)) {
			t.Fatalf("%s: %+v", op, r)
		}
	}
	info := w.ask(d, users.AdminRequest{Op: users.OpServer}).Server
	if info == nil || info.Restart || info.Update || info.Version != "0.13.1" || info.Role != "foreign" || info.Target != users.TargetSelf {
		t.Fatalf("%+v", info)
	}
	// A program without the release key restarts, but does not update.
	d = w.daemon("0.13.1")
	d.CanVerify = false
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"}); r.Code != users.ServerCodeUnsupported {
		t.Fatalf("%+v", r)
	}
	if r := w.ask(d, users.AdminRequest{Op: users.OpServer}); !r.Server.Restart || r.Server.Update {
		t.Fatalf("%+v", r.Server)
	}
}

func TestOtherTargetRefused(t *testing.T) {
	w := newWorld(t)
	r := w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerRestart, Target: "foreign"})
	if r.Code != users.ServerCodeUnsupported || exists(w.l.path(RequestFile)) {
		t.Fatalf("%+v", r)
	}
	if r := w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerRestart, Target: users.TargetSelf}); r.Code != "" {
		t.Fatalf("%+v", r)
	}
}

func TestBadUpdateRequests(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	for v, code := range map[string]string{"0.13.1": users.ServerCodeNotNewer, "0.13.0": users.ServerCodeNotNewer,
		"": users.ServerCodeBadRequest, "../0.14.0": users.ServerCodeBadRequest, "latest": users.ServerCodeBadRequest} {
		if r := w.ask(d, users.AdminRequest{Op: users.OpServerUpdate, Version: v}); r.Code != code {
			t.Errorf("%q: %+v", v, r)
		}
	}
	if exists(w.l.path(RequestFile)) {
		t.Fatal("a refused request was handed on")
	}
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerConfirm}); r.Code != users.ServerCodeBadRequest {
		t.Fatalf("confirm without an update: %+v", r)
	}
	if r := w.ask(d, users.AdminRequest{Op: "server_reboot"}); r.Code != users.ServerCodeBadRequest {
		t.Fatalf("%+v", r)
	}
}

// The request appears only once the reply is sent; one that could not be sent is dropped.
func TestReplyBeforeRequest(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	r, commit := d.Do(users.AdminRequest{Op: users.OpServerRestart})
	if r.Server == nil || r.Server.Job == nil || r.Server.Job.State != users.JobQueued || commit == nil {
		t.Fatalf("%+v", r)
	}
	if exists(w.l.path(RequestFile)) {
		t.Fatal("the helper could start before the reply")
	}
	commit(false)
	if exists(w.l.path(RequestFile)) || exists(w.l.path(RequestFile+".part")) {
		t.Fatal("a request whose reply was lost was handed on")
	}
	r, commit = d.Do(users.AdminRequest{Op: users.OpServerRestart})
	commit(true)
	if !exists(w.l.path(RequestFile)) {
		t.Fatalf("not handed on: %+v", r)
	}
}

func TestRestart(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	w.ask(d, users.AdminRequest{Op: users.OpServerRestart})
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerRestart}); r.Code != users.ServerCodeBusy {
		t.Fatalf("a second request while one waits: %+v", r)
	}
	if err := w.helper("0.13.1").Serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(w.l.path(RequestFile)) {
		t.Fatal("the request is still there: the path unit would start the helper again")
	}
	want := []string{"reply", "reply", "sleep", "systemctl reset-failed hedioum.service", "systemctl restart hedioum.service", "health"}
	if !slices.Equal(w.order, want) {
		t.Fatalf("order %q, want %q", w.order, want)
	}
	if j := w.job(); j == nil || j.State != users.JobDone || j.Action != ActRestart {
		t.Fatalf("%+v", j)
	}
	// Rate limit: not again right away, but after the pause.
	w.now = w.now.Add(time.Minute)
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerRestart}); r.Code != users.ServerCodeBusy {
		t.Fatalf("restart a minute later: %+v", r)
	}
	w.now = w.now.Add(Pause)
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerRestart}); r.Code != "" {
		t.Fatalf("after the pause: %+v", r)
	}
	if err := w.helper("0.13.1").Serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The helper refuses a second request of its own accord too (another daemon, say).
	w.now = w.now.Add(time.Second)
	w.write(w.l.path(RequestFile), `{"id":"00000000000000aa","action":"restart","time":"`+w.now.Format(time.RFC3339Nano)+`"}`)
	w.order = nil
	_ = w.helper("0.13.1").Serve(context.Background())
	if slices.Contains(w.order, "systemctl restart hedioum.service") {
		t.Fatal("the helper restarted twice within the pause")
	}
}

func TestHelperIgnoresBadRequests(t *testing.T) {
	w := newWorld(t)
	for _, body := range []string{
		`{"id":"0123456789abcdef","action":"update","version":"0.14.0; rm -rf /","time":"` + w.now.Format(time.RFC3339Nano) + `"}`,
		`{"id":"0123456789abcdef","action":"restart","time":"2020-01-01T00:00:00Z"}`, // left from before a reboot
		`not json`,
	} {
		w.write(w.l.path(RequestFile), body)
		_ = w.helper("0.13.1").Serve(context.Background())
		if len(w.runs) != 0 || exists(w.l.path(RequestFile)) {
			t.Fatalf("%s: ran %q", body, w.runs)
		}
	}
	if err := w.helper("0.13.1").Serve(context.Background()); err != nil {
		t.Fatal("no request is no error:", err)
	}
}

func TestStaleRequest(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	w.ask(d, users.AdminRequest{Op: users.OpServerRestart})
	w.now = w.now.Add(90 * time.Second) // no helper took it
	r := w.ask(d, users.AdminRequest{Op: users.OpServer})
	if exists(w.l.path(RequestFile)) || r.Server.Job == nil || r.Server.Job.State != users.JobFailed {
		t.Fatalf("%+v", r.Server.Job)
	}
}

func TestUpdateConfirmed(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"}); r.Code != "" {
		t.Fatalf("%+v", r)
	}
	if err := w.helper("0.13.1").Serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(w.l.Bin); string(b) != "program 0.14.0" {
		t.Fatalf("installed %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(w.l.Undo, "hedioum-tunnel")); string(b) != "old program" {
		t.Fatalf("kept %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(w.l.Undo, "hedioum.service")); string(b) != "old unit" {
		t.Fatalf("kept unit %q", b)
	}
	if !exists(filepath.Join(w.l.Undo, "restarted")) {
		t.Fatal("no restarted mark")
	}
	i := slices.IndexFunc(w.order, func(s string) bool { return strings.HasPrefix(s, "systemd-run --unit=hedioum-undo --on-active=180") })
	j := slices.Index(w.order, "systemctl restart hedioum.service")
	if i < 0 || j < i || !slices.Contains(w.order[i:j], "sleep") {
		t.Fatalf("the undo timer must be armed, and the reply given time, before the restart: %q", w.order)
	}
	if jb := w.job(); jb.State != users.JobInstalled || jb.Version != "0.14.0" {
		t.Fatalf("%+v", jb)
	}
	// SSH update and a second change both wait.
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerRestart}); r.Code != users.ServerCodeBusy {
		t.Fatalf("%+v", r)
	}

	// The app reaches the new daemon and confirms.
	nd := w.daemon("0.14.0")
	w.now = w.now.Add(20 * time.Second)
	if r := w.ask(nd, users.AdminRequest{Op: users.OpServerConfirm}); r.Code != "" {
		t.Fatalf("%+v", r)
	}
	if err := w.helper("0.14.0").Serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(w.l.Undo) || !slices.Contains(w.runs, "systemctl stop hedioum-undo.timer") {
		t.Fatalf("not kept: %q", w.runs)
	}
	if jb := w.job(); jb.State != users.JobDone {
		t.Fatalf("%+v", jb)
	}
}

func TestUpdateNotConfirmedIsUndone(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	w.ask(d, users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
	_ = w.helper("0.13.1").Serve(context.Background())
	id := w.job().ID
	// The timer fires: what undo.sh leaves behind.
	w.write(w.l.Undone, id+"\n")
	_ = os.RemoveAll(w.l.Undo)
	if jb := w.job(); jb.State != users.JobReverted {
		t.Fatalf("%+v", jb)
	}
	// A confirmation that comes too late changes nothing.
	if r := w.ask(d, users.AdminRequest{Op: users.OpServerConfirm}); r.Code != users.ServerCodeBadRequest {
		t.Fatalf("%+v", r)
	}
}

func TestUpdateThatDoesNotStartIsUndoneAtOnce(t *testing.T) {
	w := newWorld(t)
	w.healthy = false
	w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
	_ = w.helper("0.13.1").Serve(context.Background())
	if !slices.Contains(w.runs, "sh "+filepath.Join(w.l.Undo, "undo.sh")) {
		t.Fatalf("not undone: %q", w.runs)
	}
	if jb := w.job(); jb.State != users.JobReverted {
		t.Fatalf("%+v", jb)
	}
}

func TestUpdateFailuresChangeNothing(t *testing.T) {
	for name, set := range map[string]func(*world, *Helper){
		"download": func(_ *world, h *Helper) {
			h.Fetch = func(context.Context, string, string) (string, error) { return "", errors.New("bad signature") }
		},
		"check": func(_ *world, h *Helper) {
			h.Check = func(context.Context, string, string) error { return errors.New("exec format error") }
		},
		"timer": func(w *world, _ *Helper) { w.fail["systemd-run"] = errors.New("no systemd") },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
			h := w.helper("0.13.1")
			set(w, h)
			_ = h.Serve(context.Background())
			if b, _ := os.ReadFile(w.l.Bin); string(b) != "old program" {
				t.Fatalf("program changed: %q", b)
			}
			if slices.Contains(w.runs, "systemctl restart hedioum.service") || exists(w.l.Undo) {
				t.Fatalf("%q", w.runs)
			}
			if jb := w.job(); jb.State != users.JobFailed {
				t.Fatalf("%+v", jb)
			}
			if left, _ := filepath.Glob(filepath.Join(filepath.Dir(w.l.Bin), ".hedioum-update-*")); len(left) != 0 {
				t.Fatalf("left %v", left)
			}
		})
	}
}

// An update over SSH under way (its undo folder) stops an update through the tunnel.
func TestSSHChangePending(t *testing.T) {
	w := newWorld(t)
	if err := os.Mkdir(w.l.Undo, 0o700); err != nil {
		t.Fatal(err)
	}
	if r := w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"}); r.Code != users.ServerCodeBusy {
		t.Fatalf("%+v", r)
	}
}

func TestUndoScript(t *testing.T) {
	w := newWorld(t)
	s := w.helper("0.13.1").undoScript("0123456789abcdef")
	for _, want := range []string{"cd '" + w.l.Undo + "' || exit 1", "mv -f '" + w.l.Bin + ".undo' '" + w.l.Bin + "' || exit 1",
		"0123456789abcdef >'" + w.l.Undone + "'", "systemctl restart hedioum.service"} {
		if !strings.Contains(s, want) {
			t.Errorf("undo.sh lacks %q:\n%s", want, s)
		}
	}
	// The program is back before anything is reported or restarted.
	if strings.Index(s, "mv -f") > strings.Index(s, w.l.Undone) {
		t.Error("marked undone before the program is back")
	}
}

// Two requests at once: the second waits until the first is handed on.
func TestOneRequestAtATime(t *testing.T) {
	w := newWorld(t)
	d := w.daemon("0.13.1")
	_, first := d.Do(users.AdminRequest{Op: users.OpServerRestart})
	if r, _ := d.Do(users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"}); r.Code != users.ServerCodeBusy {
		t.Fatalf("%+v", r)
	}
	first(true)
}

// A link the daemon planted is not followed by the root helper.
func TestHelperFollowsNoLinks(t *testing.T) {
	w := newWorld(t)
	secret := filepath.Join(t.TempDir(), "secret")
	w.write(secret, `{"id":"0123456789abcdef","action":"restart","time":"`+w.now.Format(time.RFC3339Nano)+`"}`)
	if err := os.MkdirAll(w.l.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, w.l.path(RequestFile)); err != nil {
		t.Fatal(err)
	}
	_ = w.helper("0.13.1").Serve(context.Background())
	if len(w.runs) != 0 {
		t.Fatalf("acted on a link: %q", w.runs)
	}
}

func TestServerID(t *testing.T) {
	a, b := ServerID("key-one"), ServerID("key-two")
	if a == b || len(a) != 16 || strings.Contains(a, "key") || ServerID("key-one") != a {
		t.Fatal(a, b)
	}
}

// A reboot (or crash) before the confirmation empties /run and its timer: the start step
// puts the kept program and unit back, from disk.
func TestRebootBeforeConfirmIsUndone(t *testing.T) {
	w := newWorld(t)
	w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
	_ = w.helper("0.13.1").Serve(context.Background())
	id := w.job().ID
	if b, _ := os.ReadFile(filepath.Join(w.l.Keep, "pending")); strings.TrimSpace(string(b)) != id {
		t.Fatalf("no pending mark on disk: %q", b)
	}
	// While the timer runs, the start step leaves the change alone.
	if RestoreAfterReboot(w.l, func() {}) {
		t.Fatal("restored while the undo timer runs")
	}
	w.write(filepath.Join(w.l.Units, "hedioum.service"), "new unit")
	_ = os.RemoveAll(w.l.Undo) // the reboot empties /run
	reloaded := false
	if !RestoreAfterReboot(w.l, func() { reloaded = true }) {
		t.Fatal("not restored")
	}
	if b, _ := os.ReadFile(w.l.Bin); string(b) != "old program" {
		t.Fatalf("program %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(w.l.Units, "hedioum.service")); string(b) != "old unit" || !reloaded {
		t.Fatalf("unit %q, reloaded %v", b, reloaded)
	}
	if exists(w.l.Keep) {
		t.Fatal("kept copy left behind")
	}
	if jb := w.job(); jb.State != users.JobReverted {
		t.Fatalf("%+v", jb)
	}
	if RestoreAfterReboot(w.l, func() {}) {
		t.Fatal("restored twice")
	}
}

func TestConfirmDropsTheKeptCopy(t *testing.T) {
	w := newWorld(t)
	w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
	_ = w.helper("0.13.1").Serve(context.Background())
	w.now = w.now.Add(20 * time.Second)
	w.ask(w.daemon("0.14.0"), users.AdminRequest{Op: users.OpServerConfirm})
	if err := w.helper("0.14.0").Serve(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(w.l.Keep) || exists(w.l.Undo) {
		t.Fatal("a confirmed update still could be undone")
	}
	_ = os.RemoveAll(filepath.Dir(w.l.Undo))
	if RestoreAfterReboot(w.l, func() {}) {
		t.Fatal("a confirmed update was undone")
	}
}

// A link in place of the request folder is removed (the path unit would start the
// helper forever) and never written through.
func TestHelperRemovesALinkedFolder(t *testing.T) {
	w := newWorld(t)
	elsewhere := t.TempDir()
	w.write(filepath.Join(elsewhere, RequestFile), `{"id":"0123456789abcdef","action":"restart","time":"`+w.now.Format(time.RFC3339Nano)+`"}`)
	_ = os.MkdirAll(filepath.Dir(w.l.Dir), 0o755)
	if err := os.Symlink(elsewhere, w.l.Dir); err != nil {
		t.Fatal(err)
	}
	_ = w.helper("0.13.1").Serve(context.Background())
	if len(w.runs) != 0 {
		t.Fatalf("acted through a link: %q", w.runs)
	}
	if _, err := os.Lstat(w.l.Dir); !os.IsNotExist(err) {
		t.Fatal("the link stays")
	}
	if !exists(filepath.Join(elsewhere, RequestFile)) || exists(filepath.Join(elsewhere, JobFile)) {
		t.Fatal("wrote through the link")
	}
}

func TestHelperCleansLeftovers(t *testing.T) {
	w := newWorld(t)
	left := filepath.Join(filepath.Dir(w.l.Bin), ".hedioum-update-123")
	w.write(filepath.Join(left, "hedioum-tunnel"), "half")
	_ = w.helper("0.13.1").Serve(context.Background())
	if exists(left) {
		t.Fatal("leftover download stays")
	}
}

func TestDownloadHasALimit(t *testing.T) {
	w := newWorld(t)
	w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
	h := w.helper("0.13.1")
	var left time.Duration
	h.Fetch = func(ctx context.Context, _, _ string) (string, error) {
		if dl, ok := ctx.Deadline(); ok {
			left = time.Until(dl)
		}
		return "", errors.New("stop")
	}
	_ = h.Serve(context.Background())
	if left <= 0 || left > fetchLimit || fetchLimit >= 15*time.Minute {
		t.Fatalf("download limit %v", left)
	}
}

// A request refused while a change is under way keeps that change's record.
func TestRefusalKeepsTheRunningJob(t *testing.T) {
	w := newWorld(t)
	w.ask(w.daemon("0.13.1"), users.AdminRequest{Op: users.OpServerUpdate, Version: "0.14.0"})
	_ = w.helper("0.13.1").Serve(context.Background())
	before := w.job()
	// A request the daemon would not write, written anyway.
	w.write(w.l.path(RequestFile), `{"id":"00000000000000ff","action":"restart","time":"`+w.now.Format(time.RFC3339Nano)+`"}`)
	_ = w.helper("0.14.0").Serve(context.Background())
	if jb := w.job(); jb.ID != before.ID || jb.State != users.JobInstalled {
		t.Fatalf("%+v", jb)
	}
}
