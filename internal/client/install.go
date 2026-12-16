package client

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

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
