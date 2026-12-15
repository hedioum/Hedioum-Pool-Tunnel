package client

import (
	"strings"
	"testing"
)

func TestInstalledVersion(t *testing.T) {
	for line, want := range map[string]string{
		"hedioum-tunnel v0.11.1 (commit abc, built 2026-01-01, linux/amd64)": "0.11.1",
		"hedioum-tunnel 0.12.0-beta.2 (commit unknown)":                      "0.12.0-beta.2",
		"":                                     "",
		"[x] Unknown command \"version\"":      "",
		"hedioum-tunnel v1.2 (commit 1.2.3.4)": "",
	} {
		if got := installedVersion(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
	base := freshServer + "config e30=\n"
	for out, want := range map[string]bool{
		base + "installed hedioum-tunnel v0.10.9 (commit x)\n":         true,
		base + "installed hedioum-tunnel v" + serverVersion + " (x)\n": false,
		base + "installed hedioum-tunnel v99.0.0 (x)\n":                false,
		base + "installed \n": false,
	} {
		v, err := parseSurvey(out)
		if err != nil {
			t.Fatal(err)
		}
		if v.outdated() != want {
			t.Errorf("%q: outdated %v", out[strings.LastIndex(out[:len(out)-1], "\n")+1:], v.outdated())
		}
	}
}
