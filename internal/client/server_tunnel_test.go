package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/serveradmin"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// fakeServer is a foreign server with the real daemon and helper sides of the server
// ops, on a folder; a restart starts a new daemon with whatever program is installed.
type fakeServer struct {
	mu      sync.Mutex
	t       *testing.T
	l       serveradmin.Layout
	d       *serveradmin.Daemon
	boots   int
	down    int  // questions that fail while it restarts
	healthy bool // the new program serves
	noHelp  bool // a server without the helper (or older): unsupported
	// fetchErr: the release the helper downloads does not check out (its manifest
	// unsigned, or signed for another version).
	fetchErr error
	pending  []func()
}

func newFakeServer(t *testing.T, version string) *fakeServer {
	root := t.TempDir()
	f := &fakeServer{t: t, healthy: true, l: serveradmin.Layout{Dir: filepath.Join(root, "admin"), Undo: filepath.Join(root, "undo"), Undone: filepath.Join(root, "undone"),
		Units: root, Bin: filepath.Join(root, "bin", "hedioum-tunnel"), Keep: filepath.Join(root, "keep")}}
	_ = os.MkdirAll(filepath.Dir(f.l.Bin), 0o755)
	_ = os.WriteFile(f.l.Bin, []byte(version), 0o755)
	f.start()
	return f
}

// start runs the program in Bin as the daemon.
func (f *fakeServer) start() {
	b, _ := os.ReadFile(f.l.Bin)
	f.boots++
	f.d = &serveradmin.Daemon{L: f.l, Version: string(b), Boot: string(rune('a' + f.boots)), Role: "foreign", CanVerify: true,
		Now: time.Now, Helper: func() bool { return !f.noHelp }}
	f.down = 2
}

func (f *fakeServer) helper() *serveradmin.Helper {
	b, _ := os.ReadFile(f.l.Bin)
	return &serveradmin.Helper{L: f.l, Version: string(b), Now: time.Now, Sleep: func(time.Duration) {},
		Run: func(name string, args ...string) error {
			line := filepath.Base(name) + " " + strings.Join(args, " ")
			switch {
			case line == "systemctl restart hedioum.service":
				f.start()
			case line == "systemctl is-active -q hedioum-undo.service":
				return errors.New("inactive")
			case strings.HasPrefix(line, "sh ") && strings.HasSuffix(line, "undo.sh"): // what undo.sh does
				kept, _ := os.ReadFile(filepath.Join(f.l.Undo, "hedioum-tunnel"))
				_ = os.WriteFile(f.l.Bin, kept, 0o755)
				f.start()
				_ = os.RemoveAll(f.l.Undo)
			}
			return nil
		},
		Listening: func() []string { return nil },
		Healthy:   func([]string) bool { return f.healthy },
		Fetch: func(_ context.Context, v, dir string) (string, error) {
			if f.fetchErr != nil {
				return "", f.fetchErr
			}
			p := filepath.Join(dir, "hedioum-tunnel")
			return p, os.WriteFile(p, []byte(v), 0o600)
		},
		Check: func(context.Context, string, string) error { return nil },
	}
}

func (f *fakeServer) ask(_ context.Context, _ string, req users.AdminRequest) (users.AdminReply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.pending { // the helper runs after the reply went out
		p()
	}
	f.pending = nil
	if f.boots > 1 && f.down > 0 {
		f.down--
		return users.AdminReply{}, errors.New("connection refused")
	}
	if f.noHelp && f.d.Version == "old" {
		return users.AdminReply{Error: "unknown request"}, coded(CodeTunnelUnsupported, errors.New("unknown request"))
	}
	r, commit := f.d.Do(req)
	if commit != nil {
		commit(true)
		f.pending = append(f.pending, func() { _ = f.helper().Serve(context.Background()) })
	}
	return r, nil
}

func useFakeServer(t *testing.T, f *fakeServer) {
	oldAsk, oldPoll, oldWait := askServerAdmin, tunnelPoll, tunnelWait
	askServerAdmin, tunnelPoll, tunnelWait = f.ask, time.Millisecond, 2*time.Second
	t.Cleanup(func() { askServerAdmin, tunnelPoll, tunnelWait = oldAsk, oldPoll, oldWait })
}

func steps(ev *[]string) func(SetupEvent) {
	return func(e SetupEvent) { *ev = append(*ev, e.Step) }
}

