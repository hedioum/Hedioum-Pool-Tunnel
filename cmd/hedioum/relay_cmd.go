package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/relay"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
)

// Relay upstream pool defaults: a few idle pipes, growing under load; the per-pipe cap
// starts at the hub profile and adapts (pool.CapLadder) unless --cap fixes it.
var (
	relayMinPipes = pool.RelayTCPIdle
	relayMaxPipes = pool.RelayTCPMax
)

// upstreamFlags of a relay: which foreign, and its pool.
type relayUpstreamFlags struct {
	token *string
	name  *string
	min   *int
	max   *int
	cap   *int
}

func addRelayUpstreamFlags(fs *flag.FlagSet) relayUpstreamFlags {
	return relayUpstreamFlags{
		token: fs.String("token", "", "relay token from the foreign's 'relays add' (the relay key and the foreign's ports)"),
		name:  fs.String("name", "", "a name for this foreign on the relay (default: its address)"),
		min:   fs.Int("min", relayMinPipes, "pipes kept open to the foreign"),
		max:   fs.Int("max", relayMaxPipes, "most pipes to the foreign"),
		cap:   fs.Int("cap", 0, "fixed per-pipe cap in Mbit/s (0 = adaptive: from 8±2 up to 60±15 under load)"),
	}
}

// upstreamName is what a foreign may be called on the relay.
var upstreamName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// node builds the upstream from the flags; seed is the relay's own key.
func (f relayUpstreamFlags) node(seed string) config.ForeignNode {
	if *f.token == "" {
		fail("--token is required (from 'hedioum-tunnel relays add NAME' on the foreign)")
	}
	pt, isV2, err := pairing.Decode(*f.token)
	if err != nil {
		fail("--token: %v", err)
	}
	if !isV2 {
		fail("--token: a relay needs the relay token from the foreign ('relays add'), not a bare key")
	}
	if pt.AuthKey == seed {
		fail("--token: this is the relay's own key")
	}
	name := *f.name
	if name == "" {
		name = pt.ExitIP
	}
	if !upstreamName.MatchString(name) {
		fail("--name %q: use letters, digits, '.', '_' or '-'", name)
	}
	if *f.min < 1 || *f.max < *f.min {
		fail("--min must be at least 1 and --max at least --min")
	}
	if *f.cap < 0 {
		fail("--cap must be 0 (adaptive) or a speed in Mbit/s")
	}
	n := config.ForeignNode{
		Alias:               name,
		TargetIP:            pt.ExitIP,
		AuthToken:           pt.AuthKey,
		Endpoints:           tokenEndpoints(pt),
		MinConnections:      *f.min,
		MaxConnections:      *f.max,
		BandwidthLimitMbps:  pool.CapLadder[0].Base,
		BandwidthJitterMbps: pool.CapLadder[0].Jitter,
		AdaptiveMbps:        *f.cap == 0,
	}
	if *f.cap > 0 {
		n.BandwidthLimitMbps, n.BandwidthJitterMbps = *f.cap, *f.cap/4
	}
	return n
}

// relayName is the relay's name on the foreign, as the relay token carries it ("" from
// a foreign older than that).
func (f relayUpstreamFlags) relayName() string {
	if pt, _, err := pairing.Decode(*f.token); err == nil {
		return pt.Relay
	}
	return ""
}

// tokenEndpoints lists the foreign's endpoints a pairing token names, in the
// order of the mimic arsenal.
func tokenEndpoints(pt *pairing.Token) []config.Endpoint {
	var eps []config.Endpoint
	for _, ty := range mimicTypesAll {
		port, ok := pt.Endpoints[ty]
		if !ok {
			continue
		}
		sni := ""
		if ty != "ssh" {
			sni = pt.SNI
		}
		eps = append(eps, config.Endpoint{Target: net.JoinHostPort(pt.ExitIP, strconv.Itoa(port)), Mimic: ty, ServerName: sni})
	}
	return eps
}

