package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// front-proxy prints the nginx / HAProxy configuration that routes the tunnel's SNI to
// the foreign's front-proxied listeners, so the tunnel and other services can share a
// public port such as 443. It only prints: it never edits the proxy's files.
//
// Unless the operator names a backend for the other traffic (--backend), the default
// route points at Hedioum's own listener too: a client without the tunnel SNI then gets
// Hedioum's real TLS and decoy, exactly as when Hedioum owned the port itself.

// frontEntry is one front-proxied listener: the proxy listens on Public and sends the
// tunnel's SNI to Upstream.
type frontEntry struct {
	Type     string
	Public   int
	Upstream string
}

// frontEntries lists the front-proxied listeners, sorted by public port.
func frontEntries(cfg *config.AppConfig) []frontEntry {
	var out []frontEntry
	for _, m := range cfg.Mimics {
		if local, ok := cfg.FrontProxyLocal(m.Type); ok {
			out = append(out, frontEntry{Type: m.Type, Public: m.Port, Upstream: net.JoinHostPort(cfg.FrontProxyBind(), strconv.Itoa(local))})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Public < out[j].Public })
	return out
}

// frontPlan is everything the printers need.
type frontPlan struct {
	SNI           string
	ProxyProtocol bool
	Entries       []frontEntry
	Backends      map[int]string // public port -> the operator's other service; absent = Hedioum
	// Sources, when set, routes by the connecting address instead of the SNI: these
	// addresses (the hub) always reach the tunnel whatever SNI they send, and the SNI map
	// no longer names the tunnel, so the tunnel can share an SNI with a real service.
	Sources []string
}

// defaultBackend is where a public port sends traffic without the tunnel SNI.
func (p frontPlan) defaultBackend(e frontEntry) (addr string, own bool) {
	if be, ok := p.Backends[e.Public]; ok {
		return be, false
	}
	return e.Upstream, true
}

// parseBackends reads --backend: "HOST:PORT" for every proxied port, or
// "PORT=HOST:PORT,..." per public port.
func parseBackends(cfg *config.AppConfig, spec string, entries []frontEntry) (map[int]string, error) {
	out := map[int]string{}
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return out, nil
	}
	ports := map[int]bool{}
	for _, e := range entries {
		ports[e.Public] = true
	}
	if !strings.Contains(spec, "=") {
		if err := validBackend(cfg, spec); err != nil {
			return nil, fmt.Errorf("%s: %v", spec, err)
		}
		for p := range ports {
			out[p] = spec
		}
		return out, nil
	}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		p, err := strconv.Atoi(strings.TrimSpace(kv[0]))
		if len(kv) != 2 || err != nil {
			return nil, fmt.Errorf("%q is not PORT=HOST:PORT", part)
		}
		if !ports[p] {
			return nil, fmt.Errorf("port %d is not a front-proxied public port", p)
		}
		be := strings.TrimSpace(kv[1])
		if err := validBackend(cfg, be); err != nil {
			return nil, fmt.Errorf("%s: %v", be, err)
		}
		out[p] = be
	}
	return out, nil
}

// proxyTimeout keeps idle tunnel pipes open: well above the hub's 20-45 s keep-alive
// ping, so the proxy never cuts a healthy pipe.
const proxyTimeout = "10m"

