//go:build (!linux && !windows) || android

package client

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// NewSystem returns this computer's network settings, with their journal in dir.
func NewSystem(dir string) System { return NewNetConf(dir) }

// NewKillSwitch returns this computer's kill switch, with its state in dir.
func NewKillSwitch(dir string) KillSwitch { return NewLock(dir) }

// engineProcess gives the engine the group that the lock lets out.
func engineProcess() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 0, Gid: engineGroup}}
}

// The app's installer always names the owner.
func mayOwn(int) bool { return false }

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

// systemReport appends the machine's network state.
func systemReport(b *strings.Builder) {
	for _, c := range [][]string{
		{"/usr/bin/sw_vers"}, {"/usr/bin/uname", "-a"},
		{"/usr/sbin/scutil", "--dns"}, {"/usr/sbin/scutil", "--proxy"}, {"/usr/sbin/scutil", "--nwi"},
		{"/usr/sbin/netstat", "-rn"}, {"/sbin/ifconfig", "-a"},
		{"/sbin/route", "-n", "get", "1.1.1.1"},
		{pfctl, "-s", "info"}, {pfctl, "-a", pfAnchor, "-s", "rules"},
	} {
		out, err := runCommand("", c[0], c[1:]...)
		fmt.Fprintf(b, "\n== %s ==\n%s", strings.Join(c, " "), out)
		if err != nil {
			fmt.Fprintf(b, "(%v)\n", err)
		}
	}
}

// LocalReport is the report when the service cannot be reached to make a full one.
func LocalReport(cause error) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Hedioum client %s, %s\nservice: %v\n", Version, time.Now().Format(time.RFC3339), cause)
	for _, p := range []string{InstallDir, LogDir, plistPath, SocketPath} {
		fi, err := os.Stat(p)
		if err != nil {
			fmt.Fprintln(&b, err)
			continue
		}
		fmt.Fprintln(&b, fi.Mode(), fi.ModTime().Format(time.RFC3339), p)
	}
	out, err := runCommand("", "/bin/launchctl", "print", "system/"+label)
	fmt.Fprintf(&b, "\n== launchctl ==\n%s%v\n", out, err)
	systemReport(&b)
	return b.String()
}