// cmdSetupRelay writes a relay's configuration: its own camouflage (its own seed,
// so it looks like another server than its foreign) and its first upstream.
func cmdSetupRelay(args []string) {
	fs := flag.NewFlagSet("setup-relay", flag.ExitOnError)
	mf := addMimicFlags(fs)
	uf := addRelayUpstreamFlags(fs)
	publicIP := fs.String("public-ip", "", "the relay's public address, for registering it on the foreign (auto-detected if empty)")
	force := fs.Bool("force", false, "replace an existing configuration that cannot be read")
	_ = fs.Parse(args)
	mf.check()

	old, lerr := config.LoadConfig()
	if lerr != nil && !errors.Is(lerr, config.ErrNoConfig) && !*force {
		fail("%v\n    Fix that file, or pass --force to replace it (it is kept as a .corrupt-<time> copy).", lerr)
	}
	if lerr == nil && old.Role != "relay" {
		fail("this machine is already a %s server; a relay needs a machine of its own", roleName(old.Role))
	}
	// The relay's own key seeds its persona, decoys and certificate name. A second
	// setup keeps it, so the relay does not change its face.
	seed := sysutil.GenerateSecureToken()
	if lerr == nil && old.AuthToken != "" {
		seed = old.AuthToken
	}
	node := uf.node(seed)

	mimicList, types, chosenPersona := mf.resolve(seed)
	mf.relocateSSH()
	cfg := &config.AppConfig{
		Role:              "relay",
		ForeignListenPort: *mf.ports["ssh"],
		DecoyPort:         *mf.decoyPort,
		HTTPDecoyPort:     mf.httpDecoy(),
		Domain:            *mf.domain,
		ACMEEmail:         *mf.acmeEmail,
		DecoyStyle:        *mf.decoyStyle,
		AuthToken:         seed,
		Persona:           chosenPersona,
		Mimics:            mimicList,
		ForeignNodes:      []config.ForeignNode{node},
	}
	if err := config.SaveConfig(cfg); err != nil {
		fail("failed to save config: %v", err)
	}
	if usesLocalSSHDecoy(cfg) {
		if w := sysutil.SSHDPasswordWarning(); w != "" {
			color.Yellow("[!] %s", w)
		}
	}
	if chosenPersona != "" {
		color.Green("[✓] Persona: %s (SSH backbone + %d coherent mimics), its own, not the foreign's.", chosenPersona, len(types)-1)
	}
	color.Green("[✓] Relay config written (mimics: %s; upstream %s, %d endpoints).", strings.Join(types, ","), node.Alias, len(node.Endpoints))
	reportDomain(*mf.domain)
	printRelayRegistration(cfg, *publicIP, node.Alias, uf.relayName())
	// The relay runs the foreign's sandboxed unit (no TUN).
	reconcileUnit("relay")
	restartDaemon()
}

// printRelayRegistration shows the line that tells foreign upstream (named name there)
// this relay's real address and ports, so the apps' tokens name them.
func printRelayRegistration(cfg *config.AppConfig, publicIP, upstream, name string) {
	if publicIP != "" {
		if err := validIP(publicIP); err != nil {
			fail("--public-ip: %v", err)
		}
	}
	color.HiGreen("\n━━━ On the foreign (%s) ━━━", upstream)
	color.HiGreen("The relay listens on its own ports. Run this on the foreign, so the apps' tokens")
	color.HiGreen("name them (the relay keeps its key; nothing restarts):")
	if name == "" {
		color.Yellow("[!] This relay token names no relay (a foreign older than this one): put the name from 'relays list' for NAME.")
	}
	fmt.Println("  " + relaySetLine(cfg, publicIP, name))
	if publicIP == "" && cfg.Domain == "" {
		// The host given at 'relays add' (a name, a CDN, a NAT address) stays as it is.
		hint := "RELAY_PUBLIC_IP"
		if detected, err := sysutil.GetPublicIPv4(); err == nil {
			hint = detected
		}
		color.Yellow("[i] The apps keep dialing the host given at 'relays add'. If that is not this box's")
		color.Yellow("    address, add --host %s (or its name) to the line.", hint)
	}
}

// relaySetLine is the 'relays set' command for this relay: its mimic ports and, only
// when this setup was told one, its host (the domain, else --public-ip) and SNI. A host
// given on the foreign at 'relays add' is not replaced by a guess.
func relaySetLine(cfg *config.AppConfig, publicIP, name string) string {
	if name == "" {
		name = "NAME"
	}
	host := publicIP
	if cfg.Domain != "" {
		host = cfg.Domain
	}
	ports := map[string]int{}
	for _, ml := range cfg.Mimics {
		ports[ml.Type] = ml.Port
	}
	line := "hedioum-tunnel relays set " + name
	if host != "" {
		line += " --host " + host
	}
	line += " --ports " + formatPorts(ports)
	if cfg.Domain != "" {
		line += " --sni " + cfg.Domain
	}
	return line
}

// loadRelayConfig reads this machine's config and insists it is a relay.
func loadRelayConfig() *config.AppConfig {
	cfg, err := config.LoadConfig()
	if err != nil {
		fail("cannot read the configuration (run as root): %v", err)
	}
	if cfg.Role != "relay" {
		fail("this machine is not a relay (it is a %s server)", roleName(cfg.Role))
	}
	return cfg
}

func roleName(role string) string {
	switch role {
	case "iran":
		return "hub (iran)"
	case "":
		return "unconfigured"
	}
	return role
}

// cmdRelayAddUpstream adds one more foreign to a relay (the same ports serve the
// users of every foreign; the key an app uses says whose user it is).
func cmdRelayAddUpstream(args []string) {
	fs := flag.NewFlagSet("relay-add-upstream", flag.ExitOnError)
	uf := addRelayUpstreamFlags(fs)
	_ = fs.Parse(args)
	cfg := loadRelayConfig()
	node := uf.node(cfg.AuthToken)
	for _, n := range cfg.ForeignNodes {
		if n.Alias == node.Alias {
			fail("an upstream called %q exists already; pick another --name or remove it first", node.Alias)
		}
		if n.AuthToken == node.AuthToken {
			fail("upstream %q already uses this relay key", n.Alias)
		}
	}
	cfg.ForeignNodes = append(cfg.ForeignNodes, node)
	if err := config.SaveConfig(cfg); err != nil {
		fail("failed to save config: %v", err)
	}
	color.Green("[✓] Upstream %q added (%d endpoints).", node.Alias, len(node.Endpoints))
	printRelayRegistration(cfg, "", node.Alias, uf.relayName())
	restartDaemon()
}

