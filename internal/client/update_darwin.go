//go:build darwin

package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// appPath is the only place an update goes: the helper runs from InstallDir and cannot
// tell where the user keeps the app, so an app elsewhere is not updated.
const appPath = "/Applications/Hedioum.app"

// desktopUpdates replaces the app from a verified disk image and the service's program
// from the same image, keeping the old app for a rollback.
func desktopUpdates(dir string) updatePlatform {
	upd := filepath.Join(dir, "update")
	prev := filepath.Join(upd, "previous", "Hedioum.app")
	return updatePlatform{
		key: update.MacOSUniversal, dir: upd, auto: true,
		apply: func(ctx context.Context, file string) error {
			if err := macInstall(ctx, file, upd); err != nil {
				return err
			}
			restartService()
			return nil
		},
		restore: func(ctx context.Context) error {
			if err := macRestore(prev, upd); err != nil {
				return err
			}
			restartService()
			return nil
		},
		kept: func() bool {
			fi, err := os.Lstat(filepath.Join(prev, "Contents", "MacOS", helperName))
			return err == nil && fi.Mode().IsRegular()
		},
	}
}

// macInstall mounts the image in a private folder, copies the app next to the installed
// one, swaps them and puts the new service program in place. The image is detached
// when it returns.
func macInstall(ctx context.Context, dmg, dir string) error {
	if fi, err := os.Lstat(appPath); err != nil || !fi.IsDir() {
		return errors.New("Hedioum.app is not in the Applications folder; update it by hand")
	}
	mnt := filepath.Join(dir, "mnt")
	_, _ = runCommand("", "/usr/bin/hdiutil", "detach", "-force", mnt) // left from a crash
	if err := errors.Join(os.RemoveAll(mnt), os.Mkdir(mnt, 0o700)); err != nil {
		return err
	}
	if _, err := runLong(ctx, 3*time.Minute, "/usr/bin/hdiutil", "attach", "-nobrowse", "-readonly", "-noverify", "-noautoopen", "-mountpoint", mnt, dmg); err != nil {
		return err
	}
	defer func() {
		if _, err := runLong(context.Background(), time.Minute, "/usr/bin/hdiutil", "detach", "-force", mnt); err != nil {
			slog.Warn("could not detach the update image", "err", err)
		}
	}()
	src := filepath.Join(mnt, "Hedioum.app")
	helper := filepath.Join(src, "Contents", "MacOS", helperName)
	if fi, err := os.Lstat(src); err != nil || !fi.IsDir() {
		return errors.New("the disk image has no Hedioum.app")
	}
	if fi, err := os.Lstat(helper); err != nil || !fi.Mode().IsRegular() {
		return errors.New("the app in the disk image has no service program")
	}
	staging := filepath.Join(filepath.Dir(appPath), ".Hedioum.app.new")
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if _, err := runLong(ctx, 5*time.Minute, "/usr/bin/ditto", src, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	prevDir := filepath.Join(dir, "previous")
	if err := errors.Join(os.RemoveAll(prevDir), os.Mkdir(prevDir, 0o700)); err != nil {
		return err
	}
	prev := filepath.Join(prevDir, "Hedioum.app")
	if err := move(appPath, prev); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := os.Rename(staging, appPath); err != nil {
		_ = move(prev, appPath)
		return err
	}
	// The program comes from the private mount, not from the copy in /Applications that
	// an administrator could change.
	if err := copyProgram(helper, filepath.Join(InstallDir, helperName)); err != nil {
		_ = os.RemoveAll(appPath)
		_ = move(prev, appPath)
		return err
	}
	return nil
}

// macRestore brings the kept app and its service program back.
func macRestore(prev, dir string) error {
	helper := filepath.Join(prev, "Contents", "MacOS", helperName)
	if fi, err := os.Lstat(helper); err != nil || !fi.Mode().IsRegular() {
		return errors.New("the previous version is not kept")
	}
	discard := filepath.Join(dir, "discard")
	if err := os.RemoveAll(discard); err != nil {
		return err
	}
	if err := copyProgram(helper, filepath.Join(InstallDir, helperName)); err != nil {
		return err
	}
	if _, err := os.Lstat(appPath); err == nil {
		if err := move(appPath, discard); err != nil {
			return err
		}
	}
	if err := move(prev, appPath); err != nil {
		return fmt.Errorf("the service went back, the app did not: %w", err)
	}
	_ = os.RemoveAll(discard)
	return nil
}

// move renames, or copies and deletes across volumes.
func move(from, to string) error {
	if err := os.Rename(from, to); err == nil {
		return nil
	}
	if _, err := runLong(context.Background(), 5*time.Minute, "/usr/bin/ditto", from, to); err != nil {
		_ = os.RemoveAll(to)
		return err
	}
	return os.RemoveAll(from)
}

// restartService ends this process the way a crash would, so that launchd starts the new
// program and a closed kill switch stays closed until it has reconnected. An orderly stop
// would open it.
func restartService() {
	slog.Info("restarting into the new version")
	time.Sleep(500 * time.Millisecond) // the log line
	os.Exit(75)
}
