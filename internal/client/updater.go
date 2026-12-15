package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// States of the updater, as Status.Update.State.
const (
	UpdateChecking    = "checking"
	UpdateDownloading = "downloading"
	UpdateReady       = "ready" // a phone: the verified file waits for the user's tap
	UpdateInstalling  = "installing"
	UpdateFailed      = "failed"
	UpdateCurrent     = "current"
)

// UpdateStatus is what the app shows about updates. With State "" and a Version, a newer
// release was found and is not downloaded yet.
type UpdateStatus struct {
	Enabled  bool   `json:"enabled"` // false without a release key or on an unsupported system
	State    string `json:"state,omitempty"`
	Version  string `json:"version,omitempty"` // the newer signed release
	Critical bool   `json:"critical,omitempty"`
	Progress int    `json:"progress,omitempty"` // 0-100 while downloading
	Checked  int64  `json:"checked,omitempty"`  // unix seconds of the last successful check
	Code     string `json:"code,omitempty"`     // offline, bad_signature, no_asset or failed
	Error    string `json:"error,omitempty"`
	// The version before the last update is kept and can come back.
	Rollback *UpdateRollback `json:"rollback,omitempty"`
	// The new version has not connected within rollbackGrace of the first try.
	OfferRollback bool `json:"offer_rollback,omitempty"`
}

// UpdateRollback names the running version and the one kept from before it.
type UpdateRollback struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// rollbackGrace is how long a new version may take to connect before the app offers the
// old one back.
const rollbackGrace = 2 * time.Minute

// updatePlatform is what one kind of system does with a verified release.
type updatePlatform struct {
	key string // the manifest's platform key; "" when this system cannot update itself
	dir string // private to this process: root only, or the app's own files
	// apply installs the verified file. On a computer it hands over to an installer that
	// restarts the service, and may never return.
	apply func(ctx context.Context, file string) error
	// keepOld fetches the running release's own package, for a rollback with apply.
	keepOld bool
	// restore brings back a version that apply kept by itself; nil without one.
	restore func(ctx context.Context) error
	kept    func() bool // whether restore has something to bring back
	auto    bool        // may install without the user
	// prepare runs right before the status says "installing", which windows may act on;
	// aborted runs when an install failed and this process goes on. Both may be nil.
	prepare func()
	aborted func()
	ready   string // a phone: apply only moves the file here, for the system installer
}

// updateRecord survives restarts, next to the helper's state.
type updateRecord struct {
	Checked    int64        `json:"checked,omitempty"`    // last successful check
	Tried      int64        `json:"tried,omitempty"`      // last check, successful or not
	Installing string       `json:"installing,omitempty"` // version handed to the installer
	From       string       `json:"from,omitempty"`       // the last update: from this version
	To         string       `json:"to,omitempty"`         // to this one
	At         int64        `json:"at,omitempty"`
	Attempt    int64        `json:"attempt,omitempty"` // first try to connect with To
	Connected  bool         `json:"connected,omitempty"`
	Old        update.Asset `json:"old,omitzero"`   // the package of From, kept in dir/old
	Skip       string       `json:"skip,omitempty"` // rolled back from: never installed by itself again
	Ready      update.Asset `json:"ready,omitzero"` // a phone: the verified file waiting
	ReadyOf    string       `json:"ready_of,omitempty"`
}

// updater checks for signed releases and installs them. Its lock comes after the
// helper's: the helper may call in with h.mu held, never the other way round.
type updater struct {
	key  update.Key
	plat updatePlatform
	path string // of the record

	// From the helper; called without u.mu.
	client   func() (*http.Client, error)
	settings func() Settings
	idle     func() bool

	mu     sync.Mutex
	st     UpdateStatus
	rec    updateRecord
	latest *update.Manifest
	busy   bool
	ctx    context.Context

	now  func() time.Time
	base string // where the releases are; "" for GitHub
}

