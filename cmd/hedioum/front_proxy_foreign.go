package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/AlecAivazis/survey/v2"
	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
)

// Port sharing on the FOREIGN. Two ways to share a public port such as 443 with
// another service (a panel, xray, a website):
//
//   - Front proxy: nginx stream / HAProxy owns the public port and routes by SNI. The
//     chosen listeners move to a local port (cfg.FrontProxy) on cfg.ListenBind; the
//     mimic's Port stays the public port the hub dials, so pairing does not change.
//   - Native pass-through (cfg.SNIPassthrough): Hedioum keeps the public port, reads
//     the ClientHello SNI and forwards listed SNIs raw to a local backend.
//
// Only implicit-TLS mimics can take part: SSH and the STARTTLS family (smtp, imap,
// postgres, mysql) start in plaintext, so there is no SNI to route on.

const (
	// Local ports for front-proxied listeners are frontLocalBase + public%frontLocalSpan
	// (443 -> 20443, 8443 -> 28443, 2083 -> 22083). The range 20000-29999 sits below
	// Linux's default ephemeral range (32768-60999), where nginx's own upstream
	// connections and the decoy dials take their loopback source ports and could hold
	// the port when the daemon restarts; the daemon does not retry a failed bind.
	frontLocalBase = 20000
	frontLocalSpan = 10000
)

// implicitTLSTypes are the mimic types whose wire starts with a TLS ClientHello.
var implicitTLSTypes = map[string]bool{
	"tls": true, "smtps": true, "imaps": true, "https-alt": true, "docker": true, "grafana": true,
	"prometheus": true, "cpanel": true, "whm": true, "webmail": true, "directadmin": true,
}

// frontLocalPort is the automatic local port for a public port.
func frontLocalPort(public int) int { return frontLocalBase + public%frontLocalSpan }

// ephemeralRange returns the kernel's ephemeral port range (a var for tests).
var ephemeralRange = func() (int, int) {
	lo, hi := 32768, 60999
	if b, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
		if f := strings.Fields(string(b)); len(f) == 2 {
			l, e1 := strconv.Atoi(f[0])
			h, e2 := strconv.Atoi(f[1])
			if e1 == nil && e2 == nil && l > 0 && h >= l {
				lo, hi = l, h
			}
		}
	}
	return lo, hi
}

// localPortFree reports whether a new local port can be bound now (a var for tests).
var localPortFree = func(bind string, port int) error {
	l, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return l.Close()
}

// parseTypePortList parses "tls=443,https-alt=8443" into a type->port map (any valid
// mimic type, SSH included). An empty spec is an empty map.
func parseTypePortList(spec string) (map[string]int, error) {
	out := map[string]int{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("%q is not TYPE=PORT", part)
		}
		ty := strings.TrimSpace(kv[0])
		if !validMimicType(ty) {
			return nil, fmt.Errorf("%q is not a mimic type", ty)
		}
		p, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil {
			return nil, fmt.Errorf("invalid port in %q", part)
		}
		if err := validPort(p); err != nil {
			return nil, err
		}
		out[ty] = p
	}
	return out, nil
}

// formatTypePorts renders a type->port map as "tls=443,https-alt=8443" (sorted).
func formatTypePorts(m map[string]int) string {
	keys := sortedKeys(m)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}
	return strings.Join(parts, ",")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// foreignSNI is the SNI the hub sends to this foreign (the one in the pairing token).
func foreignSNI(cfg *config.AppConfig) string {
	if sni := firstServerName(cfg.Mimics); sni != "" {
		return sni
	}
	return cfg.Domain
}

// mimicByType returns the foreign's listener of a type.
func mimicByType(cfg *config.AppConfig, ty string) (config.MimicListener, bool) {
	for _, m := range cfg.Mimics {
		if m.Type == ty {
			return m, true
		}
	}
	return config.MimicListener{}, false
}

// expandShareTypes turns a comma list (or "all") into the implicit-TLS types the
// foreign runs, rejecting anything that cannot be routed by SNI.
func expandShareTypes(cfg *config.AppConfig, types []string) ([]string, error) {
	sel := map[string]bool{}
	for _, ty := range types {
		ty = strings.TrimSpace(ty)
		switch {
		case ty == "":
		case ty == "all":
			for _, m := range cfg.Mimics {
				if implicitTLSTypes[m.Type] {
					sel[m.Type] = true
				}
			}
		case !implicitTLSTypes[ty]:
			return nil, fmt.Errorf("%s cannot be routed by SNI (only implicit-TLS mimics can: SSH and the STARTTLS mimics start in plaintext)", ty)
		default:
			if _, ok := mimicByType(cfg, ty); !ok {
				return nil, fmt.Errorf("the foreign has no %s listener", ty)
			}
			sel[ty] = true
		}
	}
	return sortedKeys(sel), nil
}

