package sysutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/firewall"
)

// The SSH mimic hands strangers to the real sshd from 127.0.0.1. OpenSSH 9.8
// and later penalize a source address whose connections never try to
// authenticate (PerSourcePenalties noauth), and every probe the mimic forwards
// counts against 127.0.0.1: after a few, sshd drops all forwarded connections
// at once, so the mimic port closes right after its banner, unlike any real
// sshd. Exempting loopback keeps the decoy a real sshd. Penalties for
// addresses that reach sshd directly are unchanged.

const sshdPenaltyDropIn = "00-hedioum-decoy.conf"

var loopbackExempt = []string{"127.0.0.1/32", "::1/128"}

// sshdPenaltyState is what an `sshd -T` dump says about per-source penalties.
type sshdPenaltyState struct {
	penalties bool     // PerSourcePenalties is on
	exempt    []string // PerSourcePenaltyExemptList (nil = none)
	passwords bool     // a password can log in (PasswordAuthentication or keyboard-interactive)
	rootPass  bool     // ... and root may log in with one
}

func parseSSHDPenalties(dump string) sshdPenaltyState {
	var st sshdPenaltyState
	permitRoot := ""
	for _, l := range strings.Split(dump, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch strings.ToLower(f[0]) { // OpenSSH 10 prints "PerSourcePenalties"
		case "persourcepenalties":
			st.penalties = f[1] != "no"
		case "persourcepenaltyexemptlist":
			if f[1] != "none" {
				st.exempt = strings.Split(f[1], ",")
			}
		case "passwordauthentication", "kbdinteractiveauthentication":
			st.passwords = st.passwords || f[1] == "yes"
		case "permitrootlogin":
			permitRoot = f[1]
		}
	}
	st.rootPass = st.passwords && permitRoot == "yes"
	return st
}

func (st sshdPenaltyState) passwordWarning() string {
	switch {
	case st.rootPass:
		return "sshd lets root log in with a password; strangers sent to sshd by the SSH mimic all come from 127.0.0.1, so sshd's per-address penalties cannot slow a password guesser. Use keys (PasswordAuthentication no, PermitRootLogin prohibit-password)."
	case st.passwords:
		return "sshd accepts passwords; strangers sent to sshd by the SSH mimic all come from 127.0.0.1, so sshd's per-address penalties cannot slow a password guesser. Use keys (PasswordAuthentication no)."
	}
	return ""
}

// SSHDPasswordWarning returns the warning ExemptLoopbackFromSSHDPenalties gives
// when sshd accepts passwords, or "".
func SSHDPasswordWarning() string {
	dump, err := exec.Command(sshdBinary(), "-T").Output()
	if err != nil {
		return ""
	}
	return parseSSHDPenalties(string(dump)).passwordWarning()
}

func (st sshdPenaltyState) exemptsLoopback() bool {
	for _, e := range st.exempt {
		if strings.HasPrefix(e, "127.") || e == "::1" || e == "::1/128" {
			return true
		}
	}
	return false
}

// sshdNeedsLoopbackExempt reports, from an `sshd -T` dump, whether sshd has
// per-source penalties and does not yet exempt 127.0.0.1.
func sshdNeedsLoopbackExempt(dump string) bool {
	st := parseSSHDPenalties(dump)
	return st.penalties && !st.exemptsLoopback()
}

