package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// AppConfig represents the root structure of the application configuration
type AppConfig struct {
	ReverseHub *ReverseHub `json:"reverse_hub,omitempty"`
	Role       string      `json:"role"` // "iran", "foreign" or "relay" (v0.14)

	// Foreign Node specific properties
	ForeignListenPort int    `json:"foreign_listen_port,omitempty"`
	AuthToken         string `json:"auth_token,omitempty"`
	// EgressIPMode controls how the foreign node dials the open internet:
	// "ipv4" (default, no v6 identity leak), "ipv6", or "dual". EgressBindIP
	// optionally pins the source IP on multi-IP servers.
	EgressIPMode string `json:"egress_ip_mode,omitempty"`
	EgressBindIP string `json:"egress_bind_ip,omitempty"`
	// EgressUpstream hands the foreign's outgoing traffic (TCP and UDP) to a SOCKS5
	// proxy ("IP:port", e.g. the mixed/socks inbound of 3x-ui or xray on 127.0.0.1)
	// instead of dialing the destination directly ("freedom"). Routing decisions (direct,
	// WARP) then belong to that proxy. Empty = direct. It must be a loopback IP unless
	// EgressUpstreamRemote is set.
	EgressUpstream string `json:"egress_upstream,omitempty"`
	// EgressUpstreamRemote allows an upstream that is not on this host. Off by default:
	// the hop to the proxy is plain SOCKS5, unauthenticated and unencrypted.
	EgressUpstreamRemote bool `json:"egress_upstream_allow_remote,omitempty"`
	// EgressUpstreamNames sends TCP destinations to the upstream by name instead of
	// the address the foreign vetted, so domain rules in the proxy match. The proxy then
	// resolves the name again, so it must refuse private and loopback addresses itself.
	EgressUpstreamNames bool `json:"egress_upstream_names,omitempty"`
	// DecoyPort is the local port the real sshd was relocated to; unauthorized
	// probes on the public listen port are proxied here. Default 2022.
	DecoyPort int `json:"decoy_port,omitempty"`
	// HTTPDecoyPort serves a plaintext Apache "It works" page so the server looks
	// like an ordinary web host to IP-reputation scanners. Default 80; a negative
	// value disables it.
	HTTPDecoyPort int `json:"http_decoy_port,omitempty"`
	// Domain, when set, makes the TLS mimic present a real Let's Encrypt certificate
	// for this domain (via ACME) instead of the self-signed cert — the strongest
	// defence against passive cert fingerprinting. Requires the domain's A/AAAA
	// records to point at this server. Empty = self-signed (still works, less safe).
	Domain string `json:"domain,omitempty"`
	// ACMEEmail is the optional Let's Encrypt account email (expiry notices).
	ACMEEmail string `json:"acme_email,omitempty"`
	// DecoyStyle selects the camouflage persona served to unauthorized probes:
	// "apache" (default, the Apache2 Ubuntu default page) or "directadmin" (a
	// DirectAdmin hosting box — "webserver is functioning normally" on the web ports
	// and the DirectAdmin panel on :2222).
	DecoyStyle string `json:"decoy_style,omitempty"`
	// LegacyHubs decides whether silent peers get a grace period for hubs of
	// v0.11 and older, which a current hub does not need: "auto" (default; kept
	// for 7 days after the last such hub authenticated), "on" or "off". Without
	// the grace a banner-only probe gets sshd's or Dovecot's answer at once.
	LegacyHubs string `json:"legacy_hubs,omitempty"`
	// Persona is the coherent server identity the foreign wears — "cpanel",
	// "directadmin", or "devops" — which determines the mimic set (SSH + 9). Empty
	// means a custom mimic set was chosen explicitly (via --mimics) rather than a
	// persona. Recorded so edit/status can show it and re-resolve it.
	Persona string `json:"persona,omitempty"`
	// Mimics lists the camouflage listeners the foreign runs (SSH, TLS, ...). If
	// empty, a single SSH listener is synthesized from ForeignListenPort/DecoyPort.
	Mimics []MimicListener `json:"mimics,omitempty"`
	// FrontProxy puts mimic listeners behind a TCP front proxy (nginx stream, HAProxy)
	// that owns their public port and routes by TLS SNI. It maps a mimic type to the
	// LOCAL port its listener binds on ListenBind; the mimic's Port stays the public
	// port the hub dials (and the proxy listens on). Empty = no front proxy.
	FrontProxy map[string]int `json:"front_proxy,omitempty"`
	// ListenBind is the address the front-proxied listeners bind to ("" = 127.0.0.1).
	// It does not affect listeners that are not behind the proxy.
	ListenBind string `json:"listen_bind,omitempty"`
	// ProxyProtocol makes the front-proxied listeners require a PROXY protocol header
	// (v1 or v2), as sent by nginx `proxy_protocol on;` / HAProxy `send-proxy`. Only
	// allowed with a loopback ListenBind.
	ProxyProtocol bool `json:"proxy_protocol,omitempty"`
	// SNIPassthrough is the native alternative to a front proxy: the listener of a
	// mimic type keeps its public port, reads the TLS ClientHello SNI and forwards
	// connections whose SNI is listed, raw and unmodified, to a local backend (a panel,
	// xray, a website). Keyed by mimic type, then by lower-case SNI ("*" = any SNI
	// other than the tunnel's) to "host:port". The tunnel SNI, the ACME domain and
	// hellos without SNI always stay with Hedioum. Empty = off.
	SNIPassthrough map[string]map[string]string `json:"sni_passthrough,omitempty"`

	// Iran Node specific properties. A relay (role "relay") also keeps its upstream
	// foreigns here: one node per foreign, its AuthToken is the relay key the foreign
	// gave in its relay token, and LocalSocksPort is unused (0).
	ForeignNodes []ForeignNode `json:"foreign_nodes,omitempty"`
	// Relay (role "relay") also uses the foreign-side inbound fields above (Mimics,
	// ports, persona, decoys, Domain, FrontProxy, ProxyProtocol) for the apps' pipes.
}

