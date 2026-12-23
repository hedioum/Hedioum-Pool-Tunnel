package serveradmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// Helper carries out one request, as root and outside the daemon's sandbox. Everything
// it does to the system goes through its function fields, so tests run it on a folder.
type Helper struct {
	L       Layout
	Version string // the release that runs, without "v"
	Now     func() time.Time
	Sleep   func(time.Duration)
	// Run runs a program (systemctl, systemd-run, sh, the new program).
	Run func(name string, args ...string) error
	// Listening is what serves now; Healthy waits until the restarted service is active
	// and serves all of want again, and says whether it did.
	Listening func() []string
	Healthy   func(want []string) bool
	// Fetch downloads the program of release version into dir, checked against the
	// release's signed manifest, and returns its path.
	Fetch func(ctx context.Context, version, dir string) (string, error)
	// Check runs the downloaded program and makes sure it is that release.
	Check func(ctx context.Context, path, version string) error
}

// Serve takes the waiting request, if any, and carries it out.
func (h *Helper) Serve(ctx context.Context) error {
	r, err := h.take()
	if err != nil || r == nil {
		return err
	}
	now := h.Now()
	last := h.L.effective(h.L.readJob(), now)
	if err := r.Validate(h.Version, now); err != nil {
		return h.refuse(r, last, err)
	}
	slog.Info("server change", "action", r.Action, "version", r.Version, "id", r.ID)
	switch r.Action {
	case ActConfirm:
		return h.confirm(r, last)
	case ActRestart, ActUpdate:
		if why := h.L.busy(last, now); why != "" {
			return h.refuse(r, last, errors.New(why))
		}
	}
	j := users.ServerJob{ID: r.ID, Action: r.Action, Version: r.Version, State: users.JobRunning, Time: r.Time}
	if err := h.L.writeJob(j); err != nil {
		return err
	}
	if r.Action == ActRestart {
		j.State, j.Error = h.restart()
	} else {
		j.State, j.Error = h.update(ctx, r)
	}
	slog.Info("server change ended", "action", r.Action, "state", j.State, "err", j.Error)
	return h.L.writeJob(j)
}

// take moves the request out of the way first: whatever happens next, it is not
// carried out twice (the path unit starts the helper again while the file exists).
func (h *Helper) take() (*Request, error) {
	// The folder and the request are the daemon's: no links, plain files only.
	if fi, err := os.Lstat(h.L.Dir); err != nil || !fi.IsDir() {
		return nil, nil
	}
	taken := h.L.path(takenFile)
	if err := os.Rename(h.L.path(RequestFile), taken); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var b []byte
	var err error
	if fi, lerr := os.Lstat(taken); lerr != nil || !fi.Mode().IsRegular() {
		err = errors.New("the request is not a plain file")
	} else {
		b, err = readSmall(taken)
	}
	_ = os.Remove(taken)
	if err != nil {
		return nil, err
	}
	var r Request
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("damaged request: %w", err)
	}
	return &r, nil
}

// refuse records a request that is not carried out. A confirmation that cannot be
// kept leaves the update waiting: its timer undoes it.
func (h *Helper) refuse(r *Request, last *users.ServerJob, err error) error {
	slog.Warn("server change refused", "action", r.Action, "err", err)
	if r.Action == ActConfirm || !idRE.MatchString(r.ID) {
		return nil
	}
	if last != nil && last.ID == r.ID {
		return nil
	}
	return h.L.writeJob(users.ServerJob{ID: r.ID, Action: r.Action, Version: r.Version, State: users.JobFailed, Error: err.Error(), Time: r.Time})
}

func (h *Helper) restart() (state, msg string) {
	want := h.Listening()
	h.Sleep(settle)
	_ = h.Run("systemctl", "reset-failed", "hedioum.service")
	_ = h.Run("systemctl", "restart", "hedioum.service")
	if !h.Healthy(want) {
		return users.JobFailed, "the service did not come back after the restart"
	}
	return users.JobDone, ""
}

// update installs release r.Version under the undo timer. The new program must start and
// serve every port that served before, or it is taken back at once; once it does, it
// still is taken back unless the owner's app confirms within ConfirmWindow.
func (h *Helper) update(ctx context.Context, r *Request) (state, msg string) {
	dir, err := os.MkdirTemp(filepath.Dir(h.L.Bin), ".hedioum-update-")
	if err != nil {
		return users.JobFailed, err.Error()
	}
	defer os.RemoveAll(dir)
	path, err := h.Fetch(ctx, r.Version, dir)
	if err != nil {
		return users.JobFailed, "download: " + err.Error()
	}
	if err := os.Chmod(path, 0o755); err != nil {
		return users.JobFailed, err.Error()
	}
	if err := h.Check(ctx, path, r.Version); err != nil {
		return users.JobFailed, "the downloaded program does not run here: " + err.Error()
	}
	want := h.Listening()
	if err := h.arm(r.ID); err != nil {
		return users.JobFailed, err.Error()
	}
	h.Sleep(settle)
	if err := os.Rename(path, h.L.Bin); err != nil {
		h.disarm()
		return users.JobFailed, "cannot install the program: " + err.Error()
	}
	// The new program writes its own units (hardening changes between releases).
	_ = h.Run(h.L.Bin, "reconcile-unit")
	_ = h.Run("systemctl", "reset-failed", "hedioum.service")
	_ = h.Run("systemctl", "restart", "hedioum.service")
	if !h.Healthy(want) {
		_ = h.Run("systemctl", "stop", "hedioum-undo.timer")
		if err := h.Run("/bin/sh", filepath.Join(h.L.Undo, "undo.sh")); err != nil {
			return users.JobFailed, "the new program did not start and undoing it failed; run 'systemctl start hedioum-undo' on the server"
		}
		return users.JobReverted, "the new program did not start; the server runs its old program again"
	}
	// What a confirmation needs (and what the SSH path's confirm looks for).
	_ = os.WriteFile(filepath.Join(h.L.Undo, "restarted"), nil, 0o600)
	return users.JobInstalled, ""
}