// addFrontProxy puts the chosen types behind the front proxy. Each keeps its public
// port (the hub dials it, the proxy listens on it) and its listener moves to the
// automatic local port; a type already behind the proxy keeps its local port.
func addFrontProxy(cfg *config.AppConfig, types []string) error {
	sel, err := expandShareTypes(cfg, types)
	if err != nil {
		return err
	}
	if len(sel) == 0 {
		return fmt.Errorf("no mimic chosen")
	}
	fp := map[string]int{}
	for ty, p := range cfg.FrontProxy {
		fp[ty] = p
	}
	for _, ty := range sel {
		if _, ok := fp[ty]; ok {
			continue
		}
		m, _ := mimicByType(cfg, ty)
		local := frontLocalPort(m.Port)
		if err := localPortFree(cfg.FrontProxyBind(), local); err != nil {
			return fmt.Errorf("%s: local port %d is in use (%v); choose another with --front-proxy-local %s=PORT", ty, local, err, ty)
		}
		fp[ty] = local
	}
	cfg.FrontProxy = fp
	return nil
}

// setFrontProxyLocal sets explicit local ports (and puts those types behind the proxy).
func setFrontProxyLocal(cfg *config.AppConfig, ports map[string]int) error {
	types := sortedKeys(ports)
	if _, err := expandShareTypes(cfg, types); err != nil {
		return err
	}
	fp := map[string]int{}
	for ty, p := range cfg.FrontProxy {
		fp[ty] = p
	}
	for _, ty := range types {
		if fp[ty] != ports[ty] {
			if err := localPortFree(cfg.FrontProxyBind(), ports[ty]); err != nil {
				return fmt.Errorf("%s: local port %d is in use (%v)", ty, ports[ty], err)
			}
		}
		fp[ty] = ports[ty]
	}
	cfg.FrontProxy = fp
	return nil
}

// removeFrontProxy takes the chosen types (or "all") out from behind the proxy: their
// listeners go back to their public port. When none is left, the bind address and the
// PROXY protocol setting are cleared too.
func removeFrontProxy(cfg *config.AppConfig, types []string) error {
	fp := map[string]int{}
	for ty, p := range cfg.FrontProxy {
		fp[ty] = p
	}
	for _, ty := range types {
		ty = strings.TrimSpace(ty)
		switch {
		case ty == "":
		case ty == "all":
			fp = map[string]int{}
		default:
			if _, ok := fp[ty]; !ok {
				return fmt.Errorf("%s is not behind the front proxy", ty)
			}
			delete(fp, ty)
		}
	}
	if len(fp) == 0 {
		cfg.FrontProxy, cfg.ListenBind, cfg.ProxyProtocol = nil, "", false
		return nil
	}
	cfg.FrontProxy = fp
	return nil
}

// pruneSharing drops front-proxy and pass-through entries for mimic types the foreign
// no longer runs (a persona re-resolve or a --mimics edit can remove them), and
// returns a note for each.
func pruneSharing(cfg *config.AppConfig) []string {
	var notes []string
	removed := false
	for _, ty := range sortedKeys(cfg.FrontProxy) {
		if _, ok := mimicByType(cfg, ty); !ok {
			delete(cfg.FrontProxy, ty)
			removed = true
			notes = append(notes, fmt.Sprintf("%s is no longer a mimic: taken out from behind the front proxy", ty))
		}
	}
	if removed && len(cfg.FrontProxy) == 0 {
		cfg.FrontProxy, cfg.ListenBind, cfg.ProxyProtocol = nil, "", false
	}
	for _, ty := range sortedKeys(cfg.SNIPassthrough) {
		if _, ok := mimicByType(cfg, ty); !ok {
			delete(cfg.SNIPassthrough, ty)
			notes = append(notes, fmt.Sprintf("%s is no longer a mimic: its SNI pass-through was removed", ty))
		}
	}
	if len(cfg.SNIPassthrough) == 0 {
		cfg.SNIPassthrough = nil
	}
	return notes
}