// FrontProxyLocal returns the local port of a front-proxied listener type. SSH has no
// SNI, so it is never behind the proxy.
func (c *AppConfig) FrontProxyLocal(ty string) (int, bool) {
	if ty == "ssh" {
		return 0, false
	}
	p, ok := c.FrontProxy[ty]
	return p, ok && p > 0
}

// FrontProxyBind is the address front-proxied listeners bind to.
func (c *AppConfig) FrontProxyBind() string {
	if c.ListenBind == "" {
		return "127.0.0.1"
	}
	return c.ListenBind
}

// MimicListener is one camouflage listener on the foreign node.
type MimicListener struct {
	Type       string `json:"type"`                  // "ssh" | "tls" | "smtp" | "imap"
	Port       int    `json:"port"`                  // public listen port
	Decoy      string `json:"decoy,omitempty"`       // decoy backend; "" = protocol default
	ServerName string `json:"server_name,omitempty"` // TLS SNI/CN (optional)
}

// Endpoint is one way the hub reaches a foreign node (a target port + mimic). A
// node's endpoints share one SOCKS port and one pool; the dialer spreads pipes
// across them with a fluctuating mimic distribution.
type Endpoint struct {
	Target     string `json:"target"`                // "host:port"
	Mimic      string `json:"mimic"`                 // "ssh" | "tls" | "smtp" | "imap"
	ServerName string `json:"server_name,omitempty"` // TLS SNI
}

