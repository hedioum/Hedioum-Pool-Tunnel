package mimic

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The decoys name the server software and the distribution (Apache's Server
// header, the MySQL version, the Postfix and Dovecot greetings). These must fit
// the host they run on: the SSH mimic mirrors the real sshd banner, which names
// the real OS, and a probe that sees "OpenSSH_9.6p1 Ubuntu-3ubuntu13" next to
// "Apache/2.4.29 (Ubuntu)" (18.04) has found a mismatch no real server shows.
// So the versions come from the host: the package manager's candidate version
// (what `apt install apache2` would install today), else a table by release.

// hostOS describes the distribution the foreign runs on.
type hostOS struct {
	id        string // os-release ID: ubuntu, debian, rhel, rocky, ...
	versionID string // os-release VERSION_ID: 24.04, 12, 9.4, ...
	apache    string // Apache version for the Server header ("" = unknown)
	mysql     string // MySQL version string as the server reports it ("" = unknown)
}

// osReleasePath and aptCandidate are variables so tests can replace them.
var (
	osReleasePath = "/etc/os-release"
	aptCandidate  = aptCandidateVersion
)

var hostInfo = sync.OnceValue(func() hostOS { return detectHost(osReleasePath) })

func detectHost(path string) hostOS {
	var h hostOS
	if b, err := os.ReadFile(path); err == nil {
		h.id, h.versionID = parseOSRelease(b)
	}
	switch distroFamily(h.id) {
	case "ubuntu", "debian":
		if v := aptCandidate("apache2"); v != "" {
			h.apache = upstreamVersion(v, 3)
		}
		for _, pkg := range []string{"mysql-server", "mysql-server-8.0"} {
			if v := aptCandidate(pkg); v != "" {
				h.mysql = mysqlReportedVersion(v)
				break
			}
		}
	}
	if h.apache == "" {
		h.apache = apacheByRelease(h.id, h.versionID)
	}
	if h.mysql == "" {
		h.mysql = mysqlByRelease(h.id, h.versionID)
	}
	return h
}

// parseOSRelease returns ID and VERSION_ID of an os-release file.
func parseOSRelease(b []byte) (id, version string) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			id = strings.ToLower(v)
		case "VERSION_ID":
			version = v
		}
	}
	return id, version
}

// distroFamily maps an os-release ID to the family whose packages it uses.
func distroFamily(id string) string {
	switch id {
	case "ubuntu", "debian":
		return id
	case "rhel", "rocky", "almalinux", "centos", "ol":
		return "rhel"
	}
	return ""
}

// aptCandidateVersion asks apt for the version `apt install pkg` would install.
// A slow apt (a lock, a busy disk) gives up after 5 s; the context kills it, so nothing
// touches the command from another goroutine while it starts.
func aptCandidateVersion(pkg string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "apt-cache", "policy", pkg)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second // a child that keeps the output open does not hold us
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		return ""
	}
	return parseAptCandidate(out)
}

func parseAptCandidate(out []byte) string {
	m := regexp.MustCompile(`(?m)^\s*Candidate:\s*(\S+)`).FindSubmatch(out)
	if m == nil || string(m[1]) == "(none)" {
		return ""
	}
	return string(m[1])
}

// upstreamVersion strips the epoch and the packaging revision of a Debian
// package version and keeps n numeric parts: "1:2.4.58-1ubuntu8.5" -> "2.4.58".
func upstreamVersion(v string, n int) string {
	if _, after, ok := strings.Cut(v, ":"); ok {
		v = after
	}
	v, _, _ = strings.Cut(v, "-")
	v, _, _ = strings.Cut(v, "+")
	parts := strings.Split(v, ".")
	if len(parts) < n {
		return ""
	}
	for _, p := range parts[:n] {
		if _, err := strconv.Atoi(p); err != nil {
			return ""
		}
	}
	return strings.Join(parts[:n], ".")
}

