package sysutil

import (
	"net"
	"os/exec"
	"strconv"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// healthTimeout is how long an update waits for the restarted daemon to serve.
const healthTimeout = 20 * time.Second

// healthyStreak is how many consecutive one-second checks must pass: a daemon
// that exits and restarts in a loop shows "active" only briefly.
const healthyStreak = 3

// listeningNow returns the configured listener addresses that accept a
// connection right now (before an update: the set the new version must keep).
func listeningNow() []string {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range listenerAddrs(cfg) {
		if allListening([]string{a}) {
			out = append(out, a)
		}
	}
	return out
}

// waitHealthy reports whether the restarted service is at least as healthy as
// before the update: systemd shows it active for healthyStreak consecutive
// checks, and every listener that served before (want) serves again. A hub with
// no node, a host with no config yet, or a port that was already failing does
// not count against the new version; losing a port that worked does.
func waitHealthy(timeout time.Duration, want []string) bool {
	deadline := time.Now().Add(timeout)
	streak := 0
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		if exec.Command("systemctl", "is-active", "--quiet", "hedioum.service").Run() != nil ||
			!allListening(want) {
			streak = 0
			continue
		}
		if streak++; streak >= healthyStreak {
			return true
		}
	}
	return false
}

// listenerAddrs lists the local addresses the daemon of cfg listens on.
func listenerAddrs(cfg *config.AppConfig) []string {
	var out []string
	switch cfg.Role {
	case "foreign":
		for _, ml := range cfg.Mimics {
			if local, ok := cfg.FrontProxyLocal(ml.Type); ok {
				out = append(out, net.JoinHostPort(loopbackFor(cfg.FrontProxyBind()), strconv.Itoa(local)))
				continue
			}
			out = append(out, net.JoinHostPort("127.0.0.1", strconv.Itoa(ml.Port)))
		}
	case "iran":
		for _, n := range cfg.ForeignNodes {
			out = append(out, net.JoinHostPort(loopbackFor(n.SocksBind), strconv.Itoa(n.LocalSocksPort)))
		}
	}
	return out
}

// loopbackFor turns an unspecified or empty bind address into loopback.
func loopbackFor(bind string) string {
	if bind == "" || bind == "0.0.0.0" || bind == "::" || bind == "localhost" {
		return "127.0.0.1"
	}
	return bind
}

// allListening reports whether every address accepts a connection.
func allListening(addrs []string) bool {
	for _, a := range addrs {
		c, err := net.DialTimeout("tcp", a, time.Second)
		if err != nil {
			return false
		}
		c.Close()
	}
	return true
}

// ListeningNow is listeningNow for the updater the owner starts through the tunnel.
func ListeningNow() []string { return listeningNow() }

// WaitHealthy is waitHealthy with the updater's usual time limit.
func WaitHealthy(want []string) bool { return waitHealthy(healthTimeout, want) }