// ForeignNode defines the connection parameters for upstream egress servers
type ForeignNode struct {
	ReverseListener *ReverseListener `json:"reverse_listener,omitempty"`
	Alias           string           `json:"alias"`
	TargetIP        string           `json:"target_ip"`
	TargetPort      int              `json:"target_port"`
	LocalSocksPort  int              `json:"local_socks_port"`
	// SocksBind is the address the local SOCKS5 listener binds to. Default
	// "127.0.0.1" keeps it private to the host (the X-UI/Xray colocated case). Set
	// it to the container's veth IP (or "0.0.0.0") when the hub runs in a container
	// and clients on the LAN/router must reach the SOCKS port — only ever on a
	// trusted network, since a non-loopback bind exposes an open proxy.
	SocksBind string `json:"socks_bind,omitempty"`
	// SocksAllow lists extra client networks (CIDRs) served on a non-loopback
	// SOCKS bind, beyond the private, loopback, link-local and CGNAT ranges and the
	// host's own addresses that are always served: a LAN with global IPv6
	// addresses, or a panel on another server reaching the hub through a
	// firewall allow-list. "0.0.0.0/0" and "::/0" serve everyone (an open proxy:
	// only behind a firewall).
	SocksAllow []string `json:"socks_allow,omitempty"`
	// TUN mode (optional, per node — mirrors the per-node SOCKS port). When enabled,
	// this node also exposes an OS-level virtual interface whose traffic is tunnelled
	// to THIS node's foreign exit. Each node gets its own interface name and /24 so
	// multiple foreign nodes never collide. It never becomes the host default route;
	// traffic reaches it via policy routing / Xray sendThrough / an upstream router.
	TunEnabled bool   `json:"tun_enabled,omitempty"`
	TunName    string `json:"tun_name,omitempty"` // e.g. "hedioum0"
	TunAddr    string `json:"tun_addr,omitempty"` // e.g. "10.200.0.1/24" (the .1 is this node's gateway IP)
	// DNSEnabled runs a small DNS forwarder on the TUN gateway IP:53 that resolves
	// through the tunnel (no DNS leak), for gateway/router clients of this node.
	DNSEnabled bool `json:"dns_enabled,omitempty"`
	// Gateway mode (implies TUN). When enabled, the container/host forwards every
	// packet that arrives on its LAN-facing interface into this node's TUN — turning
	// the node into a transparent L3 gateway, like a WireGuard/L2TP egress interface.
	// The upstream router decides WHAT reaches it (via routing marks); the node just
	// tunnels whatever transit traffic arrives, so it needs no list of LAN subnets.
	GatewayEnabled bool `json:"gateway_enabled,omitempty"`
	// GatewayIface is the LAN-facing interface to key the forwarding rule on (the
	// `iif`). Empty = auto-detect the primary non-loopback, non-TUN link (usually
	// "eth0" inside a container).
	GatewayIface string `json:"gateway_iface,omitempty"`
	// GatewayLAN optionally scopes gateway forwarding to these source subnets as
	// defense-in-depth. Empty = forward all transit from GatewayIface (the iif rule
	// already does the right thing). Not required.
	GatewayLAN []string `json:"gateway_lan,omitempty"`
	// Endpoints are the (target, mimic) pairs this one SOCKS port is served by. If
	// empty, a single SSH endpoint is synthesized from TargetIP/TargetPort.
	Endpoints           []Endpoint `json:"endpoints,omitempty"`
	MinConnections      int        `json:"min_connections"`       // Establishes the baseline warm-up pool size
	MaxConnections      int        `json:"max_connections"`       // Dynamically customizes pool sizing per server
	BandwidthLimitMbps  int        `json:"bandwidth_limit_mbps"`  // Target speed (Mbps) per physical connection before scale-up
	BandwidthJitterMbps int        `json:"bandwidth_jitter_mbps"` // Variance to evade DPI patterns (Chaos Mesh)
	AuthToken           string     `json:"auth_token"`
	// DeviceKey, if set, is the key the app's device id is made from instead of
	// AuthToken: an app on a relay logs in with a key derived for that relay, and its
	// device id stays the one of its own key on every route. Never saved.
	DeviceKey string `json:"-"`
	// E2EKey and E2ERelayID, if set, put the inner layer (internal/e2e) on every stream:
	// the user's own key and the id of the relay the pipes go to. Never saved.
	E2EKey     string `json:"-"`
	E2ERelayID string `json:"-"`
	// AdaptiveMbps (relay upstreams) lets the per-pipe cap follow the load between the
	// hub profile and the app profile instead of the fixed BandwidthLimitMbps.
	AdaptiveMbps bool `json:"adaptive_mbps,omitempty"`
}

