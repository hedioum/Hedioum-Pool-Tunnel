package ingress

import (
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tundev"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// StartIranHub initializes the SOCKS5 listeners and dynamically scaling connection
// pools for all configured foreign egress nodes.
//
// It returns an error, without blocking, when a node's SOCKS port cannot be
// bound: the service then fails visibly (and an update rolls back) instead of
// running "active" without the port its clients use.
func StartIranHub(cfg *config.AppConfig) error {
	if err := cfg.ValidateReverse(); err != nil {
		return err
	}
	hubManager := pool.NewHubManager()
	defer hubManager.Close()
	SetDeviceSecret(MachineDeviceSecret()) // a hub is one device to each server it uses
	hasReverse := false

	// Bind every SOCKS port first, so a conflict stops the start before any pipe
	// is dialed.
	listeners := make([]net.Listener, len(cfg.ForeignNodes))
	for i, node := range cfg.ForeignNodes {
		ln, addr, err := bindSocksListener(node)
		if err != nil {
			for _, l := range listeners[:i] {
				l.Close()
			}
			return fmt.Errorf("node %q: SOCKS5 port %s: %w", node.Alias, addr, err)
		}
		listeners[i] = ln
	}
	defer func() {
		for _, listener := range listeners {
			listener.Close()
		}
	}()

	for i, node := range cfg.ForeignNodes {
		nodeCopy := node // local copy for the closure

		// The dialer spreads new physical pipes across this node's endpoints with a
		// fluctuating per-server mimic distribution (see dial.go).
		if nodeCopy.ReverseListener != nil {
			hasReverse = true
			listener, err := bindReverse(nodeCopy, hubManager, filepath.Join(filepath.Dir(config.Path()), "tls", "reverse"))
			if err != nil {
				return err
			}
			defer listener.Close()
			hubManager.RegisterNode(nodeCopy, nil)
			go listener.serve()
		} else {
			dialer := newEndpointDialer(nodeCopy)
			hubManager.RegisterNode(nodeCopy, dialer.dial)
		}

		go serveSocksListener(nodeCopy, listeners[i], hubManager)
	}
	if hasReverse {
		control, err := listenReverseControl(reverseControlPath(), hubManager)
		if err != nil {
			slog.Warn("reverse control socket unavailable", "err", err)
		} else {
			defer control.Close()
		}
	}

	// Bring up an OS-level TUN interface for every node that opted in. TUN mirrors
	// the per-node SOCKS port: each enabled node gets its own interface + /24 and
	// routes into that node's exit. Failure to start one TUN is non-fatal — SOCKS
	// stays fully available (graceful fallback on non-Linux hosts too).
	tunInstances := startTunInterfaces(cfg.ForeignNodes)

	if len(cfg.ForeignNodes) == 0 {
		slog.Warn("iran hub started with no foreign nodes; add a node and restart")
	}

	// Block until terminated. Not a bare select{}: with zero nodes there are no
	// other goroutines, and select{} would trip the runtime's deadlock detector
	// and crash-loop the service.
	sysutil.WaitForTerminationSignal()

	// Tear the TUN interfaces down cleanly on shutdown so a restart can re-open them.
	for _, inst := range tunInstances {
		_ = inst.Close()
	}
	return nil
}

// startTunInterfaces opens a TUN interface for each TUN-enabled node and returns
// the running instances (to close on shutdown). Nodes without TUN are skipped;
// a per-node failure is logged and does not stop the others or the SOCKS path.
func startTunInterfaces(nodes []config.ForeignNode) []*tundev.Instance {
	var instances []*tundev.Instance
	for _, node := range nodes {
		// Gateway mode implies a TUN, so bring the interface up for either.
		if !node.TunEnabled && !node.GatewayEnabled {
			continue
		}
		if node.TunName == "" || node.TunAddr == "" {
			slog.Warn("TUN/gateway enabled but interface/address missing; skipping", "node", node.Alias)
			continue
		}
		inst, err := tundev.Start(tundev.Node{
			Name:         node.TunName,
			Addr:         node.TunAddr,
			SocksAddr:    socksDialAddr(node),
			EnableDNS:    node.DNSEnabled,
			Gateway:      node.GatewayEnabled,
			GatewayIface: node.GatewayIface,
			GatewayLAN:   node.GatewayLAN,
		})
		if err != nil {
			slog.Warn("TUN not started for node (SOCKS still active)",
				"node", node.Alias, "iface", node.TunName, "err", err)
			continue
		}
		slog.Info("TUN egress active",
			"node", node.Alias, "iface", node.TunName, "addr", node.TunAddr,
			"dns", node.DNSEnabled, "gateway", node.GatewayEnabled)
		instances = append(instances, inst)
	}
	return instances
}

// socksDialAddr is where this host's own TUN/gateway engine reaches the node's SOCKS5
// port: the bind address itself, or 127.0.0.1 when the port listens on loopback or on
// every address. A port bound to one interface (a container's veth IP on MikroTik) does
// not answer on 127.0.0.1.
func socksDialAddr(node config.ForeignNode) string {
	host := node.SocksBind
	if ip := net.ParseIP(host); host == "" || host == "localhost" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, fmt.Sprintf("%d", node.LocalSocksPort))
}

