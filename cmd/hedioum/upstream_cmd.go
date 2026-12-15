package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/AlecAivazis/survey/v2"
	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// upstreamFlags are the egress-upstream flags shared by setup-foreign and edit-foreign.
type upstreamFlags struct {
	addr   *string
	remote *bool
	names  *bool
}

// addUpstreamFlags registers the flags with cfg's values as defaults (a zero config for
// setup-foreign).
func addUpstreamFlags(fs *flag.FlagSet, cfg *config.AppConfig) upstreamFlags {
	return upstreamFlags{
		addr:   fs.String("egress-upstream", cfg.EgressUpstream, "hand outgoing traffic to a SOCKS5 proxy on this host (IP:PORT, e.g. 127.0.0.1:10808) instead of dialing directly; '' = direct"),
		remote: fs.Bool("allow-remote-upstream", cfg.EgressUpstreamRemote, "allow an --egress-upstream that is not a loopback address (the hop to it is plain, unauthenticated SOCKS5)"),
		names:  fs.Bool("egress-upstream-names", cfg.EgressUpstreamNames, "send TCP destinations to the upstream by name, not the vetted IP, so its domain rules match; the proxy must then block private and loopback addresses itself"),
	}
}

// apply validates the flags and writes them to cfg. Turning the upstream off clears
// both options.
func (u upstreamFlags) apply(cfg *config.AppConfig) error {
	addr, err := config.NormalizeEgressUpstream(*u.addr, *u.remote)
	if err != nil {
		return err
	}
	if addr == "" {
		cfg.EgressUpstream, cfg.EgressUpstreamRemote, cfg.EgressUpstreamNames = "", false, false
		return nil
	}
	cfg.EgressUpstream, cfg.EgressUpstreamRemote, cfg.EgressUpstreamNames = addr, *u.remote, *u.names
	if *u.names {
		color.Yellow("[!] --egress-upstream-names: the proxy resolves names again; make it refuse private and loopback addresses (see docs/EGRESS_UPSTREAM.md).")
	}
	return nil
}

func upstreamLabel(cfg *config.AppConfig) string {
	if cfg.EgressUpstream == "" {
		return "direct"
	}
	return "SOCKS5 " + cfg.EgressUpstream
}

// runEgressUpstreamMenu chooses how the foreign sends traffic to the internet: dialing
// the destination itself ("freedom"), or handing every TCP stream and UDP datagram to a
// SOCKS5 proxy on this host, such as a 3x-ui / xray inbound on 127.0.0.1. Routing
// (direct, WARP) is then decided by that proxy's own rules. A remote proxy and sending
// names are command-line only (edit-foreign).
func runEgressUpstreamMenu(cfg *config.AppConfig) {
	const optDirect = "Direct (freedom): the foreign dials the destination itself"
	const optSocks = "SOCKS5 proxy on this host: hand traffic to it (TCP and UDP)"
	var choice string
	if err := survey.AskOne(&survey.Select{Message: "Where does outgoing traffic go?", Options: []string{optDirect, optSocks, "Cancel"}}, &choice); err != nil || choice == "Cancel" {
		return
	}
	if choice == optDirect {
		cfg.EgressUpstream, cfg.EgressUpstreamRemote, cfg.EgressUpstreamNames = "", false, false
		saveAndRestart(cfg)
		return
	}
	def := cfg.EgressUpstream
	if def == "" {
		def = "127.0.0.1:10808"
	}
	addr := def
	if err := survey.AskOne(&survey.Input{Message: "SOCKS5 address on this host (IP:PORT), no password:", Default: def}, &addr,
		survey.WithValidator(func(v interface{}) error {
			a, err := config.NormalizeEgressUpstream(fmt.Sprint(v), cfg.EgressUpstreamRemote)
			if err == nil && a == "" {
				err = fmt.Errorf("enter something like 127.0.0.1:10808")
			}
			return err
		})); err != nil {
		return
	}
	norm, err := config.NormalizeEgressUpstream(strings.TrimSpace(addr), cfg.EgressUpstreamRemote)
	if err != nil || norm == "" {
		color.Red("[x] %v", err)
		return
	}
	cfg.EgressUpstream = norm
	color.Yellow("[!] The proxy must be running, or every connection fails (nothing falls back to direct).")
	color.Yellow("[!] egress_bind_ip no longer applies: the proxy chooses the source address.")
	saveAndRestart(cfg)
}