// mergedExemptList is the admin's own list plus loopback.
func mergedExemptList(admin []string) string {
	out := append([]string(nil), admin...)
	for _, l := range loopbackExempt {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return strings.Join(out, ",")
}

// ExemptLoopbackFromSSHDPenalties keeps a drop-in exempting 127.0.0.1 and ::1
// from sshd's per-source penalties, when sshd has them and the config includes
// sshd_config.d. The drop-in carries the admin's own PerSourcePenaltyExemptList
// too (sshd takes the first value it reads, and ours is read first). It checks
// the result with `sshd -t` (removing the drop-in on failure) and reloads sshd.
// It reports whether it changed anything, and a warning when sshd accepts
// passwords: every stranger the mimic forwards comes from loopback, so sshd
// cannot penalize a password guesser by address any more.
func ExemptLoopbackFromSSHDPenalties() (changed bool, warning string, err error) {
	sshd := sshdBinary()
	path := filepath.Join(sshdDropInDir, sshdPenaltyDropIn)
	old, _ := os.ReadFile(path)
	// Read the admin's own settings with our drop-in out of the way.
	if old != nil {
		if err := os.Rename(path, path+".off"); err != nil {
			return false, "", err
		}
	}
	restore := func() {
		if old != nil {
			_ = os.Rename(path+".off", path)
		}
	}
	dump, derr := exec.Command(sshd, "-T").Output()
	if derr != nil {
		restore()
		return false, "", nil
	}
	st := parseSSHDPenalties(string(dump))
	warning = st.passwordWarning()
	if !st.penalties || st.exemptsLoopback() {
		// Not needed (no penalties, or the admin exempts loopback already).
		if old != nil {
			_ = os.Remove(path + ".off")
			reloadSSHD()
			return true, warning, nil
		}
		return false, warning, nil
	}
	main, err := os.ReadFile(sshdConfigPath)
	if err != nil {
		restore()
		return false, warning, err
	}
	if !regexp.MustCompile(`(?mi)^[ \t]*Include[ \t]+\S*sshd_config\.d/`).Match(main) {
		restore()
		return false, warning, errors.New("sshd_config does not include sshd_config.d; add 'PerSourcePenaltyExemptList 127.0.0.1/32,::1/128' before any Match block yourself")
	}
	body := "# Written by hedioum-tunnel: the SSH mimic forwards strangers to this sshd from\n" +
		"# loopback; without this, sshd's PerSourcePenalties would soon drop them all.\n" +
		"# Your own exempt list, if any, is kept here: edit it in your file, not here.\n" +
		"PerSourcePenaltyExemptList " + mergedExemptList(st.exempt) + "\n"
	if string(old) == body {
		restore()
		return false, warning, nil
	}
	_ = os.Remove(path + ".off")
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		return false, warning, err
	}
	if out, err := exec.Command(sshd, "-t").CombinedOutput(); err != nil {
		_ = os.Remove(path)
		return false, warning, fmt.Errorf("sshd -t rejected the exemption (removed): %v: %s", err, strings.TrimSpace(string(out)))
	}
	if dump, err := exec.Command(sshd, "-T").Output(); err == nil && sshdNeedsLoopbackExempt(string(dump)) {
		_ = os.Remove(path)
		return false, warning, errors.New("another sshd setting overrides the loopback exemption (removed); set PerSourcePenaltyExemptList yourself")
	}
	reloadSSHD()
	return true, warning, nil
}

func reloadSSHD() {
	if err := exec.Command("systemctl", "reload", "ssh").Run(); err != nil {
		_ = exec.Command("systemctl", "reload", "sshd").Run()
	}
}

// RemoveSSHDDropIns removes the sshd drop-ins hedioum wrote (the loopback
// exemption, and the moved Port), checks the result with `sshd -t` and reloads
// sshd. It returns the ports sshd listens on afterwards. When the check fails,
// everything is put back.
func RemoveSSHDDropIns() (ports []int, err error) {
	sshd := sshdBinary()
	var removed [][2]string // path, content
	for _, name := range []string{sshdPenaltyDropIn, sshdDropInName} {
		p := filepath.Join(sshdDropInDir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if err := os.Remove(p); err == nil {
			removed = append(removed, [2]string{p, string(b)})
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}
	putBack := func() {
		for _, r := range removed {
			_ = os.WriteFile(r[0], []byte(r[1]), 0644)
		}
	}
	if out, err := exec.Command(sshd, "-t").CombinedOutput(); err != nil {
		putBack()
		return nil, fmt.Errorf("sshd -t failed without hedioum's drop-ins (kept them): %v: %s", err, strings.TrimSpace(string(out)))
	}
	dump, err := exec.Command(sshd, "-T").Output()
	if err != nil {
		putBack()
		return nil, err
	}
	ports = sshdPorts(string(dump))
	for _, p := range ports {
		_, _ = firewall.EnsurePortOpen(p) // keep a way in on the port sshd returns to
	}
	if err := restartSSHD(); err != nil || len(ports) == 0 || !sshAnswers(ports[0], 5*time.Second) {
		putBack()
		_ = restartSSHD()
		if err == nil {
			err = fmt.Errorf("no SSH banner on port %v", ports)
		}
		return nil, fmt.Errorf("sshd did not come up without hedioum's drop-ins (put back): %w", err)
	}
	return ports, nil
}
