package sysutil

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/fatih/color"
)

const (
	binaryPath = "/usr/local/bin/hedioum-tunnel"
	backupPath = "/usr/local/bin/hedioum-tunnel.bak"
	// stagePath is deliberately in the SAME directory as binaryPath so the final
	// swap is an atomic same-filesystem rename (a /tmp staging area risks EXDEV).
	stagePath = "/usr/local/bin/hedioum-tunnel.new"
	repoAPI   = "https://api.github.com/repos/hedioum/Hedioum-Pool-Tunnel/releases/latest"

	minBinarySize    = 1024 * 1024 // sanity floor for a real binary
	downloadAttempts = 3
)

// GitHubRelease represents the structure of the GitHub API response
type GitHubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// SelfUpdate downloads and installs a newer release from GitHub, with retries,
// a semver "is-newer" check, and automatic rollback. When GitHub is unreachable
// (e.g. filtered) it prints the manual path: download the binary and run
// `hedioum-tunnel update --file /path`.
func SelfUpdate(currentVersion string) {
	color.Cyan("[*] Checking for updates...")

	release, err := fetchLatestRelease()
	if err != nil {
		color.Red("[x] Failed to query GitHub: %v", err)
		manualHint()
		return
	}
	if release.TagName == "" || !IsNewer(release.TagName, currentVersion) {
		color.Green("[✓] You are already running the latest version (%s).", currentVersion)
		return
	}

	if runtime.GOOS != "linux" { // releases carry Linux server binaries only
		color.Yellow("[!] %s is available, but self-update works on Linux only.", release.TagName)
		return
	}
	asset := targetAsset()
	url := assetURL(release, asset)
	if url == "" {
		color.Red("[x] Release %s has no '%s' binary.", release.TagName, asset)
		return
	}

	color.Yellow("[*] New version %s found. Downloading (%d attempts)...", release.TagName, downloadAttempts)
	defer os.Remove(stagePath)
	if err := downloadWithRetry(url, stagePath, downloadAttempts); err != nil {
		color.Red("[x] Download failed: %v", err)
		manualHint()
		return
	}
	if !verifyReleaseChecksum(release, asset, stagePath) {
		return
	}
	installStaged(release.TagName)
}

// UpdateFromFile installs a locally-provided binary (the manual fallback when
// GitHub is blocked), using the same backup/rollback flow.
func UpdateFromFile(path string) {
	color.Cyan("[*] Installing from %s ...", path)
	if err := copyFile(path, stagePath); err != nil {
		color.Red("[x] Could not read %s: %v", path, err)
		return
	}
	defer os.Remove(stagePath)
	installStaged("manual:" + path)
}

// fetchLatestRelease queries the GitHub releases API.
func fetchLatestRelease() (*GitHubRelease, error) {
	client := http.Client{Timeout: 8 * time.Second}
	resp, err := client.Get(repoAPI)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("HTTP 403 (likely API rate limit); try later")
		}
		return nil, fmt.Errorf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	var release GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, err
	}
	return &release, nil
}

func targetAsset() string {
	switch runtime.GOARCH {
	case "arm64":
		return "hedioum-tunnel-arm64"
	case "arm": // built with GOARM=7, as the releases are
		return "hedioum-tunnel-armv7"
	}
	return "hedioum-tunnel"
}

func assetURL(release *GitHubRelease, name string) string {
	for _, a := range release.Assets {
		if a.Name == name {
			return a.BrowserDownloadURL
		}
	}
	return ""
}

// downloadWithRetry downloads url to dst directly from GitHub, retrying transient
// failures. No third-party proxy is used.
func downloadWithRetry(url, dst string, attempts int) error {
	var err error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			color.Yellow("[-] Attempt %d failed; retrying...", i)
			time.Sleep(2 * time.Second)
		}
		if err = exec.Command("curl", "-f", "-L", "-s", "-o", dst, url).Run(); err == nil {
			return nil
		}
	}
	return err
}

func manualHint() {
	color.Yellow("    GitHub may be blocked. Download '%s' manually and run:", targetAsset())
	color.HiWhite("      hedioum-tunnel update --file /path/to/%s", targetAsset())
}

// installStaged swaps stagePath into place with backup + restart + health-check +
// rollback. stagePath and binaryPath share a directory, so the swap is atomic.
func installStaged(label string) {
	if st, err := os.Stat(stagePath); err != nil || st.Size() < minBinarySize {
		color.Red("[x] Staged binary missing or too small; aborting update.")
		return
	}
	os.Chmod(stagePath, 0755)

	// What the new version must keep serving, and the unit to restore if it
	// does not (the new binary rewrites the unit below).
	want := listeningNow()
	oldUnit, _ := os.ReadFile(unitPath)

	color.Cyan("[*] Backing up the current binary...")
	if err := os.Rename(binaryPath, backupPath); err != nil {
		color.Red("[x] Failed to create backup: %v", err)
		return
	}
	if err := os.Rename(stagePath, binaryPath); err != nil {
		color.Red("[x] Failed to deploy new binary; rolling back...")
		rollback(oldUnit)
		return
	}
	os.Chmod(binaryPath, 0755)

	// Let the new binary write its own systemd unit (hardening and restart
	// policy change between versions). Older binaries do not know the command;
	// that is fine.
	_ = exec.Command(binaryPath, "reconcile-unit").Run()

	color.Cyan("[*] Restarting daemon...")
	exec.Command("systemctl", "restart", "hedioum.service").Run()
	if !waitHealthy(healthTimeout, want) {
		color.HiRed("[!] New version failed to start or lost a listener (%s); rolling back!", strings.Join(want, ", "))
		rollback(oldUnit)
		return
	}

	os.Remove(backupPath)
	color.Green("\n[✓] Update successful (%s).", label)
}