// socksBindAttempts x socksBindBackoff is how long a start waits for a SOCKS port
// that is still held (e.g. by the previous process during a restart).
const (
	socksBindAttempts = 5
	socksBindBackoff  = time.Second
)

// bindSocksListener binds the node's SOCKS5 port on node.SocksBind (default
// 127.0.0.1, private to the host, for X-UI/Xray colocated on the box; a container
// veth IP / 0.0.0.0 lets LAN/router clients reach it).
func bindSocksListener(node config.ForeignNode) (net.Listener, string, error) {
	bind := node.SocksBind
	if bind == "" {
		bind = "127.0.0.1"
	}
	listenAddr := net.JoinHostPort(bind, fmt.Sprintf("%d", node.LocalSocksPort))
	var err error
	for i := 0; i < socksBindAttempts; i++ {
		if i > 0 {
			time.Sleep(socksBindBackoff)
		}
		var ln net.Listener
		if ln, err = netx.Listen("tcp", listenAddr); err == nil {
			return ln, listenAddr, nil
		}
	}
	return nil, listenAddr, err
}

// serveSocksListener serves one node's SOCKS5 port.
func serveSocksListener(node config.ForeignNode, listener net.Listener, hubManager *pool.HubManager) {
	bind := node.SocksBind
	if bind == "" {
		bind = "127.0.0.1"
	}
	listenAddr := listener.Addr().String()

	public := bind != "127.0.0.1" && bind != "localhost" && bind != "::1"
	allow := parseAllow(node)
	if public {
		slog.Warn("SOCKS5 bound to a non-loopback address: only clients from private, loopback, link-local and CGNAT ranges, this host's own addresses and socks_allow are served",
			"node", node.Alias, "addr", listenAddr, "socks_allow", node.SocksAllow)
	}
	slog.Info("SOCKS5 ingress active", "node", node.Alias, "addr", listenAddr)

	limiter := netx.NewLimiter(maxSocksConns, 0)
	var lastWarn time.Time
	var warnMu sync.Mutex
	netx.AcceptLoop(listener, "socks "+node.Alias, func(c net.Conn) {
		netx.SetKeepAlive(c)
		if public && !isAllowedClient(c.RemoteAddr(), allow) {
			// An open SOCKS port on a public address would be an open proxy.
			warnMu.Lock()
			if time.Since(lastWarn) > time.Minute {
				lastWarn = time.Now()
				slog.Warn("refused a SOCKS5 client outside the served networks; add its network to socks_allow (edit-node --socks-allow) to serve it",
					"node", node.Alias, "client", c.RemoteAddr().String())
			}
			warnMu.Unlock()
			c.Close()
			return
		}
		release, ok := limiter.Acquire("")
		if !ok {
			c.Close()
			return
		}
		go func() {
			defer release()
			handleClientTraffic(c, node.Alias, hubManager)
		}()
	})
}

