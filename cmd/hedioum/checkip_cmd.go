package main

import (
	"flag"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ipcheck"
)

// cmdCheckIP reports the server's egress public IP and a reputation verdict, so an
// operator can judge an IP before (or after) deploying a foreign node.
//
// On a hub it checks a foreign's exit IP through that node's SOCKS port: the
// hub never contacts the check services directly (that would be attributable
// traffic, with DNS, from the hub's own address).
// checkIPNode returns the node named alias, or the first node when alias is empty.
func checkIPNode(cfg *config.AppConfig, alias string) (config.ForeignNode, bool) {
	for _, n := range cfg.ForeignNodes {
		if alias == "" || n.Alias == alias {
			return n, true
		}
	}
	return config.ForeignNode{}, false
}

func cmdCheckIP(args []string) {
	fs := flag.NewFlagSet("check-ip", flag.ExitOnError)
	node := fs.String("node", "", "hub: check this node's exit (default: the first node)")
	_ = fs.Parse(args)

	client := &http.Client{Timeout: 12 * time.Second}
	if cfg, err := config.LoadConfig(); err == nil && cfg.Role == "iran" {
		n, ok := checkIPNode(cfg, *node)
		if !ok {
			fail("no node %q on this hub", *node)
		}
		bind := n.SocksBind
		if bind == "" || bind == "0.0.0.0" {
			bind = "127.0.0.1"
		}
		client = socksHTTPClient(net.JoinHostPort(bind, strconv.Itoa(n.LocalSocksPort)))
		client.Timeout = 20 * time.Second
		color.HiBlue("\n--- Egress IP Reputation Check (node %s, through the tunnel) ---", n.Alias)
	} else {
		color.HiBlue("\n--- Egress IP Reputation Check ---")
	}
	color.HiBlack("    (best-effort; a LIKELY-FLAGGED verdict means AI sites / some CDNs may block this IP)")

	rep := ipcheck.Run(client, ipcheck.DefaultConfig())

	if rep.PublicIP != "" {
		color.HiWhite("\n  Public IP : %s", rep.PublicIP)
	} else {
		color.Yellow("\n  Public IP : (could not determine)")
	}
	if rep.Org != "" {
		color.HiWhite("  Network   : %s", rep.Org)
	}

	for _, s := range rep.Signals {
		switch {
		case s.Err != "":
			color.HiBlack("   ·  %-18s unreachable (%s)", s.Name, s.Err)
		case s.Status == 403:
			color.Red("   ✗  %-18s HTTP 403 (blocked)", s.Name)
		default:
			color.Green("   ✓  %-18s HTTP %d", s.Name, s.Status)
		}
	}

	switch rep.Verdict {
	case ipcheck.Clean:
		color.HiGreen("\n  Verdict   : CLEAN — no reputation blocks detected.")
	case ipcheck.LikelyFlagged:
		color.HiRed("\n  Verdict   : LIKELY-FLAGGED — consider a cleaner IP or CDN fronting.")
	default:
		color.HiYellow("\n  Verdict   : UNKNOWN — could not assess (network/connectivity).")
	}
	for _, e := range rep.Evidence {
		color.HiBlack("    - %s", e)
	}
}
