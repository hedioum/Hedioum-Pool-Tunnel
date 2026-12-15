//go:build windows

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// uninstallKey is the entry Inno Setup writes for packaging/windows/hedioum.iss (its
// AppId with "_is1"). Only a program the installer put in place updates itself.
const uninstallKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\{6865DE69-6F75-4D00-8065-64696F756D01}_is1`

// The installer's exit codes that mean it could not even start its work.
var setupExit = map[uint32]string{
	1: "setup could not start",
	2: "setup was cancelled",
	3: "setup failed before installing",
	4: "setup failed while installing",
	5: "setup was cancelled",
	6: "setup was ended",
	7: "the running service could not be stopped",
	8: "the running service could not be stopped",
}

// desktopUpdates installs a release with its signed Inno Setup installer, silently, as
// the installer would by hand: it stops this service, replaces the program and starts
// the new service, which brings a live connection back under the kill switch.
func desktopUpdates(dir string) updatePlatform {
	p := updatePlatform{dir: filepath.Join(dir, "update"), keepOld: true, auto: true}
	if runtime.GOARCH != "amd64" || !installedByInstaller() {
		return p
	}
	// The folder is inside the state folder, which only the system and administrators
	// may open; make sure of it, since the core's 0700 means nothing here.
	if err := secureDir(p.dir); err != nil {
		slog.Error("updates are off", "err", err)
		return p
	}
	p.key = update.WindowsX64
	p.apply = func(ctx context.Context, file string) error { return windowsInstall(ctx, file, p.dir) }
	// Before the status says "installing", which makes the windows close by themselves:
	// note where they are open, to open them there again.
	p.prepare = func() { rememberWindows(p.dir) }
	// The installer did not take over (or never started): this service runs on, so
	// nothing else would open the windows again.
	p.aborted = func() { reopenWindows(dir) }
	// Once the service listens, the windows an update closed may come back.
	go func() {
		time.Sleep(3 * time.Second)
		reopenWindows(dir)
	}()
	return p
}

// installedByInstaller: this program is the one in Program Files, and the installer's
// own entry is there to replace it.
func installedByInstaller() bool {
	exe, err := os.Executable()
	if err != nil || !strings.EqualFold(filepath.Clean(exe), installedProgram()) {
		return false
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, uninstallKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// windowsInstall starts the verified installer and follows it. The installer stops this
// service before it replaces anything, which cancels ctx: the core then keeps its record
// and the next service judges the update by the version it runs.
func windowsInstall(ctx context.Context, file, dir string) error {
	if !filepath.IsAbs(file) || !strings.EqualFold(filepath.Dir(filepath.Dir(file)), filepath.Clean(dir)) {
		return fmt.Errorf("not a downloaded installer: %s", file)
	}
	// Its own temporary folder: the system's is open for anyone to create files in.
	tmp := filepath.Join(dir, "tmp")
	if err := errors.Join(os.RemoveAll(tmp), os.Mkdir(tmp, 0o700)); err != nil {
		return err
	}
	closeWindows(10 * time.Second)
	logFile := filepath.Join(dir, "setup.log")
	// Fixed arguments, quoted for the command line; no shell.
	args := []string{file, "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/NOCANCEL", "/SP-", "/LOG=" + logFile}
	proc, err := startDetached(args, tmp)
	if err != nil {
		return fmt.Errorf("the installer could not start: %w", err)
	}
	// The handle belongs to this goroutine, which may outlive the call.
	done := make(chan uint32, 1)
	go func() {
		defer windows.CloseHandle(proc)
		_, _ = windows.WaitForSingleObject(proc, windows.INFINITE)
		var code uint32
		_ = windows.GetExitCodeProcess(proc, &code)
		done <- code
	}()
	select {
	case <-ctx.Done():
		return ctx.Err() // this service is being stopped by the installer
	case code := <-done:
		if code == 0 {
			return nil // installed; this service is replaced any moment
		}
		why := setupExit[code]
		if why == "" {
			why = fmt.Sprintf("setup ended with code %d", code)
		}
		return fmt.Errorf("%s (see %s)", why, logFile)
	case <-time.After(15 * time.Minute):
		return errors.New("the installer did not finish in time")
	}
}

// startDetached starts the installer outside this service's process tree, without a
// window, with TEMP and TMP in tmp. Stopping or killing this service leaves it running.
func startDetached(args []string, tmp string) (windows.Handle, error) {
	exe, err := windows.UTF16PtrFromString(args[0])
	if err != nil {
		return 0, err
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = windows.EscapeArg(a)
	}
	cmd, err := windows.UTF16PtrFromString(strings.Join(quoted, " "))
	if err != nil {
		return 0, err
	}
	env := envBlock(tmp)
	cwd, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return 0, err
	}
	si := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Flags: windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE}
	var pi windows.ProcessInformation
	// Breaking away matters only inside a job, and is ignored outside one.
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_BREAKAWAY_FROM_JOB)
	err = windows.CreateProcess(exe, cmd, nil, nil, false, flags, &env[0], cwd, &si, &pi)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// A job that does not allow breaking away; the installer then lives as long as
		// the job does, which for a service is until it stops.
		flags &^= windows.CREATE_BREAKAWAY_FROM_JOB
		err = windows.CreateProcess(exe, cmd, nil, nil, false, flags, &env[0], cwd, &si, &pi)
	}
	if err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

// envBlock is this process's environment with TEMP and TMP replaced, in the form
// CreateProcess takes.
func envBlock(tmp string) []uint16 {
	var b []uint16
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "TEMP") || strings.EqualFold(k, "TMP") || strings.ContainsRune(kv, 0) {
			continue
		}
		b = append(b, windows.StringToUTF16(kv)...) // ends in 0
	}
	b = append(b, windows.StringToUTF16("TEMP="+tmp)...)
	b = append(b, windows.StringToUTF16("TMP="+tmp)...)
	return append(b, 0)
}

// The window of everybody signed in must close, since the setup replaces its files.
// windowsFile notes in which sessions it was open, so the next service opens it there
// again, as the tray icon only.
const windowsFile = "windows.json"

type openWindows struct {
	At       int64    `json:"at"`
	Sessions []uint32 `json:"sessions"`
}

func windowProgram() string { return filepath.Join(ProgramDir, "Hedioum.exe") }

// ourWindow is a running copy of the installed window.
type ourWindow struct{ pid, session uint32 }

// ourWindows lists the running copies of the installed window, by their program's path.
func ourWindows() []ourWindow {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var out []ourWindow
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), "Hedioum.exe") || !isWindowProgram(e.ProcessID) {
			continue
		}
		var session uint32
		if windows.ProcessIdToSessionId(e.ProcessID, &session) == nil && session != 0 {
			out = append(out, ourWindow{e.ProcessID, session})
		}
	}
	return out
}

func isWindowProgram(pid uint32) bool {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(p)
	var buf [windows.MAX_LONG_PATH]uint16
	size := uint32(len(buf))
	return windows.QueryFullProcessImageName(p, 0, &buf[0], &size) == nil && strings.EqualFold(windows.UTF16ToString(buf[:size]), windowProgram())
}

// rememberWindows notes the sessions in which the installed window runs.
func rememberWindows(dir string) {
	w := openWindows{At: time.Now().Unix()}
	seen := map[uint32]bool{}
	for _, o := range ourWindows() {
		if !seen[o.session] {
			seen[o.session] = true
			w.Sessions = append(w.Sessions, o.session)
		}
	}
	if len(w.Sessions) == 0 {
		_ = os.Remove(filepath.Join(dir, windowsFile))
		return
	}
	if b, err := json.Marshal(w); err == nil {
		_ = writeFileAtomic(filepath.Join(dir, windowsFile), b, 0o600)
	}
}

// closeWindows gives the windows time to close by themselves (each closes once it sees
// the status "installing") and ends the rest: a running window holds its files, which
// the installer must replace.
func closeWindows(grace time.Duration) {
	for end := time.Now().Add(grace); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if len(ourWindows()) == 0 {
			return
		}
	}
	for _, o := range ourWindows() {
		p, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, o.pid)
		if err != nil {
			continue
		}
		var buf [windows.MAX_LONG_PATH]uint16
		size := uint32(len(buf))
		// The same program still: a process id may have been reused meanwhile.
		if windows.QueryFullProcessImageName(p, 0, &buf[0], &size) == nil && strings.EqualFold(windows.UTF16ToString(buf[:size]), windowProgram()) {
			_ = windows.TerminateProcess(p, 0)
			_, _ = windows.WaitForSingleObject(p, 5000)
		}
		windows.CloseHandle(p)
	}
}

// reopenWindows opens the window again, as the tray icon only, in the sessions where an
// update closed it. It runs once, as the service starts after the update.
func reopenWindows(dir string) {
	path := filepath.Join(dir, "update", windowsFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var w openWindows
	if json.Unmarshal(b, &w) != nil || time.Since(time.Unix(w.At, 0)) > 30*time.Minute || len(w.Sessions) > 64 {
		return
	}
	for _, s := range w.Sessions {
		if err := openWindowIn(s); err != nil {
			slog.Info("the window was not opened again after the update", "session", s, "err", err)
		}
	}
}

// openWindowIn starts the installed window as the user signed in to session s.
func openWindowIn(s uint32) error {
	var tok windows.Token
	if err := windows.WTSQueryUserToken(s, &tok); err != nil {
		return err // nobody signed in there any more
	}
	defer tok.Close()
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, tok, false); err != nil {
		return err
	}
	defer windows.DestroyEnvironmentBlock(env)
	exe, err := windows.UTF16PtrFromString(windowProgram())
	if err != nil {
		return err
	}
	cmd, err := windows.UTF16PtrFromString(windows.EscapeArg(windowProgram()) + " --hidden")
	if err != nil {
		return err
	}
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	dir, _ := windows.UTF16PtrFromString(ProgramDir)
	si := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Desktop: desk}
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, exe, cmd, nil, nil, false, windows.CREATE_UNICODE_ENVIRONMENT, env, dir, &si, &pi); err != nil {
		return err
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}