// newUpdater returns nil when there is nothing to update with: no release key or an
// unsupported system. A nil updater reports itself disabled.
func newUpdater(stateDir string, plat updatePlatform) *updater {
	if update.PublicKey == "" || plat.key == "" || plat.apply == nil {
		return nil
	}
	key, err := update.ParseKey(update.PublicKey)
	if err != nil {
		slog.Error("updates are off: the built-in release key is damaged", "err", err)
		return nil
	}
	if err := os.MkdirAll(plat.dir, 0o700); err != nil {
		slog.Error("updates are off", "err", err)
		return nil
	}
	_ = os.Chmod(plat.dir, 0o700)
	u := &updater{key: key, plat: plat, path: filepath.Join(stateDir, "update.json"), ctx: context.Background(), now: time.Now}
	u.st.Enabled = true
	if b, err := os.ReadFile(u.path); err == nil {
		_ = json.Unmarshal(b, &u.rec)
	}
	u.resume()
	return u
}

// resume sorts out what a previous run left: an installer that did or did not finish, a
// kept package that no longer fits, a phone's file that is now installed.
func (u *updater) resume() {
	r := &u.rec
	if r.Installing != "" {
		if Version != r.Installing {
			u.failed(fmt.Errorf("the update to %s did not complete; %s is still installed", r.Installing, Version))
			r.To, r.From = "", ""
			r.Skip = r.Installing // not again by itself, after every check
		}
		r.Installing = ""
	}
	if Version != r.To {
		r.From, r.To, r.At, r.Attempt, r.Connected = "", "", 0, 0, false
	}
	if r.To == "" || !u.oldKept() {
		r.Old = update.Asset{}
		_ = os.RemoveAll(filepath.Join(u.plat.dir, "old"))
		_ = os.RemoveAll(filepath.Join(u.plat.dir, "previous"))
	}
	if u.plat.ready != "" {
		if r.ReadyOf != "" && update.Newer(r.ReadyOf, Version) && update.CheckFile(u.plat.ready, r.Ready) == nil {
			u.st.State, u.st.Version = UpdateReady, r.ReadyOf
		} else {
			_ = os.Remove(u.plat.ready)
			r.Ready, r.ReadyOf = update.Asset{}, ""
		}
	}
	// An installer still running from these has them open; the names can go.
	_ = os.RemoveAll(filepath.Join(u.plat.dir, "new"))
	_ = os.RemoveAll(filepath.Join(u.plat.dir, "tar"))
	u.st.Checked = r.Checked
	u.save()
}

// oldKept reports whether the version before the last update can come back. u.mu held,
// or not yet shared.
func (u *updater) oldKept() bool {
	if u.plat.kept != nil {
		return u.plat.kept()
	}
	if n := u.rec.Old.Name; !u.plat.keepOld || n == "" || n != filepath.Base(n) || n == ".." {
		return false
	}
	_, err := os.Stat(filepath.Join(u.plat.dir, "old", u.rec.Old.Name))
	return err == nil
}

// save writes the record; u.mu held.
func (u *updater) save() {
	b, _ := json.Marshal(u.rec)
	if err := writeFileAtomic(u.path, b, 0o600); err != nil {
		slog.Warn("could not save the update state", "err", err)
	}
}

func (u *updater) failed(err error) {
	u.st.State, u.st.Progress = UpdateFailed, 0
	u.st.Code, u.st.Error = update.Code(err), err.Error()
	slog.Warn("update", "code", u.st.Code, "err", err)
}