// arm keeps the running program and unit in the undo folder and starts the timer that
// puts them back: the same folder and timer as an update over SSH, so the two never
// overlap.
func (h *Helper) arm(id string) error {
	for _, p := range []string{h.L.Undo, h.L.Bin, h.L.Units, h.L.Dir, h.L.Undone} {
		if strings.ContainsAny(p, "'\n") {
			return errors.New("bad path")
		}
	}
	if err := os.Mkdir(h.L.Undo, 0o700); err != nil {
		if os.IsExist(err) {
			return errors.New("an earlier change waits for its confirmation or is being undone; try again in 3 minutes")
		}
		return err
	}
	unit := filepath.Join(h.L.Units, "hedioum.service")
	err := copyFile(h.L.Bin, filepath.Join(h.L.Undo, "hedioum-tunnel"), 0o755)
	if err == nil {
		if _, serr := os.Stat(unit); serr == nil {
			err = copyFile(unit, filepath.Join(h.L.Undo, "hedioum.service"), 0o644)
		}
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(h.L.Undo, "undo.sh"), []byte(h.undoScript(id)), 0o700)
	}
	if err != nil {
		_ = os.RemoveAll(h.L.Undo)
		return fmt.Errorf("cannot keep the running program: %w", err)
	}
	_ = h.Run("systemctl", "stop", "hedioum-undo.timer", "hedioum-undo.service")
	_ = h.Run("systemctl", "reset-failed", "hedioum-undo.service")
	if err := h.Run("systemd-run", "--unit=hedioum-undo", fmt.Sprintf("--on-active=%d", int(ConfirmWindow.Seconds())),
		"--timer-property=AccuracySec=1s", "/bin/sh", filepath.Join(h.L.Undo, "undo.sh")); err != nil {
		_ = os.RemoveAll(h.L.Undo)
		return fmt.Errorf("cannot start the undo timer: %w", err)
	}
	return nil
}

func (h *Helper) disarm() {
	_ = h.Run("systemctl", "stop", "hedioum-undo.timer")
	_ = os.RemoveAll(h.L.Undo)
}

// undoScript puts the kept program and unit back and restarts the service; the timer
// runs it, or the helper when the new program does not start. It marks the update as
// undone for the daemon to report.
func (h *Helper) undoScript(id string) string {
	q := func(s string) string { return "'" + s + "'" }
	bin, unit := h.L.Bin, filepath.Join(h.L.Units, "hedioum.service")
	return strings.Join([]string{
		"cd " + q(h.L.Undo) + " || exit 1",
		"cp -p hedioum-tunnel " + q(bin+".undo") + " && mv -f " + q(bin+".undo") + " " + q(bin) + " || exit 1",
		"printf '%s\\n' " + id + " >" + q(h.L.Undone),
		"if [ -e hedioum.service ]; then cp -p hedioum.service " + q(unit) + "; systemctl daemon-reload; fi",
		// A program that failed to start may have used up the unit's start limit.
		"systemctl reset-failed hedioum.service 2>/dev/null",
		"systemctl restart hedioum.service",
		"cd / && rm -rf " + q(h.L.Undo),
		"",
	}, "\n")
}

// confirm keeps the update that runs: it stops the timer and drops what it kept.
func (h *Helper) confirm(r *Request, last *users.ServerJob) error {
	if last == nil || last.ID != r.ID || last.Action != ActUpdate || last.State != users.JobInstalled {
		return h.refuse(r, last, errors.New("no update waits for a confirmation"))
	}
	if _, err := os.Stat(filepath.Join(h.L.Undo, "restarted")); err != nil {
		return h.refuse(r, last, errors.New("the update did not finish"))
	}
	if err := h.Run("systemctl", "stop", "hedioum-undo.timer"); err != nil {
		return h.refuse(r, last, fmt.Errorf("cannot stop the undo timer: %w", err))
	}
	// The timer may have fired just before: then the undo runs or ran, and wins.
	if h.Run("systemctl", "is-active", "-q", "hedioum-undo.service") == nil {
		return h.refuse(r, last, errors.New("already being undone"))
	}
	if _, err := os.Stat(filepath.Join(h.L.Undo, "undo.sh")); err != nil {
		return h.refuse(r, last, errors.New("already undone"))
	}
	if err := os.RemoveAll(h.L.Undo); err != nil {
		return err
	}
	j := *last
	j.State, j.Error = users.JobDone, ""
	slog.Info("server update kept", "version", j.Version, "id", j.ID)
	return h.L.writeJob(j)
}

func copyFile(src, dst string, mode os.FileMode) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, mode)
}
