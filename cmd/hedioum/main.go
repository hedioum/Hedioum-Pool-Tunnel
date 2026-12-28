package main

import (
	"errors"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/egress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/firewall"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/logging"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/relay"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
	"golang.org/x/term"
)

// AppVersion defines the current build version for the self-updater.
// CRITICAL: This must match the GitHub Release Tag exactly (e.g., v0.6.0)
//
// v0.11.1 is a security patch: Go 1.26.10 (18 reachable stdlib vulns in
// net/http, crypto/tls, crypto/x509 on the mimic/panel/ACME paths) plus
// klauspost/compress, x/crypto, x/net, x/text bumps. Also fixes the dashboard
// "Add Node" hang (#37): the SOCKS port search no longer loops forever on an
// out-of-range port, and SOCKS/mimic ports are range-checked on every input path.
//
// v0.11.0 adds transparent L3 Gateway mode (--gateway): a hub — especially a
// single container on MikroTik/RouterOS or any Linux router — forwards transit
// traffic that arrives on its LAN-facing interface into the tunnel, so a whole LAN
// egresses through the disguised tunnel with no per-device change and no external
// proxy. Built on the 0.10 TUN engine (gVisor); routing via netlink (iif rule +
// ip_forward), with a RouterOS-7.22 ip-rule-priority guard. Validated end-to-end on
// a real RouterOS CHR and on a plain Linux router. Wire protocol UNCHANGED since
// v0.8.0; gateway/TUN are hub-side only, so v0.11 hubs interoperate with v0.9 foreigns.
const AppVersion = "v0.14.0"

func main() {
	// Management subcommands (a non-flag first argument): install, setup-*, etc.
	// The no-argument invocation (dashboard on a TTY / daemon under systemd) and
	// the --reset/--open-firewall flags fall through to the logic below.
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		runSubcommand(os.Args[1], os.Args[2:])
		return
	}

	resetCfg := flag.Bool("reset", false, "Wipe the current configuration database and restart the setup wizard")
	openFW := flag.Bool("open-firewall", false, "Open the tunnel's listen port on the host firewall and exit (run privileged, e.g. from systemd ExecStartPre=+)")
	foreground := flag.Bool("foreground", false, "Run the daemon in the foreground with logs on stdout (used by the dashboard's Debug mode)")
	flag.Parse()

	if *openFW {
		handleOpenFirewall()
		return
	}

	// Foreground daemon: run the role's daemon with logs on stdout and block. The
	// dashboard's Debug option launches this as a subprocess so Ctrl+C stops just
	// the daemon and returns to the menu (see runInterruptible).
	if *foreground {
		cfg, err := config.LoadConfig()
		if err != nil {
			fail("no configuration to run: %v", err)
		}
		runDaemon(cfg)
		return
	}

	if *resetCfg {
		handleReset()
	}

	isFirstLaunch := false
	cfg, err := config.LoadConfig()
	if err != nil && !errors.Is(err, config.ErrNoConfig) {
		// A config exists but cannot be read: never run the wizard over it (that
		// would replace every token and node). Exit non-zero so systemd shows it.
		fail("%v\nFix the file, or restore the previous version: cp %s.bak %s", err, config.Path(), config.Path())
	}
	if err != nil {
		isFirstLaunch = true
		// The setup wizard needs an interactive terminal. When stdin is not a TTY
		// (the installer's trailing `exec hedioum-tunnel` over a pipe/EOF, or a
		// systemd start with no config), running the wizard would EOF every prompt,
		// persist a bogus config, and then block. Print the non-interactive setup
		// hint and exit cleanly — the binary is installed; the operator runs setup-*.
		if !isTerminal(os.Stdin) {
			printHeader()
			color.Yellow("[!] No configuration found and no interactive terminal detected.")
			printSetupHint()
			return
		}
		printHeader()
		color.Yellow("[!] Initializing Setup Wizard for fresh installation...\n")
		cfg = runSetupWizard()
	}

	// Detect execution context: Human (Terminal) vs Systemd (Daemon)
	isInteractive := isTerminal(os.Stdout)

	if isInteractive {
		if isFirstLaunch {
			color.HiBlue("\n[*] Bootstrapping background daemon...")
			err := exec.Command("systemctl", "start", "hedioum.service").Run()
			if err != nil {
				// Soft warning for non-systemd environments (e.g., local dev testing)
				color.Yellow("[-] Note: Could not auto-start systemd service. If not using systemd, start daemon manually.")
			}
			// Give systemd a moment to bind ports before showing the dashboard
			time.Sleep(1 * time.Second)
		}
		runInteractiveDashboard(cfg)
	} else {
		// Headless daemon (systemd): structured logs to journald.
		runDaemon(cfg)
	}
}

