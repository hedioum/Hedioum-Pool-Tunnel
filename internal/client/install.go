package client

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Where the installed service lives. Everything is owned by root, so no unprivileged
// process can swap the program launchd runs.
const (
	InstallDir = "/Library/Application Support/Hedioum"
	LogDir     = "/Library/Logs/Hedioum"
	RunDir     = "/var/db/com.hedioum.client" // journal of the serviceless "run" command
	SocketPath = "/var/run/com.hedioum.client.sock"
	plistPath  = "/Library/LaunchDaemons/com.hedioum.client.plist"
	label      = "com.hedioum.client"
	helperName = "hedioum-client"
)

const plist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + label + `</string>
	<key>ProgramArguments</key>
	<array><string>` + InstallDir + "/" + helperName + `</string><string>helper</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ThrottleInterval</key><integer>3</integer>
	<key>ExitTimeOut</key><integer>15</integer>
	<key>SoftResourceLimits</key><dict><key>NumberOfFiles</key><integer>10240</integer></dict>
</dict>
</plist>
`

// Install puts exe in place as a root service that obeys the user ownerUID. Running it
// again upgrades the service and keeps the saved servers.
func Install(exe string, ownerUID int) error {
	if os.Geteuid() != 0 {
		return errors.New("installation needs administrator rights")
	}
	if ownerUID <= 0 {
		return errors.New("installation needs the user's id (--uid)")
	}
	for _, d := range []string{InstallDir, LogDir} {
		if err := ensureRootDir(d); err != nil {
			return err
		}
	}
	stopService()
	dst := filepath.Join(InstallDir, helperName)
	if err := copyProgram(exe, dst); err != nil {
		return err
	}
	st, err := OpenStore(InstallDir)
	if err != nil {
		// Do not lock the user out of reinstalling over a damaged file; keep it aside.
		p := filepath.Join(InstallDir, "state.json")
		if rerr := os.Rename(p, p+".damaged"); rerr != nil {
			return err
		}
		if st, err = OpenStore(InstallDir); err != nil {
			return err
		}
	}
	st.OwnerUID = ownerUID
	if err := st.Save(); err != nil {
		return err
	}
	if err := writeFileAtomic(plistPath, []byte(plist), 0o644); err != nil {
		return err
	}
	if err := bootstrap(); err != nil {
		return err
	}
	for i := 0; i < 50; i++ {
		if _, err := Call(SocketPath, Request{Cmd: "status"}); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the service was installed but does not answer")
}

// bootstrap loads the service. Just after a bootout launchd may still be tearing the
// old one down and refuse, so a few tries are normal.
func bootstrap() (err error) {
	for i := 0; i < 10; i++ {
		if _, err = runCommand("", "/bin/launchctl", "bootstrap", "system", plistPath); err == nil {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return err
}

func stopService() {
	_, _ = runCommand("", "/bin/launchctl", "bootout", "system/"+label)
	for i := 0; i < 80; i++ {
		if _, err := runCommand("", "/bin/launchctl", "print", "system/"+label); err != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func ensureRootDir(d string) error {
	if err := os.MkdirAll(d, 0o755); err != nil {
		return err
	}
	if fi, err := os.Lstat(d); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", d)
	}
	return errors.Join(os.Chown(d, 0, 0), os.Chmod(d, 0o755))
}

func copyProgram(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// Never overwrite a Mach-O in place: the kernel caches its signature per file and
	// kills the next launch. A new file plus rename is safe.
	out, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Chmod(0o755), out.Chown(0, 0), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), dst)
}

// Uninstall restores the network and removes every file the client created.
func Uninstall() error {
	if os.Geteuid() != 0 {
		return errors.New("removal needs administrator rights")
	}
	stopService()
	err := errors.Join(NewNetConf(InstallDir).Repair(), NewLock(InstallDir).Open())
	if err != nil {
		return fmt.Errorf("the network settings could not be restored, nothing was removed: %w", err)
	}
	return errors.Join(os.RemoveAll(InstallDir), os.RemoveAll(LogDir), os.RemoveAll(RunDir), removeIfExists(plistPath), removeIfExists(SocketPath))
}

func removeIfExists(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SetLoginItem makes macOS open the app bundle when the user logs in, or stops that.
func SetLoginItem(home, bundle string, on bool) error {
	p := filepath.Join(home, "Library", "LaunchAgents", "com.hedioum.app.plist")
	if !on {
		return removeIfExists(p)
	}
	if !strings.HasSuffix(bundle, ".app") || strings.ContainsAny(bundle, "<>&") {
		return fmt.Errorf("not an app bundle: %s", bundle)
	}
	if strings.Contains(bundle, "/AppTranslocation/") || strings.HasPrefix(bundle, "/Volumes/") {
		return errors.New("move the app to the Applications folder first")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(p, []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>com.hedioum.app</string>
	<key>ProgramArguments</key>
	<array><string>/usr/bin/open</string><string>-g</string><string>`+bundle+`</string></array>
	<key>RunAtLoad</key><true/>
</dict>
</plist>
`), 0o644)
}