// nginxConfig renders the nginx stream configuration.
func nginxConfig(p frontPlan) string {
	var b strings.Builder
	b.WriteString("# nginx (needs the stream and ssl_preread modules; Debian/Ubuntu: libnginx-mod-stream).\n")
	b.WriteString("# If a stream server already listens on one of these ports with ssl_preread, do not add a\n")
	b.WriteString("# second one: add the tunnel line to its map and check its default.\n")
	if p.ProxyProtocol {
		b.WriteString("# `proxy_protocol on;` sends the PROXY header to EVERY upstream of that server: a --backend\n")
		b.WriteString("# must accept it too (xray: acceptProxyProtocol), or turn the PROXY protocol off on both sides.\n")
	}
	b.WriteString("stream {\n")
	for _, e := range p.Entries {
		be, own := p.defaultBackend(e)
		v := fmt.Sprintf("$hedioum_%d", e.Public)
		fmt.Fprintf(&b, "    # %s: public port %d -> Hedioum listener %s\n", e.Type, e.Public, e.Upstream)
		fmt.Fprintf(&b, "    map $ssl_preread_server_name %s {\n", v)
		if len(p.Sources) == 0 {
			fmt.Fprintf(&b, "        %s  %s;   # the tunnel\n", p.SNI, e.Upstream)
		}
		if own {
			fmt.Fprintf(&b, "        default  %s;   # Hedioum answers other clients itself (put your other service here)\n", be)
		} else {
			fmt.Fprintf(&b, "        default  %s;   # your other service\n", be)
		}
		b.WriteString("    }\n")
		pass := v
		if len(p.Sources) > 0 {
			pass = fmt.Sprintf("$hedioum_src_%d", e.Public)
			fmt.Fprintf(&b, "    map $remote_addr %s {   # the hub's addresses reach the tunnel whatever SNI they send\n", pass)
			for _, ip := range p.Sources {
				fmt.Fprintf(&b, "        %s  %s;\n", ip, e.Upstream)
			}
			fmt.Fprintf(&b, "        default  %s;\n", v)
			b.WriteString("    }\n")
		}
		b.WriteString("    server {\n")
		fmt.Fprintf(&b, "        listen %d;\n", e.Public)
		fmt.Fprintf(&b, "        listen [::]:%d;   # IPv6; remove if this host has no IPv6\n", e.Public)
		b.WriteString("        ssl_preread on;\n")
		fmt.Fprintf(&b, "        proxy_pass %s;\n", pass)
		b.WriteString("        proxy_connect_timeout 5s;\n")
		fmt.Fprintf(&b, "        proxy_timeout %s;\n", proxyTimeout)
		if p.ProxyProtocol {
			b.WriteString("        proxy_protocol on;\n")
		}
		b.WriteString("    }\n")
	}
	b.WriteString("}\n# Then: nginx -t && systemctl reload nginx\n")
	return b.String()
}

// haproxyConfig renders the HAProxy configuration (TCP passthrough, TLS not terminated).
func haproxyConfig(p frontPlan) string {
	var b strings.Builder
	b.WriteString("# HAProxy (mode tcp: TLS is passed through, not terminated)\n")
	for _, e := range p.Entries {
		be, own := p.defaultBackend(e)
		hb := "hedioum_" + strings.ReplaceAll(e.Type, "-", "_")
		def := hb
		if !own {
			def = fmt.Sprintf("other_%d", e.Public)
		}
		fmt.Fprintf(&b, "frontend hedioum_%d\n", e.Public)
		fmt.Fprintf(&b, "    bind :::%d v4v6   # IPv4 + IPv6; use `bind :%d` if this host has no IPv6\n", e.Public, e.Public)
		b.WriteString("    mode tcp\n")
		fmt.Fprintf(&b, "    timeout client %s\n", proxyTimeout)
		b.WriteString("    tcp-request inspect-delay 5s\n")
		b.WriteString("    tcp-request content accept if { req_ssl_hello_type 1 }\n")
		if len(p.Sources) > 0 {
			fmt.Fprintf(&b, "    use_backend %s if { src %s }\n", hb, strings.Join(p.Sources, " "))
		} else {
			fmt.Fprintf(&b, "    use_backend %s if { req_ssl_sni -i %s }\n", hb, p.SNI)
		}
		fmt.Fprintf(&b, "    default_backend %s\n\n", def)
		send := ""
		if p.ProxyProtocol {
			send = " send-proxy"
		}
		writeHAProxyBackend(&b, hb, e.Upstream, send)
		if !own {
			writeHAProxyBackend(&b, def, be, "")
		}
	}
	return b.String()
}

func writeHAProxyBackend(b *strings.Builder, name, addr, send string) {
	fmt.Fprintf(b, "backend %s\n", name)
	b.WriteString("    mode tcp\n")
	b.WriteString("    timeout connect 5s\n")
	fmt.Fprintf(b, "    timeout server %s\n", proxyTimeout)
	fmt.Fprintf(b, "    server s1 %s%s\n\n", addr, send)
}

