package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tailscale/wf"
	"github.com/xjasonlyu/tun2socks/v2/core/device"
	t2tun "github.com/xjasonlyu/tun2socks/v2/core/device/tun"
	"golang.org/x/sys/windows"
	wgtun "golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// The tunnel's adapter. A fixed GUID keeps it one network for Windows, instead of a new
// "Hedioum 2, 3, ..." at every connection, and lets repair find it.
const tunAdapter = "Hedioum"

var tunGUID = windows.GUID{Data1: 0x6865_6469, Data2: 0x6f75, Data3: 0x6d00, Data4: [8]byte{0x68, 0x65, 0x64, 0x69, 0x6f, 0x75, 0x6d, 0x10}}

// tunPrefix holds both the adapter's address and the resolver address the system asks.
var tunPrefix = netip.PrefixFrom(tunLocal, 30)

func adapterLUID() (uint64, error) {
	l, err := winipcfg.LUIDFromGUID(&tunGUID)
	return uint64(l), err
}

// winNet changes the network settings of Windows. The adapter's address, routes and DNS
// server vanish with the adapter, and the engine's filters with the engine's process, so
// nothing needs a journal.
type winNet struct {
	mu  sync.Mutex
	wfp *wf.Session // the engine's dynamic session
}

func newWinNet() *winNet { return &winNet{} }

type winAdapter struct {
	index       uint32
	luid        uint64
	name        string
	description string
	ifType      uint32
	address     string
	dns         []string
}

// adapters lists the adapters that are up, with their routes.
func adapters() (map[uint32]winAdapter, []winRoute, error) {
	list, err := winipcfg.GetAdaptersAddresses(windows.AF_INET, winipcfg.GAAFlagSkipAnycast|winipcfg.GAAFlagSkipMulticast)
	if err != nil {
		return nil, nil, err
	}
	metric := map[uint32]uint32{}
	out := map[uint32]winAdapter{}
	for _, a := range list {
		if a.OperStatus != winipcfg.IfOperStatusUp {
			continue
		}
		w := winAdapter{index: a.IfIndex, luid: uint64(a.LUID), name: a.FriendlyName(), description: a.Description(), ifType: uint32(a.IfType)}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip, ok := netip.AddrFromSlice(u.Address.IP()); ok && ip.Unmap().Is4() && w.address == "" {
				w.address = ip.Unmap().String()
			}
		}
		for d := a.FirstDNSServerAddress; d != nil; d = d.Next {
			if ip, ok := netip.AddrFromSlice(d.Address.IP()); ok {
				if ip = ip.Unmap(); ip.Is4() && !ip.IsLoopback() && !tunPrefix.Contains(ip) {
					w.dns = append(w.dns, ip.String())
				}
			}
		}
		out[a.IfIndex] = w
		metric[a.IfIndex] = a.Ipv4Metric
	}
	rows, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return nil, nil, err
	}
	var routes []winRoute
	for _, r := range rows {
		if _, up := out[r.InterfaceIndex]; !up {
			continue
		}
		routes = append(routes, winRoute{Prefix: r.DestinationPrefix.Prefix(), NextHop: r.NextHop.Addr(), Index: r.InterfaceIndex, Metric: r.Metric + metric[r.InterfaceIndex]})
	}
	return out, routes, nil
}

// ourIndex is the interface index of our adapter, or 0.
func ourIndex(list map[uint32]winAdapter) uint32 {
	luid, err := adapterLUID()
	if err != nil {
		return 0
	}
	for _, a := range list {
		if a.luid == luid {
			return a.index
		}
	}
	return 0
}

// Current implements System: the way to the internet around our adapter, so the answer
// is the same before and after connecting.
func (c *winNet) Current() (Network, error) {
	list, routes, err := adapters()
	if err != nil {
		return Network{}, err
	}
	r, ok := pickRoute(routes, netip.MustParseAddr("1.1.1.1"), ourIndex(list))
	if !ok {
		return Network{}, errors.New("no network connection")
	}
	a := list[r.Index]
	n := Network{Interface: a.name, Address: a.address, DNS: a.dns, VPN: vpnAdapter(a.ifType, a.description)}
	if r.NextHop.IsValid() && !r.NextHop.IsUnspecified() {
		n.Router = r.NextHop.String()
	}
	return n, nil
}

// Pin implements System: the engine's sockets leave by this interface whatever the routes say.
func (c *winNet) Pin(p *Physical, n Network) error {
	list, _, err := adapters()
	if err != nil {
		return err
	}
	for _, a := range list {
		if a.name == n.Interface {
			p.SetInterface(int(a.index))
			return nil
		}
	}
	return fmt.Errorf("the network %q is gone", n.Interface)
}