// getConfigPath determines the storage destination for the configuration.
// Production uses /etc/hedioum; when running as root we always use it (SaveConfig
// creates it) so a fresh install does not accidentally write the config to the
// current working directory. Non-root dev falls back to the local directory.
func getConfigPath() string {
	const prodDir = "/etc/hedioum"
	const fileName = "hedioum.json"

	if stat, err := os.Stat(prodDir); err == nil && stat.IsDir() {
		return filepath.Join(prodDir, fileName)
	}
	if os.Geteuid() == 0 {
		return filepath.Join(prodDir, fileName)
	}
	return fileName
}

// configPath is the config file location; a variable so tests can redirect it.
var configPath = getConfigPath

// ErrNoConfig means no configuration file exists yet (a fresh install). Any
// other LoadConfig error means a file exists but cannot be used, and callers
// must not overwrite it with a new configuration.
var ErrNoConfig = errors.New("configuration file does not exist")

// Path returns the configuration file path.
func Path() string { return configPath() }

// LoadConfig reads the configuration state from the persistent storage layer.
// It returns ErrNoConfig when the file does not exist.
func LoadConfig() (*AppConfig, error) {
	path := configPath()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoConfig
	}
	if err != nil {
		return nil, err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid configuration (the previous version is kept as %s.bak): %w", path, path, err)
	}
	return cfg, nil
}

// parseConfig unmarshals config JSON and applies backward-compatible defaults.
// Separated from disk I/O so it is unit-testable.
func parseConfig(data []byte) (*AppConfig, error) {
	var cfg AppConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}

	// --- Backward Compatibility & Fallback Logic ---
	// Ensures existing deployments won't crash due to missing fields in old JSON configs.
	if cfg.Role == "foreign" && cfg.EgressIPMode == "" {
		cfg.EgressIPMode = "ipv4" // default: no IPv6 identity leak
	}
	// A relay wears the same camouflage as a foreign: the same decoy defaults.
	inbound := cfg.Role == "foreign" || cfg.Role == "relay"
	if inbound && cfg.DecoyPort == 0 {
		cfg.DecoyPort = 2022 // default decoy sshd port
	}
	if inbound && cfg.HTTPDecoyPort == 0 {
		cfg.HTTPDecoyPort = 80 // default: serve an Apache decoy on :80 (negative = off)
	}
	if inbound && cfg.DecoyStyle == "" {
		cfg.DecoyStyle = "apache" // default persona (backward compatible)
	}
	// Synthesize a single SSH listener from the legacy fields if none configured,
	// so v0.6 foreign configs keep working unchanged.
	if cfg.Role == "foreign" && len(cfg.Mimics) == 0 {
		port := cfg.ForeignListenPort
		if port == 0 {
			port = 22
		}
		cfg.Mimics = []MimicListener{{
			Type:  "ssh",
			Port:  port,
			Decoy: fmt.Sprintf("127.0.0.1:%d", cfg.DecoyPort),
		}}
	}

	for i := range cfg.ForeignNodes {
		if cfg.ForeignNodes[i].TargetPort == 0 {
			cfg.ForeignNodes[i].TargetPort = 22 // Default fallback for old configs
		}
		if cfg.ForeignNodes[i].SocksBind == "" {
			cfg.ForeignNodes[i].SocksBind = "127.0.0.1" // default: private to the host
		}
		// Synthesize a single SSH endpoint from the legacy target if none set.
		if len(cfg.ForeignNodes[i].Endpoints) == 0 {
			cfg.ForeignNodes[i].Endpoints = []Endpoint{{
				Target: net.JoinHostPort(cfg.ForeignNodes[i].TargetIP, strconv.Itoa(cfg.ForeignNodes[i].TargetPort)),
				Mimic:  "ssh",
			}}
		}
		if cfg.ForeignNodes[i].MinConnections == 0 {
			// A small warm pool: every pipe is one more long flow to the same server. The
			// pool adds pipes under load, up to the maximum.
			cfg.ForeignNodes[i].MinConnections = 6
		}
		if cfg.ForeignNodes[i].MaxConnections == 0 {
			cfg.ForeignNodes[i].MaxConnections = 20 // Default max limit
		}
		if cfg.ForeignNodes[i].BandwidthLimitMbps == 0 {
			cfg.ForeignNodes[i].BandwidthLimitMbps = 8 // Default target: 8 Mbps per connection
		}
		if cfg.ForeignNodes[i].BandwidthJitterMbps == 0 {
			cfg.ForeignNodes[i].BandwidthJitterMbps = 2 // Default jitter: +/- 2 Mbps (Chaos variance)
		}
	}

	if err := cfg.ValidateReverse(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// SaveConfig persists the current application configuration state atomically to disk
//
// The write is atomic: the new file is written to a temp file in the same
// directory, synced and renamed over the old one, so a crash or a full disk
// never leaves a truncated config. The previous config is kept as <path>.bak
// (an unreadable one as <path>.corrupt-<time>, leaving .bak alone).
func SaveConfig(cfg *AppConfig) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("not saved: %w", err)
	}
	path := configPath()

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}

	// Ensure the parent directory exists if using localized paths
	dir := filepath.Dir(path)
	if dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}

	if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
		backup := path + ".bak"
		if _, perr := parseConfig(old); perr != nil {
			// An unreadable config (replaced only on purpose, e.g. setup-foreign
			// --force) gets its own dated copy, so the last good .bak survives.
			backup = path + ".corrupt-" + time.Now().UTC().Format("20060102T150405Z")
		}
		if err := writeAtomic(backup, old, 0600); err != nil {
			return fmt.Errorf("back up %s: %w", path, err)
		}
	}
	return writeAtomic(path, data, 0600)
}

