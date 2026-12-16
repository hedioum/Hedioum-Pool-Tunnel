//go:build !android

package client

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Where the packages and the service keep their files.
const (
	InstallDir = "/var/lib/hedioum-client" // state; root only, it holds the servers' secrets
	LogDir     = "/var/log/hedioum-client"
	RunDir     = "/run/hedioum-client-run" // journal of the serviceless "run" command
	SocketPath = "/run/hedioum-client.sock"
	unitName   = "hedioum-client.service"
)

// NewSystem returns this computer's network settings, with their journal in dir.
func NewSystem(dir string) System { return newLinuxNet(dir) }

// NewKillSwitch returns this computer's kill switch, with its state in dir.
func NewKillSwitch(dir string) KillSwitch { return newLinuxLock(dir) }

// The engine marks its connections; it needs no group of its own.
func engineProcess() *syscall.SysProcAttr { return nil }

// mayOwn tells people from system accounts.
func mayOwn(uid int) bool { return uid >= 1000 && uid < 60000 }

func bindToInterface(fd int, _ string, _ int) error {
	return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_MARK, pipeMark)
}

// Install starts or upgrades the service of an unpacked package. A live connection comes
// back, and its kill switch holds meanwhile. ownerUID 0 leaves the owner as it is.
func Install(_ string, ownerUID int) error {
	if os.Geteuid() != 0 {
		return errors.New("installation needs root rights: use sudo")
	}
	for _, d := range []string{InstallDir, LogDir} {
		if err := errors.Join(os.MkdirAll(d, 0o700), os.Chmod(d, 0o700)); err != nil {
			return err
		}
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		fmt.Println("systemd is not running here; the service starts with the system")
		_, err := runCommand("", "systemctl", "enable", unitName)
		return err
	}
	resp, err := Call(SocketPath, Request{Cmd: "status"})
	wasUp := err == nil && resp.Status != nil && resp.Status.State != StateDisconnected
	if wasUp {
		// An orderly stop would open the lock. Killed, the service leaves it closed, and
		// the next one takes over.
		_, _ = runCommand("", "systemctl", "kill", "--signal=SIGKILL", unitName)
	}
	if _, err := runCommand("", "systemctl", "stop", unitName); err != nil {
		slog.Debug("stop", "err", err) // the first installation
	}
	st, err := OpenStore(InstallDir)
	if err != nil {
		// Do not lock the user out over a damaged file; keep it aside.
		p := filepath.Join(InstallDir, "state.json")
		if rerr := os.Rename(p, p+".damaged"); rerr != nil {
			return err
		}
		if st, err = OpenStore(InstallDir); err != nil {
			return err
		}
	}
	if mayOwn(ownerUID) {
		st.OwnerUID = ownerUID
	}
	if err := st.Save(); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"reset-failed", unitName}, {"enable", unitName}, {"start", unitName}} {
		if _, err := runCommand("", "systemctl", args...); err != nil && args[0] != "reset-failed" {
			return err
		}
	}
	for range 50 {
		if _, err := Call(SocketPath, Request{Cmd: "status"}); err == nil {
			if wasUp {
				_, err = Call(SocketPath, Request{Cmd: "up"})
			}
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the service was installed but does not answer")
}

// Uninstall stops the service, restores the network and forgets the servers. The program
// files belong to the package.
func Uninstall() error {
	if os.Geteuid() != 0 {
		return errors.New("removal needs root rights: use sudo")
	}
	_, _ = runCommand("", "systemctl", "disable", "--now", unitName)
	if err := errors.Join(NewSystem(InstallDir).Repair(), NewKillSwitch(InstallDir).Open()); err != nil {
		return fmt.Errorf("the network settings could not be restored, nothing was removed: %w", err)
	}
	return errors.Join(os.RemoveAll(InstallDir), os.RemoveAll(LogDir), os.RemoveAll(RunDir), removeIfExists(SocketPath))
}

// systemReport appends the machine's network state.
func systemReport(b *strings.Builder) {
	table := fmt.Sprint(routeTable)
	for _, c := range [][]string{
		{"cat", "/etc/os-release"}, {"uname", "-a"}, {"ls", "-l", "/etc/resolv.conf"}, {"cat", "/etc/resolv.conf"}, {"resolvectl", "status", "--no-pager"},
		{"ip", "address"}, {"ip", "rule"}, {"ip", "-6", "rule"}, {"ip", "route"}, {"ip", "route", "show", "table", table}, {"ip", "-6", "route", "show", "table", table},
		{nft, "list", "table", "inet", nftTable},
	} {
		out, err := runCommand("", c[0], c[1:]...)
		fmt.Fprintf(b, "\n== %s ==\n%s", strings.Join(c, " "), out)
		if err != nil && !errors.Is(err, exec.ErrNotFound) {
			fmt.Fprintf(b, "(%v)\n", err)
		}
	}
}

// LocalReport is the report when the service cannot be reached to make a full one.
func LocalReport(cause error) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Hedioum client %s, %s\nservice: %v\n", Version, time.Now().Format(time.RFC3339), cause)
	out, err := runCommand("", "systemctl", "status", "--no-pager", unitName)
	fmt.Fprintf(&b, "\n== systemctl ==\n%s%v\n", out, err)
	systemReport(&b)
	return b.String()
}