// validateSharing checks the final front-proxy and pass-through settings.
func validateSharing(cfg *config.AppConfig) error {
	if err := validBind(cfg.ListenBind); err != nil {
		return fmt.Errorf("--bind: %v", err)
	}
	if len(cfg.FrontProxy) == 0 {
		if cfg.ProxyProtocol || cfg.ListenBind != "" {
			return fmt.Errorf("--bind and --proxy-protocol only apply to listeners behind a front proxy, and none is (use --front-proxy TYPE)")
		}
	} else if err := validateFrontProxy(cfg); err != nil {
		return err
	}
	return validatePassthrough(cfg)
}

func validateFrontProxy(cfg *config.AppConfig) error {
	if cfg.ProxyProtocol && !isLoopbackBind(cfg.FrontProxyBind()) {
		return fmt.Errorf("--proxy-protocol needs a loopback --bind (127.0.0.1 or ::1): on %s the listener would drop every client that reaches it directly", cfg.FrontProxyBind())
	}
	sni := foreignSNI(cfg)
	if sni == "" {
		return fmt.Errorf("a front proxy routes by SNI: set the tunnel SNI first (--tls-servername NAME: a name your other services do not use, or their name if the hub is routed by address with front-proxy --source-ips)")
	}
	if cfg.Domain != "" && !strings.EqualFold(sni, cfg.Domain) {
		return fmt.Errorf("with a Let's Encrypt domain (%s) the tunnel SNI must be that domain (it is %s): the proxy has to route the domain to Hedioum, or certificate renewal fails; use --tls-servername %s", cfg.Domain, sni, cfg.Domain)
	}
	used := map[int]string{}
	for _, m := range cfg.Mimics {
		used[m.Port] = fmt.Sprintf("the public port of %s", m.Type)
	}
	if cfg.DecoyPort > 0 {
		used[cfg.DecoyPort] = "the decoy sshd"
	}
	if cfg.HTTPDecoyPort > 0 {
		used[cfg.HTTPDecoyPort] = "the HTTP decoy"
	}
	for _, ty := range sortedKeys(cfg.FrontProxy) {
		local := cfg.FrontProxy[ty]
		if ty == "ssh" || !implicitTLSTypes[ty] {
			return fmt.Errorf("%s cannot be routed by SNI", ty)
		}
		if _, ok := mimicByType(cfg, ty); !ok {
			return fmt.Errorf("the foreign has no %s listener", ty)
		}
		if err := validPort(local); err != nil {
			return fmt.Errorf("%s local port: %v", ty, err)
		}
		if other, taken := used[local]; taken {
			return fmt.Errorf("%s local port %d is already %s", ty, local, other)
		}
		used[local] = fmt.Sprintf("the local port of %s", ty)
	}
	return nil
}

// sharingWarnings lists settings that work but deserve a look: a local port inside the
// kernel's ephemeral range can be held by an outgoing connection when the daemon starts
// (it retries the bind for a few seconds). A warning, not an error, because some hosts
// widen the range on purpose.
func sharingWarnings(cfg *config.AppConfig) []string {
	var out []string
	lo, hi := ephemeralRange()
	for _, ty := range sortedKeys(cfg.FrontProxy) {
		if local := cfg.FrontProxy[ty]; local >= lo && local <= hi {
			out = append(out, fmt.Sprintf("%s local port %d is inside the kernel's ephemeral port range %d-%d: an outgoing connection can hold it; --front-proxy-local %s=PORT picks another", ty, local, lo, hi, ty))
		}
	}
	return out
}

// tunnelSNIs are the names that must always reach Hedioum itself.
func tunnelSNIs(cfg *config.AppConfig) map[string]bool {
	out := map[string]bool{}
	for _, m := range cfg.Mimics {
		if m.ServerName != "" {
			out[strings.ToLower(m.ServerName)] = true
		}
	}
	if cfg.Domain != "" {
		out[strings.ToLower(cfg.Domain)] = true
	}
	return out
}

func validatePassthrough(cfg *config.AppConfig) error {
	tunnel := tunnelSNIs(cfg)
	for _, ty := range sortedKeys(cfg.SNIPassthrough) {
		routes := cfg.SNIPassthrough[ty]
		if !implicitTLSTypes[ty] {
			return fmt.Errorf("--sni-passthrough %s: only implicit-TLS listeners carry an SNI", ty)
		}
		if _, ok := mimicByType(cfg, ty); !ok {
			return fmt.Errorf("--sni-passthrough %s: the foreign has no such listener", ty)
		}
		if _, ok := cfg.FrontProxyLocal(ty); ok {
			return fmt.Errorf("--sni-passthrough %s: that listener is behind a front proxy; route by SNI there instead", ty)
		}
		if len(routes) == 0 {
			return fmt.Errorf("--sni-passthrough %s: no route", ty)
		}
		for sni, be := range routes {
			if tunnel[sni] {
				return fmt.Errorf("--sni-passthrough: %s is the tunnel SNI or the certificate domain and always stays with Hedioum", sni)
			}
			if err := validBackend(cfg, be); err != nil {
				return fmt.Errorf("--sni-passthrough %s=%s: %v", sni, be, err)
			}
		}
	}
	return nil
}