// runDaemon starts the role's networking daemon and blocks. Shared by the headless
// systemd path and the --foreground debug mode.
func runDaemon(cfg *config.AppConfig) {
	logging.Init(false) // level via HEDIOUM_LOG_LEVEL (debug|info|warn|error)
	slog.Info("hedioum daemon starting", "version", AppVersion, "role", cfg.Role)
	if err := cfg.Validate(); err != nil {
		slog.Warn("configuration has a conflict; fix it with edit-foreign/edit-node", "err", err)
	}
	switch cfg.Role {
	case "foreign":
		egress.Version = Version // told to clients that ask, inside the tunnel
		if err := egress.StartForeignDaemon(cfg); err != nil {
			// Exit non-zero so systemd (and the update health check) sees the
			// failure instead of an "active" daemon with no listener.
			slog.Error("egress failed to start", "err", err)
			os.Exit(1)
		}
	case "relay":
		if err := relay.Start(cfg, Version); err != nil {
			slog.Error("relay failed to start", "err", err)
			os.Exit(1)
		}
	case "iran":
		if err := ingress.StartIranHub(cfg); err != nil {
			slog.Error("hub failed to start", "err", err)
			os.Exit(1)
		}
	default:
		// Fail securely if role is corrupted or undefined.
		slog.Error("undefined role in config; refusing to start", "role", cfg.Role)
		os.Exit(1)
	}
}

// handleOpenFirewall opens the foreign egress listen port on the host firewall.
// It is meant to run as a privileged, short-lived step before the sandboxed
// daemon starts. The Iran hub listens only on 127.0.0.1, so it needs no rule.
func handleOpenFirewall() {
	cfg, err := config.LoadConfig()
	if err != nil {
		color.Yellow("[-] open-firewall: no configuration yet (%v); nothing to do.", err)
		return
	}
	if cfg.Role == "foreign" && restoreUnconfirmedUpdate() {
		color.Yellow("[-] An update through the tunnel was not confirmed before the server went down; the program it replaced is back. Restarting under it.")
		os.Exit(1)
	}
	if selfHealUnit(cfg.Role) {
		color.Yellow("[-] The systemd unit differed from this version's and has been replaced (the old one is kept as %s.bak; put your own changes in a drop-in with 'systemctl edit hedioum'); restarting under the new unit.", installUnitPath)
		os.Exit(1)
	}
	reconcileAdminUnits(cfg.Role)
	tuneTCPMemory()
	if cfg.Role == "iran" {
		for _, node := range cfg.ForeignNodes {
			if node.ReverseListener != nil {
				if err := os.MkdirAll(tlsCacheDir, 0700); err != nil {
					color.Yellow("[-] Could not create %s: %v", tlsCacheDir, err)
				}
				break
			}
		}
		prepareGatewayForwarding(cfg)
		return
	}
	if cfg.Role != "foreign" && cfg.Role != "relay" {
		return
	}
	// The sandboxed daemon can write only /etc/hedioum/tls (its certificate
	// cache) and /etc/hedioum/users; create them here, where /etc/hedioum is
	// still writable.
	if err := os.MkdirAll(tlsCacheDir, 0700); err != nil {
		color.Yellow("[-] Could not create %s: %v", tlsCacheDir, err)
	}
	if cfg.Role == "relay" {
		// A relay keeps its users' keys and its status in its state directory.
		for _, d := range relayStateDirs() {
			if err := os.MkdirAll(d, 0700); err != nil {
				color.Yellow("[-] Could not create %s: %v", d, err)
			}
		}
	} else if err := os.MkdirAll(config.UsersDir(), 0700); err != nil {
		// ... and the users directory (the users file and their usage), which the
		// daemon writes when the owner's app manages users through the tunnel.
		color.Yellow("[-] Could not create %s: %v", config.UsersDir(), err)
	}

	if usesLocalSSHDecoy(cfg) {
		changed, warning, err := sysutil.ExemptLoopbackFromSSHDPenalties()
		switch {
		case err != nil:
			color.Yellow("[-] sshd: %v", err)
		case changed:
			color.Green("[✓] sshd no longer penalizes the connections the SSH mimic forwards from loopback.")
		}
		if warning != "" {
			color.Yellow("[!] %s", warning)
		}
	}

	for _, port := range firewallPorts(cfg) {
		backend, err := firewall.EnsurePortOpen(port)
		switch {
		case err != nil:
			color.Yellow("[-] Firewall (%s): could not open tcp/%d automatically: %v", backend, port, err)
			color.Yellow("    Please allow tcp/%d manually if remote clients cannot connect.", port)
		case backend == "none":
			color.Cyan("[i] No active host firewall detected; tcp/%d needs no rule.", port)
		default:
			color.Green("[✓] Ensured tcp/%d is open via %s.", port, backend)
		}
	}
}

