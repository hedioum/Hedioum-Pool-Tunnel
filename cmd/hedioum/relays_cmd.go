package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/fatih/color"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

const relaysHelp = `Relays: boxes (in Iran) that carry the apps' streams to this foreign (foreign only).

  hedioum-tunnel relays [list]
  hedioum-tunnel relays add NAME [--host H] [--ip A,B] [--ports mimic=port,...] [--sni S] [--public-ip IP] [--no-qr]
  hedioum-tunnel relays show NAME [--public-ip IP] [--no-qr]   print the relay token again
  hedioum-tunnel relays remove NAME            the relay's pipes close at once

A relay ends the apps' pipes with the users' own keys, which it fetches from here,
and carries their streams to this foreign over a pool of its own. Users, quotas,
end dates, devices and traffic stay on this server. 'relays add' prints a relay
token for the relay box (hedioum-tunnel setup-relay --token ...): its key is the
relay's own, never yours or a user's.

--host and --ip are what the apps dial to reach the relay (a name or address, then
more addresses; behind NAT the public ones). --ports are the relay's public mimic
ports (default: the same as this server's). --sni is the TLS name the apps send to
the relay. Every user's token and account then name the relay as a route, unless
the user is direct-only (users set NAME --routes direct). The running server picks
the changes up within seconds, without a restart.
`

func cmdRelays(args []string) {
	op := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		op, args = args[0], args[1:]
	}
	if op == "help" || op == "-h" || op == "--help" {
		fmt.Print(relaysHelp)
		return
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fail("cannot read the configuration (run as root): %v", err)
	}
	if cfg.Role != "foreign" {
		fail("relays are registered on a foreign server; this machine is not one")
	}
	list, err := config.LoadRelays()
	if err != nil {
		fail("%v", err)
	}
	switch op {
	case "list", "ls":
		listRelays(list)
	case "add":
		name, f := relayFlags("add", args)
		r, err := newRelay(cfg, list, name, f)
		if err != nil {
			fail("%v", err)
		}
		ip := publicIPOr(*f.publicIP)
		// The address in the relay token is also what the apps are told for this
		// server itself when it has no domain (the running server cannot tell).
		saveRelays(cfg, append(list, r), ip)
		color.Green("[✓] Relay %s added.", r.Name)
		printRelayToken(cfg, r, ip, !*f.noQR)
	case "show":
		name, f := relayFlags("show", args)
		i := config.RelayIndex(list, name)
		if i < 0 {
			fail("no relay called %q", name)
		}
		printRelayToken(cfg, list[i], publicIPOr(*f.publicIP), !*f.noQR)
	case "remove", "rm", "delete":
		name, _ := relayFlags("remove", args)
		i := config.RelayIndex(list, name)
		if i < 0 {
			fail("no relay called %q", name)
		}
		saveRelays(cfg, slices.Delete(list, i, i+1), "")
		color.Green("[✓] Relay %s removed; its pipes close and its token no longer works.", name)
	default:
		color.Red("[x] Unknown relays command %q", op)
		fmt.Print(relaysHelp)
		os.Exit(2)
	}
}

type relayFlagSet struct {
	host, ips, ports, sni, publicIP *string
	noQR                            *bool
}

func relayFlags(op string, args []string) (string, relayFlagSet) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fail("relays %s needs a relay name (see 'hedioum-tunnel relays help')", op)
	}
	name, args := args[0], args[1:]
	fs := flag.NewFlagSet("relays "+op, flag.ExitOnError)
	var f relayFlagSet
	f.host = fs.String("host", "", "the name or address the apps dial to reach the relay")
	f.ips = fs.String("ip", "", "addresses of the relay the apps try after --host (comma list)")
	f.ports = fs.String("ports", "", "the relay's public mimic ports, e.g. tls=443,ssh=2200 (default: this server's)")
	f.sni = fs.String("sni", "", "the TLS server name the apps send to the relay")
	f.publicIP = fs.String("public-ip", "", "this server's public IP for the relay token (auto-detected if empty)")
	f.noQR = fs.Bool("no-qr", false, "print only the token")
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		fail("unexpected %q (flags go after the name)", strings.Join(fs.Args(), " "))
	}
	return name, f
}

// newRelay makes the relay the flags describe, with a new key.
func newRelay(cfg *config.AppConfig, list []config.Relay, name string, f relayFlagSet) (config.Relay, error) {
	if config.RelayIndex(list, name) >= 0 {
		return config.Relay{}, fmt.Errorf("relay %q already exists", name)
	}
	r := config.Relay{Name: name, Key: users.NewKey(), Host: strings.TrimSpace(*f.host), SNI: strings.TrimSpace(*f.sni),
		Created: time.Now().UTC().Truncate(time.Second)}
	if *f.ips != "" {
		for _, ip := range strings.Split(*f.ips, ",") {
			if ip = strings.TrimSpace(ip); ip != "" {
				r.IPs = append(r.IPs, ip)
			}
		}
	}
	if r.Host == "" && len(r.IPs) == 0 {
		return config.Relay{}, errors.New("give --host or --ip: the address the apps dial to reach the relay")
	}
	eps, err := parseRelayPorts(*f.ports, cfg)
	if err != nil {
		return config.Relay{}, fmt.Errorf("--ports: %w", err)
	}
	r.Eps = eps
	return r, nil
}

