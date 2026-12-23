package egress

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/serveradmin"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

func askAdmin(t *testing.T, req users.AdminRequest) users.AdminReply {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	go handleAdminStream(b)
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tunproto.WriteJSON(a, req); err != nil {
		t.Fatal(err)
	}
	var r users.AdminReply
	if err := tunproto.ReadJSON(a, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// The server ops ride the admin stream beside the users, even on a server that keeps no
// users, and a change is handed on only after the reply.
func TestServerOpsOnAdminStream(t *testing.T) {
	dir := t.TempDir()
	d := &serveradmin.Daemon{L: serveradmin.Layout{Dir: filepath.Join(dir, "admin"), Undo: filepath.Join(dir, "undo"), Units: dir, Bin: filepath.Join(dir, "bin")},
		Version: "0.13.1", Boot: "b", Role: "foreign", Now: time.Now, Helper: func() bool { return true }}
	serverAdminOnce.Do(func() {})
	old := serverAdmin
	serverAdmin = d
	defer func() { serverAdmin = old }()

	r := askAdmin(t, users.AdminRequest{Op: users.OpServer})
	if r.Error != "" || r.Server == nil || r.Server.Role != "foreign" || r.Server.Version != "0.13.1" || !r.Server.Restart {
		t.Fatalf("%+v", r)
	}
	r = askAdmin(t, users.AdminRequest{Op: users.OpServerRestart})
	if r.Error != "" || r.Server.Job == nil || r.Server.Job.State != users.JobQueued {
		t.Fatalf("%+v", r)
	}
	for end := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "admin", serveradmin.RequestFile)); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the request was not handed on")
		}
	}
	// The user ops answer as before.
	if r := askAdmin(t, users.AdminRequest{Op: "list"}); r.Error == "" {
		t.Fatalf("no users here: %+v", r)
	}
}
