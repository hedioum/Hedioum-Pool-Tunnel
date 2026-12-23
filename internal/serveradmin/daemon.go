package serveradmin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// Daemon answers the server ops inside the sandboxed daemon. It never changes the
// server itself: it hands a checked request to the helper.
type Daemon struct {
	L       Layout
	Version string // the release that runs, without "v"
	Boot    string // new at every start
	Role    string // what this server is: "foreign"
	ID      string // a stable name of this server (ServerID)
	// CanVerify: this program carries the release key, so its helper can check a
	// release's signature. Without it only restarts work through the tunnel.
	CanVerify bool
	Now       func() time.Time
	// Helper reports whether the helper is installed and this daemon runs under systemd.
	Helper func() bool

	mu      sync.Mutex
	pending bool // a request waits for its reply to go out
}

// NewDaemon is the daemon side for this process.
func NewDaemon(l Layout, version string) *Daemon {
	d := &Daemon{L: l, Version: strings.TrimPrefix(version, "v"), Boot: newID(), Role: "foreign", CanVerify: update.PublicKey != "", Now: time.Now}
	d.Helper = d.helperInstalled
	return d
}

// ServerID is a stable, public name of the server whose owner key is key: the same for
// every app of the owner, and nothing that helps to guess the key.
func ServerID(key string) string {
	h := sha256.Sum256([]byte("hedioum server id\x00" + key))
	return hex.EncodeToString(h[:8])
}

// helperInstalled: Linux, started by systemd, the path unit installed and enabled, and
// the request folder writable.
func (d *Daemon) helperInstalled() bool {
	if runtime.GOOS != "linux" || os.Getenv("INVOCATION_ID") == "" {
		return false
	}
	for _, p := range []string{filepath.Join(d.L.Units, PathUnit), filepath.Join(d.L.Units, ServiceUnit), filepath.Join(d.L.Units, pathWants, PathUnit)} {
		if _, err := os.Stat(p); err != nil {
			return false
		}
	}
	return os.MkdirAll(d.L.Dir, 0o700) == nil
}

func (d *Daemon) info(now time.Time) users.ServerInfo {
	helper := d.Helper()
	return users.ServerInfo{
		Role: d.Role, ID: d.ID, Target: users.TargetSelf,
		Version: d.Version, Boot: d.Boot,
		Restart: helper, Update: helper && d.CanVerify,
		Job: d.L.effective(d.L.readJob(), now),
	}
}

// Do answers one server op. A change also returns commit, to call once the reply is on
// its way (true) or could not be sent (false): the request file appears only then, so
// the app hears "accepted" before the daemon goes down.
func (d *Daemon) Do(req users.AdminRequest) (users.AdminReply, func(sent bool)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.Now()
	d.dropStale(now)
	info := d.info(now)
	refuse := func(code, msg string) (users.AdminReply, func(bool)) {
		return users.AdminReply{Code: code, Error: msg, Server: &info}, nil
	}
	if req.Target != "" && req.Target != users.TargetSelf {
		// Room for a relay that passes ops on; nobody does yet, and a server never acts
		// on itself for an op meant for another.
		return refuse(users.ServerCodeUnsupported, "this server cannot pass the request on to "+req.Target)
	}
	r := Request{ID: newID(), Time: now}
	switch req.Op {
	case users.OpServer:
		return users.AdminReply{Server: &info}, nil
	case users.OpServerRestart:
		if !info.Restart {
			return refuse(users.ServerCodeUnsupported, "this server cannot restart through the tunnel; use SSH")
		}
		r.Action = ActRestart
	case users.OpServerUpdate:
		if !info.Update {
			return refuse(users.ServerCodeUnsupported, "this server cannot update through the tunnel; use SSH")
		}
		r.Action, r.Version = ActUpdate, req.Version
	case users.OpServerConfirm:
		j := info.Job
		if j == nil || j.Action != ActUpdate || j.State != users.JobInstalled {
			return refuse(users.ServerCodeBadRequest, "no update waits for a confirmation")
		}
		if _, err := os.Stat(d.L.path(RequestFile)); err == nil {
			return refuse(users.ServerCodeBusy, "another change was just asked for")
		}
		r.ID, r.Action = j.ID, ActConfirm
	default:
		return refuse(users.ServerCodeBadRequest, "unknown request")
	}
	if err := r.Validate(d.Version, now); err != nil {
		switch {
		case errors.Is(err, errNotNewer):
			return refuse(users.ServerCodeNotNewer, err.Error())
		default:
			return refuse(users.ServerCodeBadRequest, err.Error())
		}
	}
	if d.pending {
		return refuse(users.ServerCodeBusy, "another change was just asked for")
	}
	if r.Action != ActConfirm {
		if why := d.L.busy(info.Job, now); why != "" {
			return refuse(users.ServerCodeBusy, why)
		}
	}
	b, _ := json.Marshal(r)
	part := d.L.path(RequestFile + ".part")
	if err := os.MkdirAll(d.L.Dir, 0o700); err != nil {
		return refuse(users.ServerCodeUnsupported, "cannot write the request")
	}
	if err := os.WriteFile(part, b, 0o600); err != nil {
		return refuse(users.ServerCodeUnsupported, "cannot write the request")
	}
	if r.Action == ActConfirm {
		c := *info.Job
		info.Job = &c
	} else {
		info.Job = &users.ServerJob{ID: r.ID, Action: r.Action, Version: r.Version, State: users.JobQueued, Time: now}
	}
	d.pending = true
	return users.AdminReply{Server: &info}, func(sent bool) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.pending = false
		if !sent {
			_ = os.Remove(part)
			return
		}
		if err := os.Rename(part, d.L.path(RequestFile)); err != nil {
			slog.Warn("server change: cannot hand the request on", "err", err)
			_ = os.Remove(part)
			return
		}
		slog.Info("the owner asked for a server change", "action", r.Action, "version", r.Version, "id", r.ID)
	}
}

// dropStale removes a request the helper never took (it is not installed or not
// running) and records that it failed; the owner may then ask again or use SSH.
func (d *Daemon) dropStale(now time.Time) {
	p := d.L.path(RequestFile)
	b, err := readSmall(p)
	if err != nil {
		return
	}
	var r Request
	_ = json.Unmarshal(b, &r)
	if !r.Time.IsZero() && now.Sub(r.Time) < time.Minute {
		return
	}
	if os.Remove(p) != nil { // the helper took it meanwhile
		return
	}
	if r.Action == ActConfirm || !idRE.MatchString(r.ID) {
		return
	}
	_ = d.L.writeJob(users.ServerJob{ID: r.ID, Action: r.Action, Version: r.Version, State: users.JobFailed,
		Error: "the server's helper did not take the request", Time: r.Time})
}
