package serveradmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

	root *os.Root // Dir, opened for one Serve
}

// fetchLimit bounds a download; the helper's unit allows 15 minutes in all.
const fetchLimit = 8 * time.Minute

// Serve takes the waiting request, if any, and carries it out.
func (h *Helper) Serve(ctx context.Context) error {
	// What a helper that was cut off left behind.
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(h.L.Bin), ".hedioum-update-*"))
	for _, d := range left {
		_ = os.RemoveAll(d)
	}
	root, err := h.openDir()
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer root.Close()
	h.root = root
	r, err := h.take()
	if err != nil || r == nil {
		return err
	}
	now := h.Now()
	last := h.L.effective(h.readJob(), now)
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
	if err := h.writeJob(j); err != nil {
		return err
	}
	if r.Action == ActRestart {
		j.State, j.Error = h.restart()
	} else {
		j.State, j.Error = h.update(ctx, r)
	}
	slog.Info("server change ended", "action", r.Action, "state", j.State, "err", j.Error)
	return h.writeJob(j)
}

// openDir opens the daemon's folder for root: the folder itself, never a link in its
// place, and nothing done through it may lead out of it.
func (h *Helper) openDir() (*os.Root, error) {
	fi, err := os.Lstat(h.L.Dir)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		// Something else where the folder belongs: away with it, or the path unit would
		// start the helper again and again.
		_ = os.Remove(h.L.Dir)
		return nil, errors.New("the request folder is not a folder")
	}
	root, err := os.OpenRoot(h.L.Dir)
	if err != nil {
		return nil, err
	}
	if st, err := root.Stat("."); err != nil || !os.SameFile(st, fi) {
		root.Close()
		return nil, errors.New("the request folder changed")
	}
	return root, nil
}

// readIn reads a small plain file of the folder, never through a link.
func (h *Helper) readIn(name string) ([]byte, error) {
	if fi, err := h.root.Lstat(name); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, errors.New("not a plain file")
	}
	f, err := h.root.OpenFile(name, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err == nil && len(b) > maxFile {
		err = errors.New("too large")
	}
	return b, err
}

func (h *Helper) readJob() *users.ServerJob {
	b, err := h.readIn(JobFile)
	if err != nil {
		return nil
	}
	var j users.ServerJob
	if json.Unmarshal(b, &j) != nil || !idRE.MatchString(j.ID) {
		return nil
	}
	return &j
}

// writeJob replaces the job file by a rename inside the folder: a link planted there is
// replaced, not followed.
func (h *Helper) writeJob(j users.ServerJob) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	tmp := ".job-" + newID()
	f, err := h.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = h.root.Rename(tmp, JobFile)
	}
	if err != nil {
		_ = h.root.Remove(tmp)
	}
	return err
}

// take moves the request out of the way first: whatever happens next, it is not
// carried out twice (the path unit starts the helper again while the file exists).
func (h *Helper) take() (*Request, error) {
	// The folder and the request are the daemon's: no links, plain files only.
	if err := h.root.Rename(RequestFile, takenFile); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	b, err := h.readIn(takenFile)
	_ = h.root.Remove(takenFile)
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
	if last != nil {
		switch last.State { // the record of a change under way stays
		case users.JobQueued, users.JobRunning, users.JobInstalled:
			return nil
		}
	}
	return h.writeJob(users.ServerJob{ID: r.ID, Action: r.Action, Version: r.Version, State: users.JobFailed, Error: err.Error(), Time: r.Time})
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
	fctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	path, err := h.Fetch(fctx, r.Version, dir)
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
	for _, p := range []string{h.L.Undo, h.L.Bin, h.L.Units, h.L.Dir, h.L.Undone, h.L.Keep} {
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
	if err == nil {
		err = h.keep(id)
	}
	if err != nil {
		h.dropKept()
		return fmt.Errorf("cannot keep the running program: %w", err)
	}
	_ = h.Run("systemctl", "stop", "hedioum-undo.timer", "hedioum-undo.service")
	_ = h.Run("systemctl", "reset-failed", "hedioum-undo.service")
	if err := h.Run("systemd-run", "--unit=hedioum-undo", fmt.Sprintf("--on-active=%d", int(ConfirmWindow.Seconds())),
		"--timer-property=AccuracySec=1s", "/bin/sh", filepath.Join(h.L.Undo, "undo.sh")); err != nil {
		h.dropKept()
		return fmt.Errorf("cannot start the undo timer: %w", err)
	}
	return nil
}

func (h *Helper) disarm() {
	_ = h.Run("systemctl", "stop", "hedioum-undo.timer")
	h.dropKept()
}

// dropKept forgets what an update kept: first what a reboot would put back, then the
// timer's folder.
func (h *Helper) dropKept() {
	if h.L.Keep != "" {
		_ = os.RemoveAll(h.L.Keep)
	}
	_ = os.RemoveAll(h.L.Undo)
}

// keep copies the undo folder's program and unit to Keep, which outlives a reboot, and
// marks the update pending there last.
func (h *Helper) keep(id string) error {
	if h.L.Keep == "" {
		return nil
	}
	_ = os.RemoveAll(h.L.Keep)
	if err := os.Mkdir(h.L.Keep, 0o700); err != nil {
		return err
	}
	for name, mode := range map[string]os.FileMode{"hedioum-tunnel": 0o755, "hedioum.service": 0o644} {
		src := filepath.Join(h.L.Undo, name)
		if !fileExists(src) {
			continue
		}
		if err := copyFile(src, filepath.Join(h.L.Keep, name), mode); err != nil {
			return err
		}
	}
	return writeSynced(filepath.Join(h.L.Keep, "pending"), []byte(id+"\n"))
}

// RestoreAfterReboot runs in the privileged step before the daemon starts. An update
// that was never confirmed and whose undo timer is gone (a reboot or a crash emptied
// /run) is taken back here: the kept program and unit return. It says whether it did;
// the caller then fails this start, and systemd starts the old program.
func RestoreAfterReboot(l Layout, reload func()) bool {
	if l.Keep == "" {
		return false
	}
	id, err := os.ReadFile(filepath.Join(l.Keep, "pending"))
	if err != nil {
		return false
	}
	if fileExists(l.Undo) {
		return false // the timer still runs: the change is under way
	}
	if err := copyFile(filepath.Join(l.Keep, "hedioum-tunnel"), l.Bin+".undo", 0o755); err != nil {
		slog.Error("cannot take back an unconfirmed update", "err", err)
		return false
	}
	if err := os.Rename(l.Bin+".undo", l.Bin); err != nil {
		slog.Error("cannot take back an unconfirmed update", "err", err)
		return false
	}
	if unit := filepath.Join(l.Keep, "hedioum.service"); fileExists(unit) {
		if copyFile(unit, filepath.Join(l.Units, "hedioum.service"), 0o644) == nil {
			reload()
		}
	}
	if v := strings.TrimSpace(string(id)); idRE.MatchString(v) {
		_ = os.WriteFile(l.Undone, []byte(v+"\n"), 0o644)
	}
	_ = os.RemoveAll(l.Keep)
	slog.Warn("an update was not confirmed before the server went down; its old program is back")
	return true
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func writeSynced(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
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
		"cd / && rm -rf " + q(h.L.Keep) + " " + q(h.L.Undo),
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
	if h.L.Keep != "" {
		if err := os.RemoveAll(h.L.Keep); err != nil {
			return err
		}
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
