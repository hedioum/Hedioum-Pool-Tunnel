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

// waitHealthy reports whether the service came up and serves: systemd shows it
// active and at least one of its configured listeners accepts a connection. A
// daemon that is "active" but bound nothing, or that exits and restarts in a
// loop, fails this check, which triggers the rollback.
func waitHealthy(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(time.Second)
		if exec.Command("systemctl", "is-active", "--quiet", "hedioum.service").Run() != nil {
			continue
		}
		cfg, err := config.LoadConfig()
		if err != nil {
			return false
		}
		if anyListening(listenerAddrs(cfg)) {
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

func anyListening(addrs []string) bool {
	for _, a := range addrs {
		if c, err := net.DialTimeout("tcp", a, time.Second); err == nil {
			c.Close()
			return true
		}
	}
	return false
}