// validBackend checks a pass-through / proxy backend: host:port that does not loop back
// into one of Hedioum's own listeners.
func validBackend(cfg *config.AppConfig, be string) error {
	host, ps, err := net.SplitHostPort(be)
	if err != nil || host == "" {
		return fmt.Errorf("not HOST:PORT")
	}
	p, err := strconv.Atoi(ps)
	if err != nil || validPort(p) != nil {
		return fmt.Errorf("invalid port")
	}
	ip := net.ParseIP(host)
	if host == "localhost" || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified() || isLocalAddr(ip))) {
		for _, m := range cfg.Mimics {
			if m.Port == p {
				return fmt.Errorf("port %d is Hedioum's own %s listener (a loop)", p, m.Type)
			}
		}
	}
	return nil
}

// isLocalAddr reports whether ip is assigned to this host (a var for tests).
var isLocalAddr = func(ip net.IP) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// parsePassthrough parses "[TYPE:]SNI=HOST:PORT,..." (TYPE defaults to tls; SNI "*" =
// any SNI that is not the tunnel's). An empty spec clears.
func parsePassthrough(spec string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 || strings.TrimSpace(kv[1]) == "" {
			return nil, fmt.Errorf("%q is not [TYPE:]SNI=HOST:PORT", part)
		}
		ty, sni := "tls", strings.ToLower(strings.TrimSpace(kv[0]))
		if i := strings.Index(sni, ":"); i >= 0 {
			ty, sni = sni[:i], sni[i+1:]
		}
		if !validSNIKey(sni) {
			return nil, fmt.Errorf("%q is not a host name (or *)", sni)
		}
		if out[ty] == nil {
			out[ty] = map[string]string{}
		}
		out[ty][sni] = strings.TrimSpace(kv[1])
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// formatPassthrough renders the pass-through map as parsePassthrough reads it.
func formatPassthrough(m map[string]map[string]string) string {
	var parts []string
	for _, ty := range sortedKeys(m) {
		for _, sni := range sortedKeys(m[ty]) {
			parts = append(parts, fmt.Sprintf("%s:%s=%s", ty, sni, m[ty][sni]))
		}
	}
	return strings.Join(parts, ",")
}

func validSNIKey(s string) bool {
	if s == "*" {
		return true
	}
	if s == "" || len(s) > 253 || s[0] == '.' || s[0] == '-' || strings.HasSuffix(s, ".") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_') {
			return false
		}
	}
	return true
}

// foreignPairingToken builds the paste-only pairing token for the hub. The mimic ports
// are the public ports (front-proxied listeners keep theirs), so it is the same token
// setup-foreign prints.
func foreignPairingToken(cfg *config.AppConfig, exitIP string) string {
	return foreignPairingTokenFor(cfg, exitIP, cfg.AuthToken)
}

// foreignPairingTokenFor is the pairing token with another auth key (a user's).
func foreignPairingTokenFor(cfg *config.AppConfig, exitIP, key string) string {
	return pairing.Encode(foreignPairingTokenOf(cfg, exitIP, key))
}

// foreignPairingTokenOf is foreignPairingTokenFor before encoding.
func foreignPairingTokenOf(cfg *config.AppConfig, exitIP, key string) pairing.Token {
	eps := map[string]int{}
	for _, m := range cfg.Mimics {
		eps[m.Type] = m.Port
	}
	return pairing.Token{ExitIP: exitIP, AuthKey: key, Persona: cfg.Persona, SNI: foreignSNI(cfg), Endpoints: eps}
}

// cmdPairingToken prints the pairing token of the current foreign config.
func cmdPairingToken(args []string) {
	fs := flag.NewFlagSet("pairing-token", flag.ExitOnError)
	publicIP := fs.String("public-ip", "", "this foreign's public IP (auto-detected if empty)")
	_ = fs.Parse(args)
	cfg, err := config.LoadConfig()
	if err != nil || cfg.Role != "foreign" {
		fail("no foreign config (run this on the foreign)")
	}
	ip := *publicIP
	if ip == "" {
		if detected, derr := sysutil.GetPublicIPv4(); derr == nil {
			ip = detected
		}
	}
	if ip == "" {
		fail("could not detect this server's public IP; pass --public-ip")
	}
	if err := validIP(ip); err != nil {
		fail("--public-ip: %v", err)
	}
	fmt.Println(foreignPairingToken(cfg, ip))
}

