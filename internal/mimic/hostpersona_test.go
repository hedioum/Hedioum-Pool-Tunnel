package mimic

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectHost(t *testing.T) {
	defer func(f func(string) string) { aptCandidate = f }(aptCandidate)
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "os-release")
		if err := os.WriteFile(p, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	apt := map[string]string{}
	aptCandidate = func(pkg string) string { return apt[pkg] }

	// apt knows the candidates: they win.
	apt["apache2"] = "2.4.58-1ubuntu8.5"
	apt["mysql-server"] = "8.0.43-0ubuntu0.24.04.2"
	h := detectHost(write("NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n"))
	if h.apacheServer() != "Apache/2.4.58 (Ubuntu)" || h.mysql != "8.0.43-0ubuntu0.24.04.2" {
		t.Fatalf("ubuntu with apt: %q %q", h.apacheServer(), h.mysql)
	}
	if smtp := "ESMTP Postfix" + h.postfixTag(); smtp != "ESMTP Postfix (Ubuntu)" {
		t.Fatal(smtp)
	}
	apt["mysql-server"] = "8.4.13.1-0ubuntu0.26.04.1"
	if h := detectHost(write("ID=ubuntu\nVERSION_ID=26.04\n")); h.mysql != "8.4.13-0ubuntu0.26.04.1" {
		t.Fatalf("mysql 8.4: %q", h.mysql)
	}

	// No apt answers: the release table, the newest entry for a newer release.
	apt = map[string]string{}
	if h := detectHost(write("ID=ubuntu\nVERSION_ID=\"22.04\"\n")); h.apacheServer() != "Apache/2.4.52 (Ubuntu)" || h.mysql != "8.0.42-0ubuntu0.22.04.1" {
		t.Fatalf("ubuntu 22.04 table: %q %q", h.apacheServer(), h.mysql)
	}
	if h := detectHost(write("ID=ubuntu\nVERSION_ID=\"30.04\"\n")); h.apacheServer() != "Apache/2.4.66 (Ubuntu)" {
		t.Fatalf("newer ubuntu: %q", h.apacheServer())
	}
	h = detectHost(write("ID=debian\nVERSION_ID=\"12\"\n"))
	if h.apacheServer() != "Apache/2.4.62 (Debian)" || h.postfixTag() != " (Debian/GNU)" || h.dovecotTag() != " (Debian)" {
		t.Fatalf("debian: %q %q %q", h.apacheServer(), h.postfixTag(), h.dovecotTag())
	}
	if h := detectHost(write("ID=\"rocky\"\nVERSION_ID=\"9.4\"\n")); h.apacheServer() != "Apache/2.4.62 (Rocky Linux)" || h.postfixTag() != "" {
		t.Fatalf("rocky: %q", h.apacheServer())
	}
	// Unknown OS: no host value, the callers fall back to an Ubuntu version.
	if h := detectHost(filepath.Join(dir, "missing")); h.apacheServer() != "" || h.mysql != "" {
		t.Fatalf("unknown host: %+v", h)
	}
}

func TestParseAptCandidate(t *testing.T) {
	out := []byte("apache2:\n  Installed: (none)\n  Candidate: 2.4.66-2ubuntu2.10\n  Version table:\n")
	if got := parseAptCandidate(out); got != "2.4.66-2ubuntu2.10" {
		t.Fatal(got)
	}
	if got := parseAptCandidate([]byte("x:\n  Installed: (none)\n  Candidate: (none)\n")); got != "" {
		t.Fatal(got)
	}
	if got := upstreamVersion("1:2.4.58-1ubuntu8.5", 3); got != "2.4.58" {
		t.Fatal(got)
	}
}
