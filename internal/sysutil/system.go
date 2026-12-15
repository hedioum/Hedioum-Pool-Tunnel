package sysutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/firewall"
)

// GetPublicIPv4 safely resolves the server's public IPv4 address, forcing v4 transport
func GetPublicIPv4() (string, error) {
	// Force IPv4 dialer to prevent IPv6 leakage
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		DualStack: false,
	}

	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		},
	}

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: transport,
	}

	resp, err := client.Get("https://api.ipify.org")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	ip, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	return string(ip), nil
}

// GetPublicIPv6 resolves the server's public IPv6 address, forcing v6 transport.
// Returns an error (not a value) when the host has no usable global IPv6.
func GetPublicIPv6() (string, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp6", addr)
		},
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: transport}

	resp, err := client.Get("https://api6.ipify.org")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	ip, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ip)), nil
}

// sshd paths; variables so tests can point them at a temp dir.
var (
	sshdConfigPath = "/etc/ssh/sshd_config"
	sshdDropInDir  = "/etc/ssh/sshd_config.d"
)

const sshdDropInName = "00-hedioum-port.conf"

// ChangeSSHPort moves the real sshd to newPort without risking a lockout:
//
//   - active Port lines in sshd_config are commented out (commented lines are
//     left alone); the new port goes into a drop-in when sshd_config includes
//     sshd_config.d, otherwise into sshd_config;
//   - on SELinux-enforcing hosts the port is labelled ssh_port_t first;
//   - `sshd -t` must accept the result and `sshd -T` must list only the new
//     port (another drop-in may also set Port);
//   - after the restart the new port must answer with an SSH banner.
//
// Any failure restores the previous files and restarts sshd on them.
func ChangeSSHPort(newPort string) error {
	port, err := strconv.Atoi(newPort)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("invalid SSH port %q", newPort)
	}
	content, err := os.ReadFile(sshdConfigPath)
	if err != nil {
		return fmt.Errorf("failed to read sshd_config: %w", err)
	}
	backupPath := fmt.Sprintf("%s.bak.%d", sshdConfigPath, time.Now().Unix())
	if err := os.WriteFile(backupPath, content, 0600); err != nil {
		return fmt.Errorf("failed to create backup: %w", err)
	}
	if err := labelSELinuxPort(port); err != nil {
		return err
	}

	dropIn := filepath.Join(sshdDropInDir, sshdDropInName)
	oldDropIn, dropInErr := os.ReadFile(dropIn)
	restore := func() {
		_ = os.WriteFile(sshdConfigPath, content, 0644)
		if dropInErr == nil {
			_ = os.WriteFile(dropIn, oldDropIn, 0644)
		} else {
			_ = os.Remove(dropIn)
		}
	}

	newMain, useDropIn := rewriteSSHDPort(string(content), port)
	if useDropIn {
		if err := os.MkdirAll(sshdDropInDir, 0755); err != nil {
			return fmt.Errorf("create %s: %w", sshdDropInDir, err)
		}
		if err := os.WriteFile(dropIn, []byte(fmt.Sprintf("# Written by hedioum-tunnel: the real sshd moved off :22.\nPort %d\n", port)), 0644); err != nil {
			restore()
			return fmt.Errorf("write %s: %w", dropIn, err)
		}
	}
	if err := os.WriteFile(sshdConfigPath, []byte(newMain), 0644); err != nil {
		restore()
		return fmt.Errorf("failed to write new sshd_config: %w", err)
	}

	sshd := sshdBinary()
	if out, err := exec.Command(sshd, "-t").CombinedOutput(); err != nil {
		restore()
		return fmt.Errorf("sshd -t rejected the new config (restored): %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command(sshd, "-T").Output(); err == nil {
		if ports := sshdPorts(string(out)); len(ports) != 1 || ports[0] != port {
			restore()
			return fmt.Errorf("sshd would listen on ports %v, not only %d (another file under %s sets Port?); restored", ports, port, sshdDropInDir)
		}
	}

	// Modern Ubuntu: ssh.socket would keep port 22 bound by systemd.
	_ = exec.Command("systemctl", "stop", "ssh.socket").Run()
	_ = exec.Command("systemctl", "disable", "ssh.socket").Run()
	_ = exec.Command("systemctl", "enable", "ssh.service").Run()
	_ = exec.Command("systemctl", "enable", "sshd.service").Run()

	// Open the new SSH (decoy) port on whatever firewall the host runs, so the
	// admin keeps a way in if the mimic ever stops.
	switch backend, fwErr := firewall.EnsurePortOpen(port); {
	case fwErr != nil:
		color.Red("[!] Warning: could not open %d/tcp via %s automatically: %v", port, backend, fwErr)
		color.Red("    Please allow %d/tcp manually so you can still reach SSH.", port)
	case backend == "none":
		color.HiBlack("[i] No active host firewall; %d/tcp needs no rule.", port)
	default:
		color.Green("[✓] Opened %d/tcp via %s.", port, backend)
	}

	if err := restartSSHD(); err != nil || !sshAnswers(port, 5*time.Second) {
		restore()
		_ = restartSSHD()
		if err == nil {
			err = fmt.Errorf("no SSH banner on port %d", port)
		}
		return fmt.Errorf("sshd did not come up on port %d (previous config restored): %w", port, err)
	}
	return nil
}