// runForeignFrontProxyMenu is the foreign's interactive front-proxy entry.
func runForeignFrontProxyMenu(cfg *config.AppConfig) {
	var choice string
	_ = survey.AskOne(&survey.Select{
		Message: "Front proxy (nginx / HAProxy sharing a port such as 443):",
		Options: []string{
			"Choose which mimics go behind the proxy",
			"Show the nginx / HAProxy config",
			"Remove the front proxy (every listener back on its public port)",
			"Cancel",
		},
	}, &choice)
	switch {
	case strings.HasPrefix(choice, "Show"):
		showForeignFrontProxy(cfg)
	case strings.HasPrefix(choice, "Remove"):
		if len(cfg.FrontProxy) == 0 {
			color.Yellow("[!] No listener is behind a front proxy; nothing to remove.")
			return
		}
		_ = removeFrontProxy(cfg, []string{"all"})
		saveAndRestart(cfg)
		color.Yellow("[!] Remove the Hedioum entries from nginx / HAProxy: the listeners own their public ports again.")
	case strings.HasPrefix(choice, "Choose"):
		runChooseFrontProxied(cfg)
	}
}

// runChooseFrontProxied lets the operator tick the mimic types that go behind the
// proxy; local ports are assigned automatically and unticked types stay public.
func runChooseFrontProxied(cfg *config.AppConfig) {
	var types, cur []string
	for _, m := range cfg.Mimics {
		if !implicitTLSTypes[m.Type] {
			continue
		}
		types = append(types, m.Type)
		if _, ok := cfg.FrontProxyLocal(m.Type); ok {
			cur = append(cur, m.Type)
		}
	}
	if len(types) == 0 {
		color.Red("[x] The foreign has no implicit-TLS listener; enable one first (Edit Foreign Configuration).")
		return
	}
	var picked []string
	if err := survey.AskOne(&survey.MultiSelect{
		Message: "Which mimics go behind the front proxy? (space to tick; the others stay public; SSH and STARTTLS mimics cannot)",
		Options: types,
		Default: cur,
	}, &picked); err != nil {
		return
	}
	next := *cfg
	next.FrontProxy = nil
	for ty, p := range cfg.FrontProxy {
		if containsStr(picked, ty) {
			if next.FrontProxy == nil {
				next.FrontProxy = map[string]int{}
			}
			next.FrontProxy[ty] = p
		}
	}
	if len(picked) == 0 {
		_ = removeFrontProxy(&next, []string{"all"})
	} else {
		if foreignSNI(&next) == "" {
			sni := ""
			_ = survey.AskOne(&survey.Input{Message: "SNI that identifies the tunnel (a name your other services do not use):"}, &sni)
			sni = strings.TrimSpace(sni)
			if sni == "" {
				color.Red("[x] A front proxy routes by SNI; nothing was changed.")
				return
			}
			next.Mimics = append([]config.MimicListener(nil), cfg.Mimics...)
			for i := range next.Mimics {
				if next.Mimics[i].Type != "ssh" {
					next.Mimics[i].ServerName = sni
				}
			}
		}
		pp := next.ProxyProtocol
		_ = survey.AskOne(&survey.Confirm{Message: "Does your proxy send the PROXY protocol? (nginx `proxy_protocol on;`, HAProxy `send-proxy`; it only adds the client address to Hedioum's log)", Default: pp}, &pp)
		next.ProxyProtocol = pp
		if err := addFrontProxy(&next, picked); err != nil {
			color.Red("[x] %v", err)
			return
		}
	}
	if err := validateSharing(&next); err != nil {
		color.Red("[x] %v", err)
		return
	}
	for _, w := range sharingWarnings(&next) {
		color.Yellow("[!] %s", w)
	}
	*cfg = next
	saveAndRestart(cfg)
	showForeignFrontProxy(cfg)
}

// showForeignFrontProxy prints the proxy configs and the hub-side instructions.
func showForeignFrontProxy(cfg *config.AppConfig) {
	if err := printFrontProxy(os.Stdout, cfg, "both", nil, nil); err != nil {
		color.Red("[x] %v", err)
	}
}
