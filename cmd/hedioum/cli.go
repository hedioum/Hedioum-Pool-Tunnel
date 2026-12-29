package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// runSubcommand dispatches a non-flag first argument to a management command.
// The no-argument invocation (dashboard on a TTY / daemon under systemd) is
// handled by main() and never reaches here.
func runSubcommand(name string, args []string) {
	switch name {
	case "version":
		printVersion()
	case "setup-foreign":
		cmdSetupForeign(args)
	case "show-token":
		cmdShowToken(args)
	case "setup-iran":
		cmdSetupIran(args)
	case "add-node":
		cmdAddNode(args)
	case "edit-node":
		cmdEditNode(args)
	case "remove-node":
		cmdRemoveNode(args)
	case "edit-foreign":
		cmdEditForeign(args)
	case "reverse-iran":
		cmdReverseIran(args)
	case "reverse-foreign":
		cmdReverseForeign(args)
	case "reverse-retire":
		cmdReverseRetire(args)
	case "front-proxy":
		cmdFrontProxy(args)
	case "pairing-token":
		cmdPairingToken(args)
	case "install":
		cmdInstall(args)
	case "reconcile-unit":
		// Internal: run by `update` with the new binary so its systemd unit
		// (sandbox, restart policy) replaces the old one.
		cfg, err := config.LoadConfig()
		if err != nil {
			fail("%v", err)
		}
		reconcileUnit(cfg.Role)
		reconcileAdminUnits(cfg.Role)
	case "admin-helper":
		cmdAdminHelper()
	case "uninstall":
		cmdUninstall(args)
	case "update":
		cmdUpdate(args)
	case "speedtest":
		cmdSpeedtest(args)
	case "probe":
		cmdProbe(args)
	case "test":
		cmdTestConnection(args)
	case "check-ip":
		cmdCheckIP(args)
	case "users":
		cmdUsers(args)
	case "setup-relay":
		cmdSetupRelay(args)
	case "relay-add-upstream":
		cmdRelayAddUpstream(args)
	case "relay-remove-upstream":
		cmdRelayRemoveUpstream(args)
	case "status":
		cmdStatus(args)
	case "relays":
		cmdRelays(args)
	case "help", "-h", "--help":
		printUsage()
	default:
		color.Red("[x] Unknown command %q", name)
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Println("  reverse-iran / reverse-foreign   Configure or turn off a single-hub reverse tunnel")
	fmt.Println("  reverse-retire --node NAME       Gracefully drain one reverse TCP pipe")
	fmt.Print(`Hedioum Dynamic Pool Tunnel

Usage:
  hedioum-tunnel                      Interactive dashboard (TTY) or daemon (systemd)
  hedioum-tunnel version              Print version and build info
  hedioum-tunnel install              Install/enable the systemd service (self-copy)
  hedioum-tunnel uninstall [--yes]    Stop, disable, and remove everything
  hedioum-tunnel update [--file PATH]  Update from GitHub, or from a local binary

  hedioum-tunnel setup-foreign [flags]   Write the foreign (egress) config
      --listen-port N (default 22)  --decoy-port N (default 2022)
      --egress-mode ipv4|ipv6|dual  --egress-bind-ip IP  --move-ssh  --token HEX
      --egress-upstream 127.0.0.1:PORT  hand outgoing TCP/UDP to a SOCKS5 proxy on this
          host (fails closed; '' = direct) [--egress-upstream-names] [--allow-remote-upstream]
          (also on edit-foreign; see docs/EGRESS_UPSTREAM.md)

  hedioum-tunnel edit-foreign [flags]    Edit the foreign config in place (only the
      flags you pass change; token kept unless --token/--rotate-token)
  hedioum-tunnel show-token              Print this foreign node's pairing token again
  hedioum-tunnel setup-iran   [flags]    Write the Iran (hub) config with one node
  hedioum-tunnel add-node     [flags]    Append a foreign node to the hub config
      --alias NAME  --target HOST:PORT  --socks-port N  --token HEX
      [--min N --max N --bw N --jitter N]
      [--tun [--tun-name hedioumN] [--tun-addr 10.200.N.1/24] [--dns]]
          --tun also exposes the node as an OS-level interface (opt-in; SOCKS stays
          on). --tun-name/--tun-addr auto-assign when omitted; --dns adds a leak-free
          :53 forwarder on the gateway IP.
  hedioum-tunnel edit-node --alias NAME [flags]  Edit a node in place (only the flags
      you pass change; token kept unless --token/--rotate-token)
  hedioum-tunnel remove-node --alias NAME
  hedioum-tunnel front-proxy [--kind nginx|haproxy] [--backend HOST:PORT] [--source-ips HUB_IP]   (foreign)
      Print the nginx/HAProxy config that routes the tunnel's SNI to this foreign's
      front-proxied listeners (edit-foreign --front-proxy TYPE[,TYPE] [--proxy-protocol]),
      so the tunnel can share a port such as 443 with a panel or a website. Without
      --backend, other clients go to Hedioum itself. --source-ips routes the hub by its
      address so the tunnel can share an SNI with a real service. See docs/FRONT_PROXY.md.
  hedioum-tunnel pairing-token [--public-ip IP]
      (foreign) Print the paste-only pairing token for the hub
  hedioum-tunnel speedtest [--node NAME] [--mimic ssh|tls] [--seconds N] [--dir down|up|both]
  hedioum-tunnel probe     [--node NAME]    Test each endpoint (mimic) and report reachability
  hedioum-tunnel check-ip [--node NAME]    Report the egress IP's reputation (on a hub: through the node's tunnel)
  hedioum-tunnel users [list|add|show|set|remove|reset-key|reset-usage] ...   (foreign)
      People with keys of their own, each with an optional traffic quota, end date
      and device limit; 'hedioum-tunnel users help' explains each command.
  hedioum-tunnel relays [list|add|set|show|remove] ...   (foreign)
      Relay boxes that carry the apps' streams to this server; 'relays add' prints the
      relay token for setup-relay, 'relays set' takes the relay's ports after its setup.
      'hedioum-tunnel relays help' explains each command.

  hedioum-tunnel setup-relay --token RELAY_TOKEN [flags]   Make this machine a relay (v0.14)
      Apps reach a foreign through the relay: it wears its own persona (--persona,
      --mimics and the port flags of setup-foreign, --domain, --move-ssh) and carries
      their streams to the foreign untouched. The relay token comes from
      'relays add NAME' on the foreign. [--name NAME] [--min N --max N] [--cap MBPS]
      [--public-ip IP] It prints the 'relays set' line to run on the foreign.
  hedioum-tunnel relay-add-upstream --token RELAY_TOKEN [--name NAME]   (relay)
      Serve the users of one more foreign on the same ports
  hedioum-tunnel relay-remove-upstream --name NAME                     (relay)
  hedioum-tunnel status [--users]    (relay) Pipes, traffic, health and key sync per foreign

Flags for the default mode:
  --reset            Wipe the config and re-run the setup wizard
  --open-firewall    Open the listen port on the host firewall and exit
`)
}

// --- validation helpers (shared with the wizard) ---

func validPort(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("port %d out of range (1..65535)", p)
	}
	return nil
}

func validIP(s string) error {
	if net.ParseIP(s) == nil {
		return fmt.Errorf("invalid IP address %q", s)
	}
	return nil
}

// validTarget checks a HOST:PORT where HOST is an IPv4/IPv6 literal or hostname.
func validTarget(s string) error {
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return fmt.Errorf("target must be HOST:PORT: %w", err)
	}
	if host == "" {
		return fmt.Errorf("target host is empty")
	}
	if net.ParseIP(host) == nil && strings.ContainsAny(host, " \t/\\") {
		return fmt.Errorf("invalid target host %q", host)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("invalid target port %q", portStr)
	}
	return validPort(port)
}

// validToken requires at least 32 hex characters (128 bits, what we generate
// and what pairing tokens carry): the token is the only key material.
func validToken(s string) error {
	if len(s) < 32 {
		return fmt.Errorf("token too short (need at least 32 hex characters; generate one with: openssl rand -hex 16)")
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return fmt.Errorf("token must be hexadecimal")
		}
	}
	return nil
}

// fail prints an error and exits non-zero (for CLI command handlers).
func fail(format string, a ...interface{}) {
	color.Red("[x] "+format, a...)
	os.Exit(1)
}
