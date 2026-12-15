package sysutil

import "testing"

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