// maxSocksConns caps concurrent SOCKS connections per node: each one holds a
// tunnel stream that can buffer up to its receive window.
const maxSocksConns = 8192

// localNets are the source ranges served on a non-loopback SOCKS bind: a LAN,
// a container bridge, a router's veth, or the host itself.
var localNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
		"127.0.0.0/8", "169.254.0.0/16", "::1/128", "fc00::/7", "fe80::/10"} {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}()

// parseAllow returns the node's socks_allow networks (invalid entries, which
// config.Validate refuses on save, are skipped).
func parseAllow(node config.ForeignNode) []*net.IPNet {
	var out []*net.IPNet
	for _, c := range node.SocksAllow {
		if _, n, err := net.ParseCIDR(c); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// isLocalClient reports whether a SOCKS client address is in localNets or is
// one of this host's own addresses (a client on the hub itself reaching a SOCKS
// port bound to the host's public address comes from that address).
func isLocalClient(a net.Addr) bool { return isAllowedClient(a, nil) }

// isAllowedClient is isLocalClient plus the networks in allow.
func isAllowedClient(a net.Addr, allow []*net.IPNet) bool {
	ta, ok := a.(*net.TCPAddr)
	if !ok {
		return true
	}
	ip := ta.IP
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	for _, n := range localNets {
		if n.Contains(ip) {
			return true
		}
	}
	for _, n := range allow {
		if n.Contains(ip) {
			return true
		}
	}
	return isOwnAddress(ip)
}

// isOwnAddress reports whether ip is assigned to one of this host's interfaces.
var isOwnAddress = func(ip net.IP) bool {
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

// handleClientTraffic processes the local SOCKS5 handshake, extracts the target metadata,
// and multiplexes the payload over a Yamux stream.
func handleClientTraffic(localConn net.Conn, nodeAlias string, hubManager *pool.HubManager) {
	defer localConn.Close()

	// 1. Negotiate SOCKS5 and read the request (command + destination).
	cmd, dst, err := readSocksRequest(localConn)
	if err != nil {
		// Drop bad requests/scanners to conserve CPU and RAM.
		slog.Debug("socks handshake failed", "node", nodeAlias, "err", err)
		return
	}

	switch cmd {
	case cmdConnect:
		// Reply success (BND 0.0.0.0:0) and pipe the TCP stream.
		if err := sendSocksReply(localConn, repSuccess, net.IPv4zero, 0); err != nil {
			return
		}
		_ = localConn.SetDeadline(time.Time{}) // drop the handshake deadline for the tunnel
		handleTCPConnect(localConn, dst, nodeAlias, hubManager)
	case cmdUDPAssociate:
		handleUDPAssociate(localConn, nodeAlias, hubManager)
	default:
		slog.Debug("unsupported SOCKS command", "node", nodeAlias, "cmd", cmd)
		_ = sendSocksReply(localConn, repCmdNotSupported, net.IPv4zero, 0)
	}
}

// handleTCPConnect multiplexes a SOCKS5 CONNECT over a Yamux stream to the egress.
func handleTCPConnect(localConn net.Conn, targetDest, nodeAlias string, hubManager *pool.HubManager) {
	// Request a multiplexed logical stream from the TCP sub-pool.
	stream, err := hubManager.GetStreamTCP(nodeAlias)
	if err != nil {
		// Pool temporarily exhausted or dead: drop; X-UI/Xray core retries.
		slog.Debug("tcp pool unavailable, dropping connection", "node", nodeAlias, "err", err)
		return
	}
	defer stream.Close()

	// Announce the stream as a TCP CONNECT and inject the target address:
	// [StreamTCP][u16 len][target]
	if err := tunproto.WriteTCPHeader(stream, targetDest); err != nil {
		return
	}

	// Full-duplex pipe between the local X-UI connection and the Yamux stream,
	// with half-close carried through the tunnel.
	netx.Relay(localConn, stream)
}