// mysqlReportedVersion turns Ubuntu's mysql-server package version into the
// version string mysqld reports: "8.0.36-0ubuntu0.22.04.1" stays, and an
// upstream part with a fourth number ("8.4.13.1-0ubuntu0.26.04.1") keeps three.
func mysqlReportedVersion(pkg string) string {
	up := upstreamVersion(pkg, 3)
	if up == "" {
		return ""
	}
	if _, rev, ok := strings.Cut(pkg, "-"); ok && strings.Contains(rev, "ubuntu") {
		return up + "-" + rev
	}
	return up
}

// apacheByRelease is the Apache version of a release's archive, used when apt
// cannot be asked. An unknown newer release gets the newest known version.
func apacheByRelease(id, version string) string {
	tables := map[string][][2]string{
		"ubuntu": {{"18.04", "2.4.29"}, {"20.04", "2.4.41"}, {"22.04", "2.4.52"}, {"24.04", "2.4.58"}, {"24.10", "2.4.62"}, {"25.04", "2.4.63"}, {"26.04", "2.4.66"}},
		"debian": {{"10", "2.4.38"}, {"11", "2.4.62"}, {"12", "2.4.62"}, {"13", "2.4.65"}},
		"rhel":   {{"8", "2.4.37"}, {"9", "2.4.62"}, {"10", "2.4.63"}},
	}
	return byRelease(tables[distroFamily(id)], version)
}

// mysqlByRelease is the MySQL version string of a release, when apt cannot be
// asked. Off Ubuntu, Oracle's own packages report the bare version.
func mysqlByRelease(id, version string) string {
	switch distroFamily(id) {
	case "ubuntu":
		v := byRelease([][2]string{{"18.04", "5.7.42"}, {"20.04", "8.0.42"}, {"22.04", "8.0.42"}, {"24.04", "8.0.42"}, {"26.04", "8.4.7"}}, version)
		if v == "" || version == "" {
			return ""
		}
		return v + "-0ubuntu0." + version + ".1"
	case "debian", "rhel":
		return "8.0.42"
	}
	return ""
}

// byRelease returns the value of the newest release in table not newer than
// version (by numeric compare), the newest entry for a newer release, and ""
// for an empty version or table.
func byRelease(table [][2]string, version string) string {
	if len(table) == 0 || version == "" {
		return ""
	}
	best := ""
	for _, row := range table {
		if compareVersions(row[0], version) <= 0 {
			best = row[1]
		}
	}
	if best == "" {
		return table[0][1]
	}
	return best
}

// compareVersions compares dotted numeric versions ("24.04" < "24.10" < "26.04").
func compareVersions(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) || i < len(bs); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// distroTag is how Apache names the distribution in its Server header.
func (h hostOS) apacheTag() string {
	switch h.id {
	case "ubuntu":
		return "Ubuntu"
	case "debian":
		return "Debian"
	case "rhel":
		return "Red Hat Enterprise Linux"
	case "rocky":
		return "Rocky Linux"
	case "almalinux":
		return "AlmaLinux"
	case "centos":
		return "CentOS Stream"
	case "ol":
		return "Oracle Linux Server"
	}
	return ""
}

// apacheServer is the Server header of the host's Apache, or "" when the host
// is not a known distribution.
func (h hostOS) apacheServer() string {
	if h.apache == "" || h.apacheTag() == "" {
		return ""
	}
	return "Apache/" + h.apache + " (" + h.apacheTag() + ")"
}

// postfixTag and dovecotTag are the distribution tags of the stock greetings:
// "ESMTP Postfix (Ubuntu)", "ESMTP Postfix (Debian/GNU)", plain "ESMTP Postfix"
// on RHEL; "Dovecot (Ubuntu) ready.", "Dovecot (Debian) ready.", "Dovecot ready.".
func (h hostOS) postfixTag() string {
	switch distroFamily(h.id) {
	case "debian":
		return " (Debian/GNU)"
	case "rhel":
		return ""
	}
	return " (Ubuntu)"
}

func (h hostOS) dovecotTag() string {
	switch distroFamily(h.id) {
	case "debian":
		return " (Debian)"
	case "rhel":
		return ""
	}
	return " (Ubuntu)"
}

// DetectHost reads the host's distribution and package versions now, so the
// first probe does not wait for apt. It returns what the decoys will show.
func DetectHost() (apache, mysql string) {
	h := hostInfo()
	return h.apacheServer(), h.mysql
}