// status is the app's view; safe on a nil updater.
func (u *updater) status() UpdateStatus {
	if u == nil {
		return UpdateStatus{}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	st := u.st
	r := u.rec
	if r.To == Version && r.From != "" && r.Installing == "" && u.oldKept() {
		st.Rollback = &UpdateRollback{From: r.To, To: r.From}
		st.OfferRollback = !r.Connected && r.Attempt != 0 && u.now().Unix()-r.Attempt >= int64(rollbackGrace/time.Second)
	}
	return st
}

// attempted notes a try to connect; h.mu may be held.
func (u *updater) attempted() {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rec.To == Version && u.rec.Attempt == 0 && !u.rec.Connected {
		u.rec.Attempt = u.now().Unix()
		u.save()
	}
}

// connected notes that this version works; h.mu may be held.
func (u *updater) connected() {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.rec.To == Version && !u.rec.Connected {
		u.rec.Connected = true
		u.save()
	}
}

// Jobs the app can ask for.
const (
	jobCheck    = "update-check"
	jobInstall  = "update-install"
	jobRollback = "update-rollback"
)

// start runs a job in the background; the app follows it in the status.
func (u *updater) start(job string) error {
	if u == nil {
		return errors.New("updates are not available in this version")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if job == jobRollback && !(u.rec.To == Version && u.rec.From != "" && u.oldKept()) {
		return errors.New("there is no earlier version to go back to")
	}
	if u.busy {
		return nil // already at it; the status shows what
	}
	u.busy = true
	ctx := u.ctx
	go func() {
		defer func() {
			u.mu.Lock()
			u.busy = false
			u.mu.Unlock()
		}()
		switch job {
		case jobCheck:
			_, _ = u.check(ctx)
		case jobInstall:
			u.install(ctx, false)
		case jobRollback:
			u.rollback(ctx)
		}
	}()
	return nil
}

// try runs job unless another one is running; for the schedule.
func (u *updater) try(job func()) {
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return
	}
	u.busy = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
	}()
	job()
}

func (u *updater) set(f func(*UpdateStatus)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	f(&u.st)
}

func (u *updater) source() (update.Source, error) {
	c, err := u.client()
	if err != nil {
		return update.Source{}, &update.Error{Code: update.CodeOffline, Err: err}
	}
	return update.Source{Key: u.key, Client: c, Base: u.base}, nil
}