// usesLocalSSHDecoy reports whether an SSH mimic forwards strangers to an sshd
// on this host.
func usesLocalSSHDecoy(cfg *config.AppConfig) bool {
	for _, ml := range cfg.Mimics {
		if ml.Type != "ssh" {
			continue
		}
		if ml.Decoy == "" {
			return true
		}
		if host, _, err := net.SplitHostPort(ml.Decoy); err == nil {
			if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() || host == "localhost" {
				return true
			}
		}
	}
	return false
}

// tlsCacheDir is the foreign's certificate cache (the egress' tlsCertDir).
const tlsCacheDir = "/etc/hedioum/tls"

// prepareGatewayForwarding turns IPv4 forwarding on for a hub with a gateway
// node. The daemon cannot do it under ProtectKernelTunables; this runs in the
// privileged pre-start step.
func prepareGatewayForwarding(cfg *config.AppConfig) {
	for _, n := range cfg.ForeignNodes {
		if n.GatewayEnabled {
			if err := os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1\n"), 0644); err != nil {
				color.Yellow("[-] Could not enable IPv4 forwarding for gateway mode: %v", err)
			}
			return
		}
	}
}

// firewallPorts returns every port the foreign egress must open: one per
// camouflage listener. parseConfig always populates Mimics for a foreign node
// (synthesizing a single SSH listener for legacy configs), so every active mimic
// gets a rule — not just the legacy SSH port. Falls back to the legacy port only
// if Mimics is somehow empty.
//
// A listener behind a front proxy keeps its public port in Mimics: with a loopback
// bind the proxy runs on this host and listens on that public port, so it is opened
// as before (the rules are re-added on every daemon start, which is what keeps an
// iptables-only host working after a reboot). With a non-loopback bind the proxy runs
// elsewhere and must reach the local listener port, so that port is opened instead.
func firewallPorts(cfg *config.AppConfig) []int {
	ports := make([]int, 0, len(cfg.Mimics)+1)
	seen := map[int]bool{}
	add := func(p int) {
		if p > 0 && !seen[p] {
			seen[p] = true
			ports = append(ports, p)
		}
	}
	remoteProxy := !isLoopbackBind(cfg.FrontProxyBind())
	for _, ml := range cfg.Mimics {
		if local, ok := cfg.FrontProxyLocal(ml.Type); ok && remoteProxy {
			add(local)
			continue
		}
		add(ml.Port)
	}
	if len(ports) == 0 {
		port := cfg.ForeignListenPort
		if port == 0 {
			port = 22
		}
		add(port)
	}
	// The plaintext HTTP (Apache) decoy port, when enabled.
	if cfg.HTTPDecoyPort > 0 {
		add(cfg.HTTPDecoyPort)
	}
	return ports
}

// isTerminal reports whether f is attached to an interactive TTY rather than a
// pipe, regular file, or /dev/null. It uses an ioctl (TCGETS) probe: a plain
// ModeCharDevice check is not enough because /dev/null is itself a character
// device, so under Docker (whose default stdin is /dev/null) it would falsely
// look interactive and launch the wizard into an EOF loop.
func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

// printSetupHint prints the non-interactive configuration commands, shown when the
// binary is launched with no config on a non-interactive stdin.
func printSetupHint() {
	color.HiWhite("\nConfigure non-interactively, then start the service:")
	color.HiWhite("  Foreign: hedioum-tunnel setup-foreign            (auto-picks a persona; prints a pairing token)")
	color.HiWhite("  Iran:    hedioum-tunnel setup-iran --alias NAME --token <PAIRING_TOKEN> --socks-port N")
	color.HiWhite("  Relay:   hedioum-tunnel setup-relay --token <RELAY_TOKEN>   (from 'relays add' on the foreign)")
	color.HiWhite("  Then:    systemctl start hedioum.service")
	color.HiBlack("  (The pairing token carries the IP, ports and persona — no --target-ip/--mimics needed.)")
	color.HiBlack("  (Or run 'hedioum-tunnel' on an interactive terminal for the guided wizard.)")
}

func printHeader() {
	color.Cyan("=========================================================")
	color.HiCyan("   Hedioum Dynamic Pool Tunnel - Management Dashboard")
	color.HiWhite("   Version: %s | Core: Chaos Mesh Routing", AppVersion)
	color.Cyan("=========================================================\n")
}
