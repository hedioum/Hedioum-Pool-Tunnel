package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/AlecAivazis/survey/v2"
	"github.com/fatih/color"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
)

// --- interactive edit helpers (every prompt pre-fills the current value; Enter keeps it) ---

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func promptIntDefault(msg string, def int) int {
	var s string
	survey.AskOne(&survey.Input{Message: msg, Default: strconv.Itoa(def)}, &s)
	if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
		return v
	}
	return def
}

// promptPortDefault is promptIntDefault for a port: it re-asks until the value is
// within 1..65535 (blank keeps the default).
func promptPortDefault(msg string, def int) int {
	s := strconv.Itoa(def)
	survey.AskOne(&survey.Input{Message: msg, Default: s}, &s, survey.WithValidator(validatePortInput))
	return clampPort(s, def)
}

func promptStrDefault(msg, def string) string {
	v := def
	survey.AskOne(&survey.Input{Message: msg, Default: def}, &v)
	return strings.TrimSpace(v)
}

func selectDefault(msg string, opts []string, def string) string {
	var v string
	survey.AskOne(&survey.Select{Message: msg, Options: opts, Default: def}, &v)
	if v == "" {
		return def
	}
	return v
}

// promptTokenChange asks whether to rotate the auth token; keeps the current one on No.
func promptTokenChange(current string) (string, bool) {
	change := false
	survey.AskOne(&survey.Confirm{Message: "Change (rotate) the auth token?", Default: false}, &change)
	if !change {
		return current, false
	}
	return sysutil.GenerateSecureToken(), true
}

// editIranNode re-asks each add-node question for an existing node, pre-filled with
// its current values, and updates it in place.
func editIranNode(cfg *config.AppConfig, node config.ForeignNode) bool {
	color.HiBlue("\n--- Edit Node %q (press Enter to keep the current value) ---\n", node.Alias)
	ports := currentNodePorts(node)

	var promptErr error
	ask := func(prompt survey.Prompt, answer any, opts ...survey.AskOpt) {
		if promptErr == nil {
			promptErr = survey.AskOne(prompt, answer, opts...)
		}
	}
	text := func(message, def string, opts ...survey.AskOpt) string {
		value := def
		ask(&survey.Input{Message: message, Default: def}, &value, opts...)
		return strings.TrimSpace(value)
	}
	number := func(message string, def int, opts ...survey.AskOpt) int {
		value, err := strconv.Atoi(text(message, strconv.Itoa(def), opts...))
		if err != nil {
			return def
		}
		return value
	}
	ip := text("Foreign Egress IP/host:", nodeTargetIP(node))
	if promptErr != nil {
		return false
	}
	types := askMimics(splitCSV(nodeMimicTypesCSV(node)))
	if types == nil {
		return false
	}
	portMap := currentNodePorts(node)
	for _, ty := range types {
		portMap[ty] = number(fmt.Sprintf("  %s port:", ty), ports[ty], survey.WithValidator(validatePortInput))
	}
	sni := text("TLS SNI (foreign domain; blank = none):", firstEndpointSNI(node))
	socks := number("Local SOCKS5 bind port:", node.LocalSocksPort, survey.WithValidator(validatePortInput))
	minC := number("Min warm-up connections:", node.MinConnections)
	maxC := number("Max connections:", node.MaxConnections)
	bw := number("Per-connection Mbps cap:", node.BandwidthLimitMbps)
	jit := number("Bandwidth jitter Mbps:", node.BandwidthJitterMbps)
	var rotate bool
	ask(&survey.Confirm{Message: "Change (rotate) the auth token?"}, &rotate)
	if promptErr != nil {
		return false
	}
	tok := node.AuthToken
	if rotate {
		tok = sysutil.GenerateSecureToken()
		color.Yellow("[!] New token: %s — update the foreign server to match.", tok)
	}

	cfg.UpdateForeignNode(editedNode(node, socks, tok, buildEndpoints(ip, types, portMap, sni), minC, maxC, bw, jit))
	color.Green("[✓] Node %q updated (target %s, mimics: %s).", node.Alias, ip, strings.Join(types, ","))
	return true
}

// editedNode applies the answers of the interactive edit to a copy of node.
// Settings the wizard does not ask about (SOCKS bind address, TUN, DNS,
// gateway, legacy target fields) are kept as they were.
func editedNode(node config.ForeignNode, socks int, token string, eps []config.Endpoint, minC, maxC, bw, jit int) config.ForeignNode {
	n := node
	n.LocalSocksPort = socks
	n.AuthToken = token
	n.Endpoints = eps
	n.MinConnections = minC
	n.MaxConnections = maxC
	n.BandwidthLimitMbps = bw
	n.BandwidthJitterMbps = jit
	return n
}

