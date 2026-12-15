//go:build linux && !android

package client

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func tarGz(t *testing.T, entries ...tar.Header) string {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		body := []byte("#!/bin/sh\n")
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(body)
		}
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(t.TempDir(), "x.tar.gz")
	os.WriteFile(p, b.Bytes(), 0o600)
	return p
}

func TestUnpack(t *testing.T) {
	dir := func(n string) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeDir, Mode: 0o755} }
	file := func(n string, mode int64) tar.Header { return tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: mode} }
	dst := filepath.Join(t.TempDir(), "tar")
	script, err := unpack(tarGz(t, dir("h/"), file("h/install.sh", 0o4755), dir("h/usr/bin/"), file("h/usr/bin/x", 0o755)), dst)
	if err != nil {
		t.Fatal(err)
	}
	if script != filepath.Join(dst, "h", "install.sh") {
		t.Fatal(script)
	}
	if fi, _ := os.Stat(script); fi.Mode().Perm() != 0o755 || fi.Mode()&os.ModeSetuid != 0 {
		t.Fatalf("mode %v", fi.Mode())
	}
	for name, entries := range map[string][]tar.Header{
		"escape":   {dir("h/"), file("h/install.sh", 0o755), file("h/../../x", 0o644)},
		"absolute": {file("/etc/x", 0o644)},
		"two tops": {file("h/install.sh", 0o755), file("g/x", 0o644)},
		"symlink":  {file("h/install.sh", 0o755), {Name: "h/l", Typeflag: tar.TypeSymlink, Linkname: "/etc"}},
		"hardlink": {file("h/install.sh", 0o755), {Name: "h/l", Typeflag: tar.TypeLink, Linkname: "h/install.sh"}},
		"device":   {file("h/install.sh", 0o755), {Name: "h/d", Typeflag: tar.TypeChar}},
		"script":   {file("h/other", 0o755)},
		"twice":    {file("h/install.sh", 0o755), file("h/install.sh", 0o755)},
	} {
		if _, err := unpack(tarGz(t, entries...), dst); err == nil {
			t.Errorf("%s: unpacked", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "x")); err == nil {
		t.Fatal("wrote outside")
	}
}