func TestTunnelRestart(t *testing.T) {
	f := newFakeServer(t, "0.13.2")
	useFakeServer(t, f)
	var st []string
	ev := TunnelServer(context.Background(), "token", TunnelRestart, steps(&st))
	if ev.Code != "" || !ev.Done || ev.Installed != "0.13.2" || f.boots != 2 {
		t.Fatalf("%+v boots=%d", ev, f.boots)
	}
	if strings.Join(st, ",") != "connect,restart,verify" {
		t.Fatalf("steps %q", st)
	}
	// Right away again: the server says it changed a moment ago.
	if ev := TunnelServer(context.Background(), "token", TunnelRestart, func(SetupEvent) {}); ev.Code != CodeServerBusy {
		t.Fatalf("%+v", ev)
	}
}

func TestTunnelUpdate(t *testing.T) {
	f := newFakeServer(t, "0.0.1")
	useFakeServer(t, f)
	var st []string
	ev := TunnelServer(context.Background(), "token", TunnelUpdate, steps(&st))
	want := targetServerVersion()
	if ev.Code != "" || ev.Installed != want || f.d.Version != want {
		t.Fatalf("%+v runs %s", ev, f.d.Version)
	}
	if _, err := os.Stat(f.l.Undo); err == nil {
		t.Fatal("not confirmed: the undo would take it back")
	}
	if strings.Join(st, ",") != "connect,download,verify" {
		t.Fatalf("steps %q", st)
	}
	// Up to date now: nothing more to do.
	if ev := TunnelServer(context.Background(), "token", TunnelUpdate, func(SetupEvent) {}); ev.Code != "" || ev.Installed != want {
		t.Fatalf("%+v", ev)
	}
}

func TestTunnelUpdateThatFailsIsReverted(t *testing.T) {
	f := newFakeServer(t, "0.0.1")
	f.healthy = false
	useFakeServer(t, f)
	ev := TunnelServer(context.Background(), "token", TunnelUpdate, func(SetupEvent) {})
	if ev.Code != CodeReverted || f.d.Version != "0.0.1" {
		t.Fatalf("%+v runs %s", ev, f.d.Version)
	}
}

// An update whose release does not check out on the server (its manifest unsigned, or
// signed for an older version than the one asked for) is refused there: the app says
// why, the server keeps its program, nothing restarts and no undo is armed. The checks
// themselves (the errors the helper's download returns here) are tested in
// update.TestSourceDownload.
func TestTunnelUpdateRefusedManifest(t *testing.T) {
	for name, err := range map[string]error{
		"unsigned": &update.Error{Code: update.CodeBadSignature, Err: errors.New("the manifest has no signature")},
		"older":    &update.Error{Code: update.CodeBadSignature, Err: errors.New(`the signature is for "0.0.1", the manifest for 0.0.2`)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t, "0.0.1")
			f.fetchErr = err
			useFakeServer(t, f)
			var st []string
			ev := TunnelServer(context.Background(), "token", TunnelUpdate, steps(&st))
			if !ev.Done || ev.Installed != "" || !strings.Contains(ev.Error, "did not do it") || !strings.Contains(ev.Error, err.Error()) {
				t.Fatalf("%+v", ev)
			}
			if b, _ := os.ReadFile(f.l.Bin); string(b) != "0.0.1" || f.d.Version != "0.0.1" || f.boots != 1 {
				t.Fatalf("program %q, runs %s, boots %d", b, f.d.Version, f.boots)
			}
			if _, err := os.Stat(f.l.Undo); err == nil {
				t.Fatal("an undo was armed for a refused release")
			}
			if strings.Join(st, ",") != "connect,download" {
				t.Fatalf("steps %q", st)
			}
		})
	}
}

func TestTunnelUnsupported(t *testing.T) {
	f := newFakeServer(t, "0.0.1")
	f.noHelp = true
	useFakeServer(t, f)
	for _, a := range []string{TunnelRestart, TunnelUpdate} {
		if ev := TunnelServer(context.Background(), "token", a, func(SetupEvent) {}); ev.Code != CodeTunnelUnsupported {
			t.Fatalf("%s: %+v", a, ev)
		}
	}
	// A v0.13 server: "unknown request".
	f.d.Version = "old"
	if ev := TunnelServer(context.Background(), "token", TunnelRestart, func(SetupEvent) {}); ev.Code != CodeTunnelUnsupported {
		t.Fatalf("%+v", ev)
	}
}

// An older server closes the stream, or answers "unknown request": both mean "use SSH".
func TestOldServerAnswers(t *testing.T) {
	for _, c := range []struct {
		r   users.AdminReply
		err error
	}{{users.AdminReply{}, ingress.ErrNoAnswer}, {users.AdminReply{Error: "unknown request"}, errors.New("unknown request")}} {
		got := ErrorCode(oldServerError(c.r, c.err))
		if got != CodeTunnelUnsupported {
			t.Fatalf("%+v: %s", c, got)
		}
	}
	if oldServerError(users.AdminReply{}, errors.New("timeout")) == nil || ErrorCode(oldServerError(users.AdminReply{}, errors.New("timeout"))) == CodeTunnelUnsupported {
		t.Fatal("a broken connection is not 'unsupported'")
	}
}