// check looks for a newer release and returns its manifest, or nil.
func (u *updater) check(ctx context.Context) (*update.Manifest, error) {
	u.mu.Lock()
	ready := u.st.State == UpdateReady
	if !ready {
		u.st.State, u.st.Code, u.st.Error, u.st.Progress = UpdateChecking, "", "", 0
	}
	u.rec.Tried = u.now().Unix()
	u.save()
	u.mu.Unlock()

	var m update.Manifest
	src, err := u.source()
	if err == nil {
		m, err = src.Latest(ctx)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if errors.Is(err, update.ErrNoManifest) {
		// The newest release is not signed for updates: nothing in it can be trusted.
		slog.Info("update: the latest release has no manifest")
		m, err = update.Manifest{Version: Version}, nil
	}
	if err != nil {
		if !ready {
			u.failed(err)
		}
		return nil, err
	}
	u.rec.Checked = u.now().Unix()
	u.st.Checked = u.rec.Checked
	u.save()
	if ready {
		return u.latest, nil // the file waits for the user; a newer one can come after it
	}
	if !update.Newer(m.Version, Version) {
		u.latest = nil
		u.st = UpdateStatus{Enabled: true, State: UpdateCurrent, Checked: u.st.Checked}
		return nil, nil
	}
	u.latest = &m
	u.st = UpdateStatus{Enabled: true, Version: m.Version, Critical: m.Critical, Checked: u.st.Checked}
	if _, ok := m.Assets[u.plat.key]; !ok {
		u.failed(&update.Error{Code: update.CodeNoAsset, Err: fmt.Errorf("release %s has nothing for %s", m.Version, u.plat.key)})
		u.st.Version, u.st.Critical = m.Version, m.Critical
		return nil, nil
	}
	return u.latest, nil
}

// install fetches the newest release if needed, verifies it and installs it.
func (u *updater) install(ctx context.Context, auto bool) {
	u.mu.Lock()
	m, state := u.latest, u.st.State
	u.mu.Unlock()
	if state == UpdateReady {
		return // the system installer has it; the app asks for it
	}
	if m == nil {
		var err error
		if m, err = u.check(ctx); m == nil || err != nil {
			return
		}
	}
	u.mu.Lock()
	skip := u.rec.Skip
	u.mu.Unlock()
	if auto && m.Version == skip {
		return
	}
	src, err := u.source()
	if err != nil {
		u.set(func(*UpdateStatus) { u.failed(err) })
		return
	}
	u.set(func(s *UpdateStatus) {
		*s = UpdateStatus{Enabled: true, State: UpdateDownloading, Version: m.Version, Critical: m.Critical, Checked: s.Checked}
	})
	file, err := u.fetch(ctx, src, *m, "new")
	if err != nil {
		u.set(func(*UpdateStatus) { u.failed(err); u.st.Version = m.Version })
		return
	}
	asset := m.Assets[u.plat.key]
	if u.plat.ready != "" {
		err := os.Rename(file, u.plat.ready)
		u.mu.Lock()
		defer u.mu.Unlock()
		if err != nil {
			u.failed(err)
			return
		}
		u.rec.Ready, u.rec.ReadyOf = asset, m.Version
		u.save()
		u.st.State, u.st.Progress = UpdateReady, 0
		return
	}
	var old update.Asset
	if u.plat.keepOld {
		old = u.keepOld(ctx, src)
	}
	if u.plat.prepare != nil {
		u.plat.prepare()
	}
	u.mu.Lock()
	u.rec.Installing, u.rec.From, u.rec.To, u.rec.At = m.Version, Version, m.Version, u.now().Unix()
	u.rec.Attempt, u.rec.Connected, u.rec.Old = 0, false, old
	u.save()
	u.st.State, u.st.Progress = UpdateInstalling, 0
	u.mu.Unlock()
	slog.Info("installing an update", "from", Version, "to", m.Version)
	u.apply(ctx, file, asset, u.plat.apply, nil)
}

// apply hands the file to the platform once more checked: it sat in a private folder,
// but the bytes installed must be those that were verified. On failure the record goes
// back to prev, or loses the update when prev is nil.
func (u *updater) apply(ctx context.Context, file string, a update.Asset, with func(context.Context, string) error, prev *updateRecord) {
	var err error
	if file != "" {
		err = update.CheckFile(file, a)
	}
	if err == nil {
		err = with(ctx, file)
	}
	if err == nil {
		return // the installer replaces this process; until then the status says so
	}
	// The installer may itself be stopping this service, which ends what we waited on:
	// leave the record, and let the next start judge by the version it runs.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Second):
	}
	if u.plat.aborted != nil {
		u.plat.aborted()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if prev != nil {
		u.rec = *prev
	} else {
		u.rec.Installing, u.rec.From, u.rec.To = "", "", ""
	}
	u.save()
	u.failed(err)
}

// fetch downloads the asset of m into dir/sub, replacing what was there.
func (u *updater) fetch(ctx context.Context, src update.Source, m update.Manifest, sub string) (string, error) {
	dir := filepath.Join(u.plat.dir, sub)
	if err := errors.Join(os.RemoveAll(dir), os.Mkdir(dir, 0o700)); err != nil {
		return "", err
	}
	last := -1
	return src.Download(ctx, m, u.plat.key, dir, func(done, total int64) {
		if p := int(done * 100 / total); p != last && sub == "new" {
			last = p
			u.set(func(s *UpdateStatus) { s.Progress = p })
		}
	})
}

// keepOld fetches the running version's own signed package, so that it can come back
// without the network. Without it there is simply no rollback.
func (u *updater) keepOld(ctx context.Context, src update.Source) update.Asset {
	m, err := src.Release(ctx, Version)
	if err == nil {
		_, err = u.fetch(ctx, src, m, "old")
	}
	if err != nil {
		slog.Info("update: the running version cannot be kept for a rollback", "err", err)
		_ = os.RemoveAll(filepath.Join(u.plat.dir, "old"))
		return update.Asset{}
	}
	return m.Assets[u.plat.key]
}

// rollback installs the version from before the last update.
func (u *updater) rollback(ctx context.Context) {
	u.mu.Lock()
	r := u.rec
	if r.To != Version || r.From == "" || !u.oldKept() {
		u.mu.Unlock()
		return
	}
	// Exactly the recorded version, never anything else that is older.
	u.rec.Installing, u.rec.From, u.rec.To, u.rec.At = r.From, Version, r.From, u.now().Unix()
	// What is kept is about to run; nothing is left to go back to after it.
	u.rec.Attempt, u.rec.Connected, u.rec.Skip, u.rec.Old = 0, true, Version, update.Asset{}
	u.save()
	if u.plat.prepare != nil {
		u.plat.prepare()
	}
	u.st = UpdateStatus{Enabled: true, State: UpdateInstalling, Version: r.From, Checked: u.st.Checked}
	u.latest = nil
	u.mu.Unlock()
	slog.Info("going back to the previous version", "from", Version, "to", r.From)
	if u.plat.restore != nil {
		u.apply(ctx, "", update.Asset{}, func(ctx context.Context, _ string) error { return u.plat.restore(ctx) }, &r)
		return
	}
	u.apply(ctx, filepath.Join(u.plat.dir, "old", r.Old.Name), r.Old, u.plat.apply, &r)
}

// interval is the time between two scheduled checks; 0 for never.
func interval(s Settings) time.Duration {
	switch s.UpdateCheck {
	case UpdateNever:
		return 0
	case UpdateWeekly:
		return 7 * 24 * time.Hour
	}
	return 24 * time.Hour
}

// run checks once after a start and then on schedule, and installs by itself when the
// user wants that, until ctx ends. A failed check is tried again after an hour.
func (u *updater) run(ctx context.Context) {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.ctx = ctx
	u.mu.Unlock()
	// Not all at once after a start; and a random part of each interval, so that the
	// checks do not form a recognisable rhythm.
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Minute + rand.N(3*time.Minute)):
	}
	jitter, started := rand.N(3*time.Hour), true
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		s := u.settings()
		u.mu.Lock()
		checked, tried := time.Unix(u.rec.Checked, 0), time.Unix(u.rec.Tried, 0)
		auto := s.UpdateAuto && u.plat.auto && u.latest != nil && u.latest.Version != u.rec.Skip && u.st.State != UpdateFailed
		u.mu.Unlock()
		if due(u.now(), checked, tried, interval(s), jitter, started) {
			u.try(func() { _, _ = u.check(ctx) })
			jitter = rand.N(3 * time.Hour)
		} else if auto && u.idle() {
			u.try(func() { u.install(ctx, true) })
		}
		started = false
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// due tells whether to check now. every is the user's interval (0: never); jitter, up
// to 3 hours a day of it, is added. Just after a start it checks anyway, as what was
// found before is not kept. Never more than once an hour.
func due(now, checked, tried time.Time, every, jitter time.Duration, started bool) bool {
	if every <= 0 || now.Sub(tried) < time.Hour {
		return false
	}
	return started || now.Sub(checked) >= every+jitter*(every/(24*time.Hour))
}

// idleWatch tells from the traffic whether the tunnel is unused: disconnected, or
// connected with almost nothing through it for five minutes.
type idleWatch struct {
	mu      sync.Mutex
	samples []uint64
}

const (
	idleSamples = 6         // a minute apart
	idleBytes   = 256 << 10 // per minute; keepalives stay far below
)

func (w *idleWatch) idle(st Status) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch st.State {
	case StateDisconnected:
		w.samples = w.samples[:0]
		return !st.Locked
	case StateConnected:
	default:
		w.samples = w.samples[:0]
		return false
	}
	if st.Speed != nil && st.Speed.Running {
		w.samples = w.samples[:0]
		return false
	}
	w.samples = append(w.samples, st.Rx+st.Tx)
	if len(w.samples) > idleSamples {
		w.samples = w.samples[1:]
	}
	first, last := w.samples[0], w.samples[len(w.samples)-1]
	return len(w.samples) == idleSamples && last >= first && last-first < idleBytes*(idleSamples-1)
}

// runLong runs a program that may take minutes, with a fixed argument list and no shell.
func runLong(ctx context.Context, limit time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w: %s", filepath.Base(name), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// firstFile is the first of paths that exists, or "".
func firstFile(paths ...string) string {
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}
