package client

import (
	"encoding/base64"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

func printed(body, sig []byte) string {
	return "manifest " + base64.StdEncoding.EncodeToString(body) + "\nsignature " + base64.StdEncoding.EncodeToString(sig) + "\n"
}

func TestServerManifest(t *testing.T) {
	r := newReleases(t)
	r.publish("0.12.0", update.ServerLinuxAMD64, []byte("server program"))
	r.publish("0.12.1", update.LinuxAMD64Deb, []byte("no server in it"))
	key, err := update.ParseKey(update.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	base := "https://example.invalid/download/v0.12.0/"
	good := r.signed["0.12.0"]

	b, err := checkServerManifest(printed(good[0], good[1]), key, base, "0.12.0", "x86_64")
	if err != nil {
		t.Fatal(err)
	}
	if b.version != "0.12.0" || b.url != base+"hedioum-0.12.0.pkg" || len(b.sum) != 64 {
		t.Fatalf("got %+v", b)
	}

	tampered := []byte(strings.Replace(string(good[0]), "0.12.0", "0.12.9", 1))
	other := r.signed["0.12.1"]
	for name, c := range map[string]struct {
		out, version, arch string
		want               error // nil: any error
	}{
		"not released":      {"missing\n", "0.12.0", "x86_64", errNotReleased},
		"offline":           {"offline\n", "0.12.0", "x86_64", nil},
		"no signature":      {"nosignature\n", "0.12.0", "x86_64", nil},
		"nothing":           {"", "0.12.0", "x86_64", nil},
		"tampered":          {printed(tampered, good[1]), "0.12.0", "x86_64", nil},
		"bad base64":        {"manifest !!!\nsignature " + base64.StdEncoding.EncodeToString(good[1]) + "\n", "0.12.0", "x86_64", nil},
		"another release":   {printed(other[0], other[1]), "0.12.0", "x86_64", nil},
		"no server in it":   {printed(other[0], other[1]), "0.12.1", "x86_64", nil},
		"other processor":   {printed(good[0], good[1]), "0.12.0", "aarch64", nil},
		"unknown processor": {printed(good[0], good[1]), "0.12.0", "mips", nil},
		"swapped signature": {printed(good[0], other[1]), "0.12.0", "x86_64", nil},
	} {
		_, err := checkServerManifest(c.out, key, base, c.version, c.arch)
		if err == nil || (c.want != nil && !errors.Is(err, c.want)) || (c.want == nil && errors.Is(err, errNotReleased)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The script the server runs, against a stand-in for GitHub.
func TestFetchManifestScript(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	r := newReleases(t)
	r.publish("0.12.0", update.ServerLinuxAMD64, []byte("server program"))
	key, _ := update.ParseKey(update.PublicKey)
	run := func(v string) string {
		base := r.srv.URL + "/download/v" + v + "/"
		out, err := exec.Command("sh", "-c", "BASE='"+base+"'\n"+fetchManifest).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	if _, err := checkServerManifest(run("0.12.0"), key, "x/", "0.12.0", "x86_64"); err != nil {
		t.Fatal(err)
	}
	if _, err := checkServerManifest(run("0.13.0"), key, "x/", "0.13.0", "x86_64"); !errors.Is(err, errNotReleased) {
		t.Fatalf("an unreleased version: %v", err)
	}
}