// verifyReleaseChecksum checks the downloaded asset against the release's
// SHA256SUMS file when the release publishes one. It returns false (and the
// update stops) on a mismatch or when SHA256SUMS exists but cannot be fetched.
// Releases without SHA256SUMS are installed with a warning.
func verifyReleaseChecksum(release *GitHubRelease, asset, path string) bool {
	sumsURL := assetURL(release, "SHA256SUMS")
	if sumsURL == "" {
		color.Yellow("[-] Release %s publishes no SHA256SUMS; the binary is not checksum-verified.", release.TagName)
		return true
	}
	sumsPath := path + ".sums"
	defer os.Remove(sumsPath)
	if err := downloadWithRetry(sumsURL, sumsPath, downloadAttempts); err != nil {
		color.Red("[x] Could not download SHA256SUMS: %v", err)
		return false
	}
	sums, err := os.ReadFile(sumsPath)
	if err != nil {
		color.Red("[x] Could not read SHA256SUMS: %v", err)
		return false
	}
	want, ok := checksumFor(sums, asset)
	if !ok {
		color.Red("[x] SHA256SUMS has no entry for %s.", asset)
		return false
	}
	got, err := fileSHA256(path)
	if err != nil || got != want {
		color.Red("[x] Checksum mismatch for %s (got %s, want %s); not installing.", asset, got, want)
		return false
	}
	color.Green("[✓] SHA-256 verified.")
	return true
}

// checksumFor finds name in a sha256sum-format file ("<hex>  <name>").
func checksumFor(sums []byte, name string) (string, bool) {
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), true
		}
	}
	return "", false
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyFile copies src to dst (used for the manual --file path; handles src on a
// different filesystem than dst).
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// rollback restores the previous binary and restarts the service
// unitPath is the installed systemd unit.
const unitPath = "/etc/systemd/system/hedioum.service"

// rollback restores the previous binary and, when given, the previous unit text
// (the new binary may have rewritten it), then restarts the service.
func rollback(oldUnit []byte) {
	if err := os.Rename(backupPath, binaryPath); err != nil {
		color.Red("[x] FATAL: Rollback failed! Manual intervention required.")
		return
	}
	if len(oldUnit) > 0 {
		if err := os.WriteFile(unitPath, oldUnit, 0644); err != nil {
			color.Red("[x] Could not restore the previous systemd unit: %v", err)
		}
		exec.Command("systemctl", "daemon-reload").Run()
	}
	exec.Command("systemctl", "restart", "hedioum.service").Run()
	color.Yellow("[-] System has been successfully rolled back to the previous version.")
}

// sshdListensOn reports whether sshd's effective config listens on port.
func sshdListensOn(port int) bool {
	dump, err := exec.Command(sshdBinary(), "-T").Output()
	if err != nil {
		return true // unknown: assume yes
	}
	for _, p := range sshdPorts(string(dump)) {
		if p == port {
			return true
		}
	}
	return false
}

// Uninstall safely purges all Hedioum components from the server
func Uninstall() {
	color.Yellow("[*] Stopping and disabling Hedioum service...")
	exec.Command("systemctl", "stop", "hedioum.service").Run()
	exec.Command("systemctl", "disable", "hedioum.service").Run()

	// The helper that updates and restarts the server for the owner's app.
	exec.Command("systemctl", "disable", "--now", "hedioum-admin.path").Run()
	os.Remove("/etc/systemd/system/hedioum-admin.path")
	os.Remove("/etc/systemd/system/hedioum-admin.service")
	// What an unconfirmed update kept: a later install must not take it back.
	os.RemoveAll("/var/lib/hedioum-undo")

	color.Yellow("[*] Removing Systemd service file...")
	os.Remove(unitPath)
	os.Remove(unitPath + ".bak") // left by a unit self-heal
	exec.Command("systemctl", "daemon-reload").Run()

	color.Yellow("[*] Removing binaries and configuration files...")
	os.RemoveAll("/etc/hedioum")
	os.RemoveAll("/var/lib/hedioum") // the replay journal and the legacy-hub record
	os.Remove(binaryPath)
	os.Remove(backupPath)

	color.Yellow("[*] Removing hedioum's sshd drop-ins...")
	ports, err := RemoveSSHDDropIns()
	switch {
	case err != nil:
		color.Red("[!] %v", err)
	case ports != nil:
		color.Green("[✓] sshd drop-ins removed; sshd now listens on %v.", ports)
	}
	if isUFWActive() && !sshdListensOn(2022) { // never remove the way in
		color.Yellow("[*] Removing UFW firewall rule for port 2022...")
		exec.Command("ufw", "delete", "allow", "2022/tcp").Run()
	}

	color.Green("[✓] Hedioum has been completely removed from this system.")
	if ports == nil {
		color.HiRed("IMPORTANT: if you moved SSH during installation, change its port back in '/etc/ssh/sshd_config' yourself.")
	}
	os.Exit(0)
}