// The service runs the change in the background; its status follows it.
func TestServerJobInStatus(t *testing.T) {
	h, _ := newTestHelper(t)
	h.handle(Request{Cmd: "add", Token: testToken("203.0.113.1")})
	id := h.status().Servers[0].ID
	release := make(chan struct{})
	old := runServerJob
	runServerJob = func(_ context.Context, token, action string, emit func(SetupEvent)) SetupEvent {
		if token == "" || action != TunnelRestart {
			t.Errorf("%q %q", token, action)
		}
		emit(SetupEvent{Step: "restart"})
		<-release
		return SetupEvent{Done: true, Installed: "0.14.0"}
	}
	defer func() { runServerJob = old }()
	if r := h.handle(Request{Cmd: "server-tunnel", ID: id, Action: "reboot"}); r.OK {
		t.Fatal("unknown action accepted")
	}
	r := h.handle(Request{Cmd: "server-tunnel", ID: id, Action: TunnelRestart})
	if !r.OK || r.Status == nil || r.Status.ServerJob == nil || r.Status.ServerJob.Seq == 0 {
		t.Fatalf("the answer must name the change: %+v", r)
	}
	seq := r.Status.ServerJob.Seq
	if r := h.handle(Request{Cmd: "server-tunnel", ID: id, Action: TunnelRestart}); r.OK || r.Code != CodeServerBusy {
		t.Fatalf("a second one while the first runs: %+v", r)
	}
	close(release)
	for range 300 {
		if j := h.status().ServerJob; j != nil && j.Done {
			if j.Installed != "0.14.0" || j.ID != id || j.Action != TunnelRestart || j.Seq != seq {
				t.Fatalf("%+v", j)
			}
			// The next change is told apart from this one.
			if r := h.handle(Request{Cmd: "server-tunnel", ID: id, Action: TunnelRestart}); !r.OK || r.Status.ServerJob.Seq <= seq {
				t.Fatalf("%+v", r.Status.ServerJob)
			}
			for range 300 { // let it end before the test does
				if j := h.status().ServerJob; j.Done {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatal("the second job did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the job did not end")
}

// TestTunnelServerLive drives a real server (scripts/server-setup-e2e.sh):
// HEDIOUM_LIVE_ACTION is update or restart, HEDIOUM_LIVE_VERSION the release an update
// installs, HEDIOUM_LIVE_WANT the code expected ("" for success), and
// HEDIOUM_LIVE_NOCONFIRM leaves an update unconfirmed.
func TestTunnelServerLive(t *testing.T) {
	token, action := os.Getenv("HEDIOUM_LIVE_TOKEN"), os.Getenv("HEDIOUM_LIVE_ACTION")
	if token == "" || action == "" {
		t.Skip("needs HEDIOUM_LIVE_TOKEN and HEDIOUM_LIVE_ACTION")
	}
	if v := os.Getenv("HEDIOUM_LIVE_VERSION"); v != "" {
		oldV, oldKey := Version, update.PublicKey
		Version, update.PublicKey = v, "test" // the target is this app's own release
		defer func() { Version, update.PublicKey = oldV, oldKey }()
	}
	if os.Getenv("HEDIOUM_LIVE_NOCONFIRM") != "" {
		tunnelConfirm = false
		defer func() { tunnelConfirm = true }()
	}
	ev := TunnelServer(context.Background(), token, action, func(e SetupEvent) { t.Log("step", e.Step) })
	t.Logf("%+v", ev)
	if want := os.Getenv("HEDIOUM_LIVE_WANT"); ev.Code != want {
		t.Fatalf("code %q, want %q: %s", ev.Code, want, ev.Error)
	}
	if want := os.Getenv("HEDIOUM_LIVE_INSTALLED"); want != "" && ev.Installed != want {
		t.Fatalf("installed %q, want %q", ev.Installed, want)
	}
}

// A token that reaches the server through relays only never sends a change of the server
// through a relay: the app is told to manage it over the direct route.
func TestTunnelServerRelayOnly(t *testing.T) {
	old := askServerAdmin
	t.Cleanup(func() { askServerAdmin = old })
	askServerAdmin = func(context.Context, string, users.AdminRequest) (users.AdminReply, error) {
		t.Fatal("asked through a relay")
		return users.AdminReply{}, nil
	}
	tok := routedToken("198.51.100.1", relayRoute("a", "198.51.100.1"))
	if ev := TunnelServer(context.Background(), tok, TunnelRestart, func(SetupEvent) {}); ev.Code != CodeNoDirectRoute {
		t.Fatalf("%+v", ev)
	}
}