// rewriteSSHDPort comments out the active Port lines of an sshd_config and
// reports whether the new port belongs in a drop-in (the file includes
// sshd_config.d). Otherwise the Port line is appended to the returned text.
func rewriteSSHDPort(content string, port int) (string, bool) {
	active := regexp.MustCompile(`(?mi)^[ \t]*Port[ \t]+\S+`)
	out := active.ReplaceAllStringFunc(content, func(l string) string {
		return "#" + strings.TrimLeft(l, " \t") + " # disabled by hedioum-tunnel"
	})
	include := regexp.MustCompile(`(?mi)^[ \t]*Include[ \t]+\S*sshd_config\.d/`)
	if include.MatchString(out) {
		return out, true
	}
	line := fmt.Sprintf("Port %d\n", port)
	// Port is a global keyword: it must come before the first Match block, or
	// sshd -t refuses the file.
	match := regexp.MustCompile(`(?mi)^[ \t]*Match[ \t]`)
	if loc := match.FindStringIndex(out); loc != nil {
		return out[:loc[0]] + line + out[loc[0]:], false
	}
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out + line, false
}

// sshdPorts parses the "port N" lines of `sshd -T`.
func sshdPorts(dump string) []int {
	var ports []int
	for _, l := range strings.Split(dump, "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && strings.EqualFold(f[0], "port") { // "Port" on OpenSSH 10
			if p, err := strconv.Atoi(f[1]); err == nil {
				ports = append(ports, p)
			}
		}
	}
	return ports
}

func sshdBinary() string {
	if p, err := exec.LookPath("sshd"); err == nil {
		return p
	}
	return "/usr/sbin/sshd"
}

// restartSSHD restarts the SSH service under its Debian or RHEL name.
func restartSSHD() error {
	if err := exec.Command("systemctl", "restart", "ssh").Run(); err == nil {
		return nil
	}
	return exec.Command("systemctl", "restart", "sshd").Run()
}

// sshAnswers waits for an SSH banner on the local port.
func sshAnswers(port int, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second); err == nil {
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			buf := make([]byte, 4)
			_, rerr := io.ReadFull(c, buf)
			c.Close()
			if rerr == nil && string(buf) == "SSH-" {
				return true
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// labelSELinuxPort allows sshd to bind port on an SELinux-enforcing host. It
// fails (before anything is changed) when SELinux enforces and semanage is
// missing, since sshd would then not start on the new port.
func labelSELinuxPort(port int) error {
	out, err := exec.Command("getenforce").Output()
	if err != nil || strings.TrimSpace(string(out)) != "Enforcing" {
		return nil
	}
	if _, err := exec.LookPath("semanage"); err != nil {
		return fmt.Errorf("SELinux is enforcing and semanage is missing (install policycoreutils-python-utils); sshd could not bind port %d", port)
	}
	p := strconv.Itoa(port)
	if exec.Command("semanage", "port", "-a", "-t", "ssh_port_t", "-p", "tcp", p).Run() == nil {
		return nil
	}
	if out, err := exec.Command("semanage", "port", "-m", "-t", "ssh_port_t", "-p", "tcp", p).CombinedOutput(); err != nil {
		return fmt.Errorf("semanage could not label port %d for sshd: %v: %s", port, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// isUFWActive checks if the Uncomplicated Firewall is running
func isUFWActive() bool {
	out, err := exec.Command("ufw", "status").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), "Status: active")
}

// GenerateSecureToken creates a 32-character random hex string for authentication
func GenerateSecureToken() string {
	bytes := make([]byte, 16)
	// crypto/rand.Read does not fail on supported platforms (Go 1.24+ panics
	// instead); never fall back to a fixed token.
	_, _ = rand.Read(bytes)
	return hex.EncodeToString(bytes)
}