// writeAtomic writes data to path through a synced temp file and a rename.
func writeAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	// Persist the rename itself.
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// UpdateForeignNode rewrites an existing node configuration or appends it if missing
func (cfg *AppConfig) UpdateForeignNode(updatedNode ForeignNode) {
	for i, node := range cfg.ForeignNodes {
		if node.Alias == updatedNode.Alias {
			cfg.ForeignNodes[i] = updatedNode
			return
		}
	}
	cfg.ForeignNodes = append(cfg.ForeignNodes, updatedNode)
}

// RemoveForeignNode purges a registered egress target from the slice by its unique alias
func (cfg *AppConfig) RemoveForeignNode(alias string) bool {
	for i, node := range cfg.ForeignNodes {
		if node.Alias == alias {
			cfg.ForeignNodes = append(cfg.ForeignNodes[:i], cfg.ForeignNodes[i+1:]...)
			return true
		}
	}
	return false
}

// NormalizeEgressUpstream validates a SOCKS5 upstream given as "IP:PORT" or
// "socks5://IP:PORT" and returns it as "IP:PORT". An empty string means "direct". The
// host must be an IP literal (a name would be resolved outside the SSRF gate) and, unless
// allowRemote, a loopback address: the hop to the proxy is plain, unauthenticated SOCKS5.
func NormalizeEgressUpstream(s string, allowRemote bool) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	s = strings.TrimPrefix(s, "socks5://")
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" {
		return "", fmt.Errorf("upstream must look like 127.0.0.1:10808 or socks5://127.0.0.1:10808")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("upstream port %q is not valid (1-65535)", port)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "", fmt.Errorf("upstream host %q must be an IP address (for example 127.0.0.1), not a name", host)
	}
	if ip.IsUnspecified() || ip.IsMulticast() {
		return "", fmt.Errorf("upstream host %s cannot be dialed", host)
	}
	if !ip.IsLoopback() && !allowRemote {
		return "", fmt.Errorf("upstream %s is not on this host: use a loopback address (127.0.0.1 or ::1), or --allow-remote-upstream if the proxy really runs elsewhere", host)
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(n)), nil
}