// parseRelayPorts reads mimic=port,...; empty is this foreign's own ports.
func parseRelayPorts(s string, cfg *config.AppConfig) (map[string]int, error) {
	out := map[string]int{}
	if strings.TrimSpace(s) == "" {
		for _, m := range cfg.Mimics {
			out[m.Type] = m.Port
		}
		if len(out) == 0 {
			return nil, errors.New("this server has no mimic ports to copy; give them, e.g. tls=443")
		}
		return out, nil
	}
	known := mimic.TypeNames()
	for _, part := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("%q: use mimic=port", part)
		}
		ty := strings.ToLower(strings.TrimSpace(kv[0]))
		if !slices.Contains(known, ty) {
			return nil, fmt.Errorf("unknown mimic %q (one of %s)", ty, strings.Join(known, ", "))
		}
		p, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil || validPort(p) != nil {
			return nil, fmt.Errorf("%q: the port must be 1-65535", part)
		}
		if _, dup := out[ty]; dup {
			return nil, fmt.Errorf("%s given twice", ty)
		}
		out[ty] = p
	}
	return out, nil
}

// saveRelays writes the relays; a directHost other than "" replaces the file's.
func saveRelays(cfg *config.AppConfig, list []config.Relay, directHost string) {
	ul, err := config.LoadUsers()
	var f config.RelayFile
	if err == nil {
		f, err = config.LoadRelayFile()
	}
	if err == nil {
		f.Relays = list
		if directHost != "" {
			f.DirectHost = directHost
		}
		err = config.SaveRelayFile(cfg.AuthToken, ul, f)
	}
	if err != nil {
		fail("%v", err)
	}
}

func listRelays(list []config.Relay) {
	if len(list) == 0 {
		fmt.Println("No relays yet. Add one with: hedioum-tunnel relays add NAME --host HOST")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tHOST\tADDRESSES\tPORTS\tSNI\tADDED")
	for _, r := range list {
		host, ips, sni, added := "-", "-", "-", "-"
		if r.Host != "" {
			host = r.Host
		}
		if len(r.IPs) > 0 {
			ips = strings.Join(r.IPs, ",")
		}
		if r.SNI != "" {
			sni = r.SNI
		}
		if !r.Created.IsZero() {
			added = r.Created.UTC().Format("2006-01-02")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, host, ips, formatPorts(r.Eps), sni, added)
	}
	_ = w.Flush()
}

func formatPorts(eps map[string]int) string {
	var parts []string
	for ty, p := range eps {
		parts = append(parts, fmt.Sprintf("%s=%d", ty, p))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// publicIPOr is the --public-ip value checked, or this server's detected address.
func publicIPOr(publicIP string) string {
	if publicIP == "" {
		detected, err := sysutil.GetPublicIPv4()
		if err != nil {
			fail("public IP not detected; pass --public-ip <ip>")
		}
		return detected
	}
	if err := validIP(publicIP); err != nil {
		fail("--public-ip: %v", err)
	}
	return publicIP
}

// printRelayToken prints the token the relay box is set up with: this foreign's own
// address (publicIP) and ports, with the relay's key.
func printRelayToken(cfg *config.AppConfig, r config.Relay, publicIP string, qr bool) {
	token := foreignPairingTokenFor(cfg, publicIP, r.Key)
	fmt.Printf("\nApps reach the relay at %s (%s).\n\nRelay token of %s (on the relay box: hedioum-tunnel setup-relay --token TOKEN):\n\n%s\n",
		relayAddrs(r), formatPorts(r.Eps), r.Name, token)
	if qr {
		if art, err := qrArt(token); err == nil {
			fmt.Println()
			fmt.Print(art)
		}
	}
	color.Yellow("\nKeep it private: it lets the relay fetch your users' keys.")
}

func relayAddrs(r config.Relay) string {
	var a []string
	if r.Host != "" {
		a = append(a, r.Host)
	}
	return strings.Join(append(a, r.IPs...), ", ")
}

// userToken is user u's pairing token: this foreign at publicIP (unless the user is
// relay-only) and every relay as routes, the first route as the primary.
func userToken(cfg *config.AppConfig, u config.User, publicIP string, relays []config.Relay) (string, error) {
	base := foreignPairingTokenOf(cfg, publicIP, u.Key)
	direct := &pairing.Route{Kind: pairing.RouteDirect, Host: publicIP, SNI: base.SNI, Endpoints: base.Endpoints}
	t, err := users.TokenFor(base, u, direct, relays)
	if err != nil {
		return "", err
	}
	return pairing.Encode(t), nil
}

// routesLabel is how the users list names a user's routes.
func routesLabel(r string) string {
	if r == config.RoutesAll {
		return "all"
	}
	return r
}

// parseRoutes reads --routes all|relay|direct.
func parseRoutes(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "all", "":
		return config.RoutesAll, nil
	case "relay", "relays":
		return config.RoutesRelay, nil
	case "direct":
		return config.RoutesDirect, nil
	}
	return "", fmt.Errorf("%q: use all, relay or direct", s)
}

// printRelaysSummary is the dashboard's short look at the relays.
func printRelaysSummary() {
	list, err := config.LoadRelays()
	if err != nil {
		color.Yellow("\n[!] Relays: %v", err)
		return
	}
	color.HiCyan("\n=== [ Relays ] ===")
	if len(list) == 0 {
		color.HiBlack(" none (add one with: hedioum-tunnel relays add NAME --host HOST)")
		return
	}
	for i, r := range list {
		branch := " ├─"
		if i == len(list)-1 {
			branch = " └─"
		}
		fmt.Printf("%s %s → %s (%s)\n", branch, color.HiWhiteString(r.Name), relayAddrs(r), formatPorts(r.Eps))
	}
}