// Watch implements System.
func (c *winNet) Watch(ctx context.Context, ch chan<- struct{}) {
	signal := func() {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	routes, err := winipcfg.RegisterRouteChangeCallback(func(_ winipcfg.MibNotificationType, _ *winipcfg.MibIPforwardRow2) { signal() })
	if err != nil {
		slog.Warn("cannot watch routes", "err", err)
	} else {
		defer routes.Unregister()
	}
	ifaces, err := winipcfg.RegisterInterfaceChangeCallback(func(_ winipcfg.MibNotificationType, _ *winipcfg.MibIPInterfaceRow) { signal() })
	if err != nil {
		slog.Warn("cannot watch interfaces", "err", err)
	} else {
		defer ifaces.Unregister()
	}
	addrs, err := winipcfg.RegisterUnicastAddressChangeCallback(func(_ winipcfg.MibNotificationType, _ *winipcfg.MibUnicastIPAddressRow) { signal() })
	if err != nil {
		slog.Warn("cannot watch addresses", "err", err)
	} else {
		defer addrs.Unregister()
	}
	<-ctx.Done()
}

// OpenTUN implements System.
func (c *winNet) OpenTUN(Settings) (device.Device, error) {
	wgtun.WintunTunnelType = "Hedioum"
	wgtun.WintunStaticRequestedGUID = &tunGUID
	return t2tun.Open(tunAdapter, tunMTU)
}

// EnableTunnel implements System. The engine calls it again after a network change.
func (c *winNet) EnableTunnel(string) error {
	l, err := adapterLUID()
	if err != nil {
		return fmt.Errorf("the tunnel's adapter: %w", err)
	}
	luid := winipcfg.LUID(l)
	iface, err := luid.IPInterface(windows.AF_INET)
	if err != nil {
		return fmt.Errorf("adapter: %w", err)
	}
	// First in the order of resolvers, and no address of its own to wait for.
	iface.UseAutomaticMetric, iface.Metric = false, 1
	iface.NLMTU = tunMTU
	iface.DadTransmits = 0
	iface.RouterDiscoveryBehavior = winipcfg.RouterDiscoveryDisabled
	if err := iface.Set(); err != nil {
		return fmt.Errorf("adapter: %w", err)
	}
	if err := luid.SetIPAddressesForFamily(windows.AF_INET, []netip.Prefix{tunPrefix}); err != nil {
		return fmt.Errorf("address: %w", err)
	}
	// Only our routes: the ones Windows made for the address stay. A new adapter may still
	// be settling, so a route it does not take yet is tried again.
	for _, r := range tunRoutes {
		var err error
		for range 30 {
			err = luid.AddRoute(netip.MustParsePrefix(r), netip.IPv4Unspecified(), 0)
			if err == nil || errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) {
				err = nil
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			return fmt.Errorf("tunnel route %s: %w", r, err)
		}
	}
	if err := luid.SetDNS(windows.AF_INET, []netip.Addr{tunPeer}, nil); err != nil {
		return fmt.Errorf("DNS: %w", err)
	}
	_ = luid.SetDNS(windows.AF_INET6, nil, nil)
	if err := c.protect(l); err != nil {
		return fmt.Errorf("DNS and IPv6 protection: %w", err)
	}
	// The routes take a moment to apply; until then a pinned socket could still look right.
	for i := 0; ; i++ {
		list, all, err := adapters()
		if err == nil {
			if r, ok := pickRoute(all, netip.MustParseAddr("1.1.1.1"), 0); ok && list[r.Index].luid == l {
				break
			}
		}
		if i == 20 {
			return errors.New("the system refused the tunnel routes")
		}
		time.Sleep(100 * time.Millisecond)
	}
	flushDNS()
	return nil
}

// protect puts the engine's filters in place: no DNS around the tunnel, no IPv6. They
// live in a dynamic session, which ends with this process however it ends.
func (c *winNet) protect(tunnel uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var t wfpTargets
	var err error
	if underService() {
		t, err = serviceTargets(installedProgram())
	} else {
		// A person's own "run": this program, wherever it lives, may still ask the network's
		// resolver for the server's name. Its rules end with it.
		var exe string
		if exe, err = os.Executable(); err == nil {
			t.appID, err = wf.AppID(exe)
		}
	}
	if err != nil {
		slog.Warn("no firewall exception for the engine", "err", err)
		t = wfpTargets{}
	}
	t.tunnel = tunnel
	if c.wfp == nil {
		if c.wfp, err = openWFP(true); err != nil {
			return err
		}
	}
	return replaceRules(c.wfp, engineSublayer, engineWeight, []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6}, engineRules(), t)
}

var procFlushDNS = windows.NewLazySystemDLL("dnsapi.dll").NewProc("DnsFlushResolverCache")

// flushDNS forgets the answers Windows got before the switch.
func flushDNS() {
	if procFlushDNS.Find() == nil {
		_, _, _ = procFlushDNS.Call()
	}
}

// EnableProxy implements System. The service cannot set a person's proxy; the user points
// applications at the port.
func (c *winNet) EnableProxy(string, []string) error { return nil }

// Repair implements System. It ends this process's filters. The adapter, its address,
// routes and resolver go with the process that made it.
func (c *winNet) Repair() error {
	c.mu.Lock()
	if c.wfp != nil {
		c.wfp.Close()
		c.wfp = nil
	}
	c.mu.Unlock()
	flushDNS()
	return nil
}

// Report implements System.
func (c *winNet) Report(b *strings.Builder) { systemReport(b) }