// cmdRelayRemoveUpstream removes a foreign from a relay, and its cached users.
func cmdRelayRemoveUpstream(args []string) {
	fs := flag.NewFlagSet("relay-remove-upstream", flag.ExitOnError)
	name := fs.String("name", "", "the upstream to remove")
	_ = fs.Parse(args)
	if *name == "" && fs.NArg() == 1 {
		*name = fs.Arg(0)
	}
	if *name == "" {
		fail("--name is required")
	}
	cfg := loadRelayConfig()
	if !cfg.RemoveForeignNode(*name) {
		fail("no upstream called %q", *name)
	}
	if len(cfg.ForeignNodes) == 0 {
		fail("a relay needs at least one upstream: add the new one first, then remove %q", *name)
	}
	if err := config.SaveConfig(cfg); err != nil {
		fail("failed to save config: %v", err)
	}
	_ = os.Remove(relay.CachePath(*name))
	color.Green("[✓] Upstream %q removed; its users no longer get in through this relay.", *name)
	restartDaemon()
}

// cmdStatus shows a relay's upstreams as the running daemon last saw them.
func cmdStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	users := fs.Bool("users", false, "list the users online per upstream")
	_ = fs.Parse(args)
	cfg := loadRelayConfig()
	st, err := relay.ReadStatus(relay.StatusPath())
	if err != nil {
		fail("no status from the relay daemon yet (is hedioum.service running?): %v", err)
	}
	printRelayStatus(cfg, st, *users)
}

func printRelayStatus(cfg *config.AppConfig, st relay.Status, perUser bool) {
	age := time.Since(st.Updated).Round(time.Second)
	fmt.Printf("Relay %s, persona %s, %d mimics; status from %s ago\n", st.Version, orDash(cfg.Persona), len(cfg.Mimics), age)
	if age > time.Minute {
		color.Yellow("[!] The status is old: the daemon may not be running.")
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "UPSTREAM\tHEALTH\tPIPES\tMBIT/S\tUP\tDOWN\tSTREAMS\tSYNC GEN\tLAST SYNC\tUSERS\tONLINE")
	for _, u := range st.Upstreams {
		last := "never"
		if !u.LastSync.IsZero() {
			last = time.Since(u.LastSync).Round(time.Second).String() + " ago"
		}
		pipes := strconv.Itoa(u.Pipes)
		if u.Draining > 0 {
			pipes += fmt.Sprintf(" (+%d draining)", u.Draining)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%.1f\t%s\t%s\t%d\t%d\t%s\t%d\t%d\n", u.Name, u.Health, pipes, u.Mbps,
			humanBytes(int64(u.BytesUp)), humanBytes(int64(u.BytesDown)), u.Streams, u.SyncGen, last, u.Users, u.Online)
	}
	w.Flush()
	for _, u := range st.Upstreams {
		if u.SyncError != "" {
			color.Yellow("[!] %s: last sync failed: %s", u.Name, u.SyncError)
		}
		for _, e := range u.Endpoints {
			if !e.Worked && e.Reason != "" {
				color.Yellow("[!] %s: %s %s: %s", u.Name, e.Mimic, e.Target, e.Reason)
			}
		}
		if perUser && len(u.PerUser) > 0 {
			fmt.Printf("\n%s:\n", u.Name)
			uw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(uw, "  USER\tPIPES\tSTREAMS")
			sort.Slice(u.PerUser, func(i, j int) bool { return u.PerUser[i].Name < u.PerUser[j].Name })
			for _, p := range u.PerUser {
				fmt.Fprintf(uw, "  %s\t%d\t%d\n", p.Name, p.Pipes, p.Streams)
			}
			uw.Flush()
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// relayStateDirs are what the privileged pre-start step prepares for a relay.
func relayStateDirs() []string {
	return []string{tlsCacheDir, filepath.Dir(relay.StatusPath())}
}

// showRelayDashboard is a relay's dashboard: its status and its commands. The
// interactive menus are the foreign's and the hub's.
func showRelayDashboard(cfg *config.AppConfig) {
	if st, err := relay.ReadStatus(relay.StatusPath()); err == nil {
		printRelayStatus(cfg, st, true)
	} else {
		color.Yellow("[!] No status from the relay daemon yet: systemctl status hedioum.service")
	}
	color.HiWhite("\nRelay commands:")
	color.HiWhite("  hedioum-tunnel status [--users]")
	color.HiWhite("  hedioum-tunnel relay-add-upstream --token RELAY_TOKEN [--name NAME]")
	color.HiWhite("  hedioum-tunnel relay-remove-upstream --name NAME")
	color.HiWhite("  journalctl -u hedioum.service -f")
}