// sourceRoutingWarnings are the trade-offs of routing the hub by its address; they are
// printed as comments at the top of the configuration, where the operator sees them.
func sourceRoutingWarnings(cfg *config.AppConfig, backends map[int]string, entries []frontEntry) []string {
	out := []string{
		"routed by source address: EVERY connection from a listed address to these ports goes to the tunnel, whatever its SNI. Anything else on the hub host (a browser, a monitor, a panel client) that reaches the real service on these ports from that address breaks.",
		"routed by source address: the same IP, port and SNI now answer with two different TLS servers (Hedioum's to the hub, the real service's to everyone else). A censor that can connect from the hub's address, or compare what both sides see, can notice the difference.",
		"routed by source address: if the hub's outgoing address changes (a new IP, NAT, a second uplink), its pipes silently reach the real service instead of the tunnel and fail. Update this list and reload the proxy when it changes; it only works when the hub reaches the proxy directly (no CDN or relay in between).",
	}
	if len(backends) == 0 {
		out = append(out, "no --backend given: clients that are not on the list still reach Hedioum, so routing by source changes nothing until the default route points at the real service (re-run with --backend HOST:PORT).")
	} else {
		for _, e := range entries {
			if _, ok := backends[e.Public]; !ok {
				out = append(out, fmt.Sprintf("port %d has no --backend: clients not on the list still reach Hedioum there.", e.Public))
			}
		}
	}
	if cfg.Domain != "" {
		out = append(out, fmt.Sprintf("Let's Encrypt (%s): the TLS-ALPN-01 check comes from Let's Encrypt's addresses, not the hub's, so it reaches the real service and Hedioum cannot renew its certificate through these ports. Keep port 80 (HTTP-01) on Hedioum's HTTP decoy, forward /.well-known/acme-challenge/ to it, or let the real service hold the certificate.", cfg.Domain))
	}
	return out
}

// printFrontProxy prints the proxy configuration (kind nginx, haproxy or both) and the
// notes for the hub and for Let's Encrypt.
func printFrontProxy(w io.Writer, cfg *config.AppConfig, kind string, backends map[int]string, sources []string) error {
	if err := validateSharing(cfg); err != nil {
		return err
	}
	entries := frontEntries(cfg)
	if len(entries) == 0 {
		if len(sources) > 0 {
			return fmt.Errorf("--source-ips needs a listener behind the front proxy, and none is: routing by source only chooses between the tunnel and the real service on a proxied TLS port (edit-foreign --front-proxy TYPE first)")
		}
		return fmt.Errorf("no listener is behind a front proxy (edit-foreign --front-proxy TYPE, or the menu)")
	}
	for _, warn := range sharingWarnings(cfg) {
		fmt.Fprintf(w, "# WARNING: %s\n", warn)
	}
	if len(sources) > 0 {
		for _, warn := range sourceRoutingWarnings(cfg, backends, entries) {
			fmt.Fprintf(w, "# WARNING: %s\n", warn)
		}
	}
	p := frontPlan{SNI: foreignSNI(cfg), ProxyProtocol: cfg.ProxyProtocol, Entries: entries, Backends: backends, Sources: sources}
	fmt.Fprintln(w, "# Front-proxy configuration (printed only; nothing was changed)")
	if len(backends) == 0 {
		fmt.Fprintln(w, "# No --backend given: the default route goes to Hedioum too, so a client without the tunnel")
		fmt.Fprintln(w, "# SNI still gets Hedioum's real TLS and decoy. To share the port, replace that default with")
		fmt.Fprintln(w, "# your other service, or re-run with --backend HOST:PORT.")
	}
	fmt.Fprintln(w)
	if kind != "haproxy" {
		fmt.Fprintln(w, nginxConfig(p))
	}
	if kind != "nginx" {
		fmt.Fprintln(w, haproxyConfig(p))
	}
	if len(sources) > 0 {
		fmt.Fprintf(w, "# Hub: the public ports do not change; the hub may keep the SNI %s (it is routed by its address).\n", p.SNI)
		return nil
	}
	fmt.Fprintf(w, "# Hub: the public ports do not change; the hub must send the SNI %s:\n", p.SNI)
	fmt.Fprintf(w, "#   hedioum-tunnel edit-node --alias NAME --tls-servername %s\n", p.SNI)
	fmt.Fprintln(w, "#   (or re-pair with the token from `hedioum-tunnel pairing-token` on this foreign)")
	if cfg.Domain != "" {
		on443 := false
		for _, e := range entries {
			on443 = on443 || e.Public == 443
		}
		fmt.Fprintf(w, "# Let's Encrypt (%s): the tunnel SNI is the domain, so the proxy routes it to Hedioum.\n", cfg.Domain)
		if !on443 {
			fmt.Fprintln(w, "# No proxied listener is on port 443, so the TLS-ALPN-01 check cannot reach Hedioum there.")
		}
		fmt.Fprintf(w, "# HTTP-01 uses port 80: leave it to Hedioum's HTTP decoy (now %d), or forward\n", cfg.HTTPDecoyPort)
		fmt.Fprintln(w, "# /.well-known/acme-challenge/ from the web server that owns port 80 to it.")
	}
	return nil
}

