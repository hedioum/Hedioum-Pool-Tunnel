//go:build linux && !android

package client

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// installedHelper is where every package puts the program.
const installedHelper = "/usr/bin/hedioum-client"

// desktopUpdates installs a release the way this machine got Hedioum: deb, rpm or the
// tar.gz with its install.sh. A program running from anywhere else does not update itself.
func desktopUpdates(dir string) updatePlatform {
	p := updatePlatform{dir: filepath.Join(dir, "update"), keepOld: true, auto: true}
	if exe, err := os.Executable(); err != nil || exe != installedHelper {
		return p
	}
	format := installedFormat()
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return p
	}
	p.key = "linux-" + runtime.GOARCH + "-" + format
	p.apply = func(ctx context.Context, file string) error { return linuxInstall(ctx, format, file, p.dir) }
	return p
}

// installedFormat is "deb" or "rpm" when a package manager owns the program, else "tar".
func installedFormat() string {
	if q := firstFile("/usr/bin/dpkg-query", "/bin/dpkg-query"); q != "" {
		if _, err := runCommand("", q, "-S", installedHelper); err == nil {
			return "deb"
		}
	}
	if r := firstFile("/usr/bin/rpm", "/bin/rpm"); r != "" {
		if _, err := runCommand("", r, "-qf", installedHelper); err == nil {
			return "rpm"
		}
	}
	return "tar"
}

// updateUnit runs the installer.
const updateUnit = "hedioum-client-update.service"

// linuxInstall runs the installer in a unit of its own: the package's scripts restart
// this service, which would end an installer that runs as its child. It follows the
// unit, so a failure before the restart is reported; usually this process is stopped
// first and the next one sees the outcome.
func linuxInstall(ctx context.Context, format, file, dir string) error {
	run := firstFile("/usr/bin/systemd-run", "/bin/systemd-run")
	ctl := firstFile("/usr/bin/systemctl", "/bin/systemctl")
	if run == "" || ctl == "" {
		return errors.New("updates need systemd")
	}
	// Not --collect: a failed run stays visible until the next one.
	args := []string{"--unit=" + updateUnit, "--quiet", "--property=RuntimeMaxSec=900"}
	switch format {
	case "deb":
		if apt := firstFile("/usr/bin/apt-get"); apt != "" {
			args = append(args, "--setenv=DEBIAN_FRONTEND=noninteractive", apt, "install", "-y", "-q", "--allow-downgrades", file)
		} else if dpkg := firstFile("/usr/bin/dpkg", "/bin/dpkg"); dpkg != "" {
			args = append(args, dpkg, "-i", file)
		} else {
			return errors.New("dpkg is missing")
		}
	case "rpm":
		rpm := firstFile("/usr/bin/rpm", "/bin/rpm")
		if rpm == "" {
			return errors.New("rpm is missing")
		}
		// --oldpackage: a rollback installs the older one, which this side already checked.
		args = append(args, rpm, "-U", "--oldpackage", "--replacepkgs", file)
	case "tar":
		script, err := unpack(file, filepath.Join(dir, "tar"))
		if err != nil {
			return err
		}
		args = append(args, "/bin/sh", script)
	default:
		return fmt.Errorf("unknown package format %q", format)
	}
	_, _ = runCommand("", ctl, "reset-failed", updateUnit) // an earlier failed update
	if _, err := runLong(ctx, time.Minute, run, args...); err != nil {
		return err
	}
	// Followed by asking, not by waiting in systemd-run: when this service stops, its
	// processes are ended, and that must never touch the installer.
	limit := time.Now().Add(16 * time.Minute)
	for time.Now().Before(limit) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		out, _ := runCommand("", ctl, "show", "-p", "ActiveState", "--value", updateUnit)
		switch strings.TrimSpace(out) {
		case "active", "activating", "deactivating", "reloading":
			continue
		case "failed":
			log, _ := runCommand("", "journalctl", "-u", updateUnit, "-n", "15", "--no-pager", "-o", "cat")
			return fmt.Errorf("the installer failed: %s", strings.TrimSpace(log))
		}
		return nil // done and gone; the package restarts this service any moment
	}
	return errors.New("the installer did not finish in time")
}

// Limits of an unpacked tar.gz.
const (
	maxUnpacked = 600 << 20
	maxEntries  = 5000
)

// unpack extracts a release's tar.gz into dst, which it creates afresh, and returns the
// path of its install.sh. Only folders and plain files under one top folder are allowed.
func unpack(file, dst string) (string, error) {
	if err := errors.Join(os.RemoveAll(dst), os.Mkdir(dst, 0o700)); err != nil {
		return "", err
	}
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	tr := tar.NewReader(gz)
	top := ""
	var total int64
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if n >= maxEntries {
			return "", errors.New("the archive has too many files")
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		first, _, _ := strings.Cut(name, "/")
		if name == "." || path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") || strings.Contains(name, "/../") {
			return "", fmt.Errorf("bad path %q in the archive", h.Name)
		}
		if top == "" {
			top = first
		}
		if first != top {
			return "", errors.New("the archive has more than one top folder")
		}
		to := filepath.Join(dst, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(to, 0o755); err != nil {
				return "", err
			}
		case tar.TypeReg:
			if total += h.Size; h.Size < 0 || total > maxUnpacked {
				return "", errors.New("the archive is too large")
			}
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return "", err
			}
			out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(h.Mode)&0o755)
			if err != nil {
				return "", err
			}
			_, err = io.Copy(out, io.LimitReader(tr, h.Size))
			if err = errors.Join(err, out.Close()); err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("unexpected entry %q in the archive", h.Name)
		}
	}
	script := filepath.Join(dst, top, "install.sh")
	if fi, err := os.Lstat(script); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("the archive has no install.sh")
	}
	return script, nil
}
