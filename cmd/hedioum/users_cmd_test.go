package main

import (
	"strings"
	"testing"
)

func TestParseQuota(t *testing.T) {
	for in, want := range map[string]int64{
		"none": 0, "0": 0, "": 0, "500M": 500 << 20, "50G": 50 << 30, "50GB": 50 << 30,
		"50GiB": 50 << 30, "1.5T": 3 << 39, "10k": 10 << 10,
	} {
		if got, err := parseQuota(in); err != nil || got != want {
			t.Errorf("parseQuota(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"50", "G", "-5G", "lots", "1e30T"} {
		if _, err := parseQuota(bad); err == nil {
			t.Errorf("parseQuota(%q) accepted", bad)
		}
	}
}

func TestQRArt(t *testing.T) {
	art, err := qrArt("eyJ2IjoyLCJpcCI6IjEuMi4zLjQifQ")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(art, "\n"), "\n")
	if len(lines) < 10 || len([]rune(lines[0])) < 20 {
		t.Fatalf("QR art too small: %d lines", len(lines))
	}
}