// editForeignConfig re-asks each foreign setup question, pre-filled with the current
// values, and updates the config in place. It returns false (and leaves cfg unchanged)
// when the result does not fit the port-sharing settings, so nothing is saved.
func editForeignConfig(cfg *config.AppConfig) bool {
	orig := cloneSharingState(cfg)
	color.HiBlue("\n--- Edit Foreign Configuration (press Enter to keep the current value) ---\n")
	ports := currentForeignPorts(cfg)

	types := promptMimicsWithDefault(splitCSV(mimicTypesCSV(cfg.Mimics)))
	portMap := conventionalPorts()
	for _, ty := range types {
		portMap[ty] = promptIntDefault(fmt.Sprintf("  %s port:", ty), ports[ty])
	}
	decoyDefault := cfg.DecoyPort
	if decoyDefault == 0 {
		decoyDefault = 2022
	}
	decoyPort := decoyDefault
	if containsStr(types, "ssh") {
		decoyPort = promptIntDefault("Decoy sshd port:", decoyDefault)
	}
	sni := promptStrDefault("TLS SNI/CN (blank = none):", firstServerName(cfg.Mimics))
	domain := promptStrDefault("Domain for a real certificate (blank = self-signed):", cfg.Domain)
	email := cfg.ACMEEmail
	if domain != "" {
		email = promptStrDefault("Let's Encrypt account email (optional):", cfg.ACMEEmail)
	}
	styleDef := cfg.DecoyStyle
	if styleDef == "" {
		styleDef = "apache"
	}
	style := selectDefault("Decoy persona for unauthorized probes:", []string{"apache", "directadmin"}, styleDef)
	modeDef := cfg.EgressIPMode
	if modeDef == "" {
		modeDef = "ipv4"
	}
	mode := selectDefault("Egress IP mode:", []string{"ipv4", "ipv6", "dual"}, modeDef)
	tok, changed := promptTokenChange(cfg.AuthToken)
	if changed {
		color.Yellow("[!] New token: %s — update every Iran hub node that dials this server.", tok)
	}

	cfg.Mimics = buildForeignMimicList(types, portMap, decoyPort, sni)
	cfg.ForeignListenPort = portMap["ssh"]
	cfg.DecoyPort = decoyPort
	cfg.Domain = domain
	cfg.ACMEEmail = email
	cfg.DecoyStyle = style
	cfg.EgressIPMode = mode
	cfg.AuthToken = tok
	if !checkSharingAfterEdit(cfg) {
		*cfg = *orig
		color.Red("[x] Nothing was saved.")
		return false
	}
	color.Green("[✓] Foreign configuration updated (mimics: %s, domain: %q, style: %s).", strings.Join(types, ","), domain, style)
	return true
}

// checkSharingAfterEdit keeps the port-sharing settings in step with an edited mimic
// set: entries for removed mimics are dropped, and a front proxy that no longer fits
// (for example a new domain that differs from the tunnel SNI) is refused. The ports
// asked above are always the public ports; a front-proxied listener keeps its local port.
func checkSharingAfterEdit(cfg *config.AppConfig) bool {
	for _, n := range pruneSharing(cfg) {
		color.Yellow("[!] %s", n)
	}
	if err := validateSharing(cfg); err != nil {
		color.Red("[x] Port sharing: %v", err)
		return false
	}
	for _, w := range sharingWarnings(cfg) {
		color.Yellow("[!] %s", w)
	}
	if len(cfg.FrontProxy) > 0 {
		color.Cyan("[i] A front proxy is in use: print its config again (Advanced Settings > Front proxy > Show) in case the SNI or ports changed.")
	}
	return true
}

// cloneSharingState copies cfg deeply enough to undo an edit of the foreign settings
// (the mimic list and the port-sharing maps, which pruneSharing changes in place).
func cloneSharingState(cfg *config.AppConfig) *config.AppConfig {
	c := *cfg
	c.Mimics = append([]config.MimicListener(nil), cfg.Mimics...)
	if cfg.FrontProxy != nil {
		c.FrontProxy = map[string]int{}
		for k, v := range cfg.FrontProxy {
			c.FrontProxy[k] = v
		}
	}
	if cfg.SNIPassthrough != nil {
		c.SNIPassthrough = map[string]map[string]string{}
		for ty, routes := range cfg.SNIPassthrough {
			c.SNIPassthrough[ty] = map[string]string{}
			for k, v := range routes {
				c.SNIPassthrough[ty][k] = v
			}
		}
	}
	return &c
}
