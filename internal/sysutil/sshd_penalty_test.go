package sysutil

import (
	"strings"
	"testing"
)

func TestSSHDNeedsLoopbackExempt(t *testing.T) {
	cases := []struct {
		dump string
		want bool
	}{
		// OpenSSH 10 defaults (seen on Ubuntu 25.10).
		{"port 22\npersourcepenalties crash:90.000000 authfail:5.000000 noauth:1.000000\npersourcepenaltyexemptlist none\n", true},
		{"persourcepenalties crash:90 noauth:1\npersourcepenaltyexemptlist 127.0.0.1/32,::1/128\n", false},
		{"persourcepenalties no\npersourcepenaltyexemptlist none\n", false},
		// OpenSSH 10.x prints the keywords in their config spelling.
		{"Port 22\nPerSourcePenaltyExemptList none\nPerSourcePenalties crash:90.000000 noauth:1.000000\n", true},
		// OpenSSH before 9.8: no such keywords.
		{"port 22\nmaxstartups 10:30:100\n", false},
	}
	for i, c := range cases {
		if got := sshdNeedsLoopbackExempt(c.dump); got != c.want {
			t.Errorf("case %d: got %v, want %v", i, got, c.want)
		}
	}
}

// TestMergedExemptListKeepsAdminEntries: the drop-in is read first, so it must
// carry the admin's own exempt list besides loopback.
func TestMergedExemptListKeepsAdminEntries(t *testing.T) {
	st := parseSSHDPenalties("PerSourcePenalties crash:90\nPerSourcePenaltyExemptList 203.0.113.0/24,2001:db8::/32\n")
	if got := mergedExemptList(st.exempt); got != "203.0.113.0/24,2001:db8::/32,127.0.0.1/32,::1/128" {
		t.Fatalf("merged list %q", got)
	}
	if got := mergedExemptList(parseSSHDPenalties("persourcepenaltyexemptlist none\n").exempt); got != "127.0.0.1/32,::1/128" {
		t.Fatalf("merged list without an admin list %q", got)
	}
}

func TestSSHDPasswordWarning(t *testing.T) {
	cases := []struct {
		dump, want string
	}{
		{"PasswordAuthentication yes\nPermitRootLogin yes\n", "root"},
		{"passwordauthentication yes\npermitrootlogin prohibit-password\n", "accepts passwords"},
		{"passwordauthentication no\nkbdinteractiveauthentication yes\npermitrootlogin without-password\n", "accepts passwords"},
		{"passwordauthentication no\nkbdinteractiveauthentication no\npermitrootlogin yes\n", ""},
	}
	for i, c := range cases {
		w := parseSSHDPenalties(c.dump).passwordWarning()
		if (c.want == "") != (w == "") || !strings.Contains(w, c.want) {
			t.Errorf("case %d: warning %q, want one containing %q", i, w, c.want)
		}
	}
}
