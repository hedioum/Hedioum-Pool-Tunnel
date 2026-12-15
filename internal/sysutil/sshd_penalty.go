package sysutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The SSH mimic hands strangers to the real sshd from 127.0.0.1. OpenSSH 9.8
// and later penalize a source address whose connections never try to
// authenticate (PerSourcePenalties noauth), and every probe the mimic forwards
// counts against 127.0.0.1: after a few, sshd drops all forwarded connections
// at once, so the mimic port closes right after its banner, unlike any real
// sshd. Exempting loopback keeps the decoy a real sshd. Penalties for
// addresses that reach sshd directly are unchanged.

const sshdPenaltyDropIn = "00-hedioum-decoy.conf"

// sshdNeedsLoopbackExempt reports, from an `sshd -T` dump, whether sshd has
// per-source penalties and does not yet exempt 127.0.0.1.
func sshdNeedsLoopbackExempt(dump string) bool {
	hasPenalties := false
	for _, l := range strings.Split(dump, "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch strings.ToLower(f[0]) { // OpenSSH 10 prints "PerSourcePenalties"
		case "persourcepenalties":
			hasPenalties = f[1] != "no"
		case "persourcepenaltyexemptlist":
			if strings.Contains(f[1], "127.0.0.1") || strings.Contains(f[1], "127.0.0.0/8") {
				return false
			}
		}
	}
	return hasPenalties
}

// ExemptLoopbackFromSSHDPenalties adds a drop-in exempting 127.0.0.1 and ::1
// from sshd's per-source penalties, when sshd has them and the config includes
// sshd_config.d. It checks the result with `sshd -t` (removing the drop-in on
// failure) and reloads sshd. It reports whether it changed anything.
func ExemptLoopbackFromSSHDPenalties() (bool, error) {
	sshd := sshdBinary()
	dump, err := exec.Command(sshd, "-T").Output()
	if err != nil || !sshdNeedsLoopbackExempt(string(dump)) {
		return false, nil
	}
	main, err := os.ReadFile(sshdConfigPath)
	if err != nil {
		return false, err
	}
	if !regexp.MustCompile(`(?mi)^[ \t]*Include[ \t]+\S*sshd_config\.d/`).Match(main) {
		return false, errors.New("sshd_config does not include sshd_config.d; add 'PerSourcePenaltyExemptList 127.0.0.1/32,::1/128' before any Match block yourself")
	}
	path := filepath.Join(sshdDropInDir, sshdPenaltyDropIn)
	body := "# Written by hedioum-tunnel: the SSH mimic forwards strangers to this sshd from\n" +
		"# loopback; without this, sshd's PerSourcePenalties would soon drop them all.\n" +
		"PerSourcePenaltyExemptList 127.0.0.1/32,::1/128\n"
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		return false, err
	}
	if out, err := exec.Command(sshd, "-t").CombinedOutput(); err != nil {
		_ = os.Remove(path)
		return false, fmt.Errorf("sshd -t rejected the exemption (removed): %v: %s", err, strings.TrimSpace(string(out)))
	}
	if dump, err := exec.Command(sshd, "-T").Output(); err == nil && sshdNeedsLoopbackExempt(string(dump)) {
		_ = os.Remove(path)
		return false, errors.New("another sshd setting overrides the loopback exemption (removed); set PerSourcePenaltyExemptList yourself")
	}
	if err := exec.Command("systemctl", "reload", "ssh").Run(); err != nil {
		_ = exec.Command("systemctl", "reload", "sshd").Run()
	}
	return true, nil
}