// frontProxyRequest is what the command line and the menu both ask for.
type frontProxyRequest struct {
	Kind      string // nginx | haproxy | both
	Backend   string // --backend spec, "" = Hedioum itself
	SourceIPs string // --source-ips spec, "" = route by SNI
}

// runFrontProxy validates a request and prints the configuration: the single path
// behind both `front-proxy` and the menu.
func runFrontProxy(w io.Writer, cfg *config.AppConfig, req frontProxyRequest) error {
	switch req.Kind {
	case "nginx", "haproxy", "both":
	default:
		return fmt.Errorf("--kind must be nginx or haproxy")
	}
	bes, err := parseBackends(cfg, req.Backend, frontEntries(cfg))
	if err != nil {
		return fmt.Errorf("--backend: %v", err)
	}
	var sources []string
	if strings.TrimSpace(req.SourceIPs) != "" {
		if sources, err = parseSourceIPs(req.SourceIPs); err != nil {
			return fmt.Errorf("--source-ips: %v", err)
		}
		if len(sources) == 0 {
			return fmt.Errorf("--source-ips: give at least one exact IP address")
		}
	}
	return printFrontProxy(w, cfg, req.Kind, bes, sources)
}

// cmdFrontProxy prints the front-proxy configuration for this foreign.
func cmdFrontProxy(args []string) {
	fs := flag.NewFlagSet("front-proxy", flag.ExitOnError)
	kind := fs.String("kind", "nginx", "front proxy: nginx | haproxy")
	sourceIPs := fs.String("source-ips", "", "comma separated exact IPs of the Iran hub(s): route them to the tunnel by source address instead of the SNI, so the tunnel can share an SNI with a real service (see the printed warnings)")
	backend := fs.String("backend", "", "where clients without the tunnel SNI go: HOST:PORT, or PORT=HOST:PORT,... per public port (default: Hedioum itself)")
	_ = fs.Parse(args)
	if *kind != "nginx" && *kind != "haproxy" {
		fail("--kind must be nginx or haproxy")
	}
	cfg, err := config.LoadConfig()
	if err != nil || cfg.Role != "foreign" {
		fail("no foreign config (run this on the foreign server)")
	}
	if err := runFrontProxy(os.Stdout, cfg, frontProxyRequest{Kind: *kind, Backend: *backend, SourceIPs: *sourceIPs}); err != nil {
		fail("%v", err)
	}
	if *sourceIPs != "" {
		fmt.Fprintln(os.Stderr, "[!] Routing by source address has trade-offs: read the WARNING lines at the top before using it.")
	}
}

// parseSourceIPs validates a comma separated list of exact IP addresses.
func parseSourceIPs(spec string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		ip := net.ParseIP(part)
		if ip == nil {
			return nil, fmt.Errorf("%q is not an IP address (exact addresses only, no ranges)", part)
		}
		if k := ip.String(); !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out, nil
}
