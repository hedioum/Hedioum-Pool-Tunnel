package mimic

import "testing"

// TestRegistry: the table the hub, egress and CLI share is complete and
// consistent with the v0.11 behaviour it replaced.
func TestRegistry(t *testing.T) {
	want := map[string]struct {
		fam  Family
		port int
		rank int
	}{
		"ssh": {FamilySSH, 22, 5}, "tls": {FamilyTLS, 443, 0}, "https-alt": {FamilyTLS, 8443, 1},
		"smtp": {FamilySTARTTLS, 587, 3}, "imap": {FamilySTARTTLS, 143, 3},
		"smtps": {FamilyTLS, 465, 2}, "imaps": {FamilyTLS, 993, 2}, "directadmin": {FamilyTLS, 2222, 2},
		"docker": {FamilyTLS, 5000, 2}, "grafana": {FamilyTLS, 3000, 2}, "prometheus": {FamilyTLS, 9090, 2},
		"cpanel": {FamilyTLS, 2083, 2}, "whm": {FamilyTLS, 2087, 2}, "webmail": {FamilyTLS, 2096, 2},
		"postgres": {FamilySTARTTLS, 5432, 4}, "mysql": {FamilySTARTTLS, 3306, 4},
	}
	if len(TypeNames()) != len(want) {
		t.Fatalf("%d types, want %d", len(TypeNames()), len(want))
	}
	for name, w := range want {
		ti, ok := LookupType(name)
		if !ok || ti.Family != w.fam || ti.DefaultPort != w.port || ti.DialRank != w.rank {
			t.Errorf("%s: %+v", name, ti)
		}
	}
	if _, ok := LookupType("nope"); ok {
		t.Fatal("unknown type found")
	}
}
