// Package serveradmin lets the owner's app update or restart a foreign server through
// the tunnel, without an SSH login.
//
// The daemon runs in a systemd sandbox and never changes itself. It only writes a
// request file into its state folder. A separate root helper (hedioum-admin.service,
// started by hedioum-admin.path when the file appears) takes the request, checks it
// again on its own, and carries it out: a restart, or an update to a release whose
// manifest carries the release signature. An update arms the same undo timer as an
// update over SSH: unless the owner's app reaches the new daemon through the tunnel
// and confirms within 3 minutes, the server goes back to the program it ran before.
package serveradmin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// Layout is where the two sides meet. Tests point it at a temporary folder.
type Layout struct {
	Dir  string // the daemon's folder for requests and their state (in its StateDirectory)
	Undo string // the undo folder, shared with an update over SSH
	// Undone holds the id of an update the undo timer took back. It is outside Dir: the
	// undo runs as root and must not write where the daemon could plant a link.
	Undone string
	Units  string // the systemd unit folder
	Bin    string // the installed program
	// Keep holds the program and unit an update replaced, on disk and root's alone, with
	// "pending" while the update is not confirmed: a reboot empties /run and its timer,
	// so the privileged start step puts them back (RestoreAfterReboot).
	Keep string
}

// Default is the layout of an installed server.
var Default = Layout{
	Dir:    "/var/lib/hedioum/admin",
	Undo:   "/run/hedioum-undo",
	Undone: "/run/hedioum-undone",
	Units:  "/etc/systemd/system",
	Bin:    "/usr/local/bin/hedioum-tunnel",
	Keep:   "/var/lib/hedioum-undo",
}

// The files in Layout.Dir.
const (
	RequestFile = "request.json" // the daemon's request; its appearance starts the helper
	takenFile   = "request.taken"
	JobFile     = "job.json" // the last request and how far it went; written by the helper
)

// The helper's units.
const (
	PathUnit    = "hedioum-admin.path"
	ServiceUnit = "hedioum-admin.service"
	// pathWants is where "systemctl enable" links the path unit.
	pathWants = "paths.target.wants"
)

// Timing. Variables only for the container test, which waits less (e2e.go).
var (
	// Pause is the least time between two changes.
	Pause = 3 * time.Minute
	// failedPause is that time after a change that failed and changed nothing.
	failedPause = 30 * time.Second
	// ConfirmWindow is how long an update waits for the owner's app before it is undone.
	ConfirmWindow = 180 * time.Second
)

const (
	// maxRequestAge: an older request is not carried out (a reboot, a stuck helper).
	maxRequestAge = 2 * time.Minute
	// maxRunning: a job that has run this long was cut off.
	maxRunning = 20 * time.Minute
	// settle lets the reply reach the app before the daemon goes down.
	settle  = 2 * time.Second
	maxFile = 4 << 10
)

// Request is what the daemon hands the helper.
type Request struct {
	ID      string    `json:"id"`
	Action  string    `json:"action"` // restart | update | confirm
	Version string    `json:"version,omitempty"`
	Time    time.Time `json:"time"`
}

// The actions.
const (
	ActRestart = "restart"
	ActUpdate  = "update"
	ActConfirm = "confirm"
)

var idRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Validate checks a request against the release that runs (current, without "v").
// Both sides call it; the helper trusts nothing the daemon wrote.
func (r Request) Validate(current string, now time.Time) error {
	if !idRE.MatchString(r.ID) {
		return errors.New("bad request id")
	}
	if r.Time.IsZero() || now.Sub(r.Time) > maxRequestAge || r.Time.Sub(now) > time.Minute {
		return errors.New("the request is too old")
	}
	switch r.Action {
	case ActRestart, ActConfirm:
		if r.Version != "" {
			return errors.New("this action takes no version")
		}
	case ActUpdate:
		if !update.ValidVersion(r.Version) {
			return fmt.Errorf("%w: %q is not a release", errBadRequest, r.Version)
		}
		if !update.Newer(r.Version, current) {
			return fmt.Errorf("%w: the server runs %s", errNotNewer, current)
		}
	default:
		return fmt.Errorf("%w: unknown action %q", errBadRequest, r.Action)
	}
	return nil
}

var (
	errBadRequest = errors.New("bad request")
	errNotNewer   = errors.New("not newer")
)

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// readSmall reads a file that must be small and a plain file.
func readSmall(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("not a plain file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFile {
		return nil, errors.New("too large")
	}
	return b, nil
}

// writeAtomic writes data under path by a rename, so a reader sees all or nothing.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := errors.Join(tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (l Layout) path(name string) string { return filepath.Join(l.Dir, name) }

// readJob is the last job, or nil.
func (l Layout) readJob() *users.ServerJob {
	b, err := readSmall(l.path(JobFile))
	if err != nil {
		return nil
	}
	var j users.ServerJob
	if json.Unmarshal(b, &j) != nil || !idRE.MatchString(j.ID) {
		return nil
	}
	return &j
}

func (l Layout) writeJob(j users.ServerJob) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeAtomic(l.path(JobFile), b)
}

// effective is the job as it stands now: an update waiting for its confirmation may have
// been undone by the timer meanwhile, and a job may have been cut off.
func (l Layout) effective(j *users.ServerJob, now time.Time) *users.ServerJob {
	if j == nil {
		return nil
	}
	c := *j
	switch c.State {
	case users.JobInstalled:
		undone, _ := readSmall(l.Undone)
		_, err := os.Stat(l.Undo)
		switch {
		case strings.TrimSpace(string(undone)) == c.ID:
			c.State, c.Error = users.JobReverted, "the update was not confirmed in time; the server runs its old program again"
		case os.IsNotExist(err) && now.Sub(c.Time) > ConfirmWindow+time.Minute:
			c.State, c.Error = users.JobReverted, "the update was not confirmed in time"
		}
	case users.JobRunning, users.JobQueued:
		if undone, _ := readSmall(l.Undone); c.Action == ActUpdate && strings.TrimSpace(string(undone)) == c.ID {
			// Cut off by a reboot after the swap; the start step took it back.
			c.State, c.Error = users.JobReverted, "the server went down during the update; it runs its old program again"
		} else if now.Sub(c.Time) > maxRunning {
			c.State, c.Error = users.JobFailed, "the change was cut off"
		}
	}
	return &c
}

// busy says why no new change may start now, or "".
func (l Layout) busy(j *users.ServerJob, now time.Time) string {
	if _, err := os.Stat(l.path(RequestFile)); err == nil {
		return "another change was just asked for"
	}
	if _, err := os.Stat(l.Undo); err == nil {
		return "an earlier change waits for its confirmation or is being undone; try again in 3 minutes"
	}
	if l.Keep != "" {
		if _, err := os.Stat(filepath.Join(l.Keep, "pending")); err == nil {
			return "an earlier update is being undone; try again in a minute"
		}
	}
	if j == nil {
		return ""
	}
	switch j.State {
	case users.JobQueued, users.JobRunning, users.JobInstalled:
		return "another change is under way"
	}
	pause := Pause
	if j.State == users.JobFailed {
		pause = failedPause
	}
	if now.Sub(j.Time) < pause {
		return "the server changed a moment ago; try again in a few minutes"
	}
	return ""
}
