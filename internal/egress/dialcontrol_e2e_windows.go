//go:build e2e && windows

package egress

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"syscall"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
)

// The Windows client's system test runs server and client on one machine. The server's
// sockets are pinned to the real network card, so its traffic does not re-enter the
// client's tunnel, and a hard permit in a sublayer above the client's lets them past its
// kill switch. It all ends with this process. Never part of a release.
var e2eSession *wf.Session

func init() {
	ifi, err := net.InterfaceByName(os.Getenv("HEDIOUM_E2E_IFACE"))
	if err != nil {
		panic("HEDIOUM_E2E_IFACE: " + err.Error())
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(ifi.Index))
	v4 := int(binary.NativeEndian.Uint32(b[:]))
	dialControl = func(network, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			if network == "tcp6" || network == "udp6" {
				serr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IPV6, 31, ifi.Index)
			} else {
				serr = windows.SetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, 31, v4)
			}
		})
		if err != nil {
			return err
		}
		return serr
	}
	// Names are asked from the card's own resolver, also pinned: the system's resolver
	// would ask through the client's tunnel, which needs this server to work.
	if dns := os.Getenv("HEDIOUM_E2E_DNS"); dns != "" {
		net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Control: dialControl}
			return d.DialContext(ctx, network, net.JoinHostPort(dns, "53"))
		}}
	}
	if err := permitSelf(); err != nil {
		panic("firewall permit: " + err.Error())
	}
}

func permitSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	id, err := wf.AppID(exe)
	if err != nil {
		return err
	}
	s, err := wf.New(&wf.Options{Name: "Hedioum e2e", Dynamic: true})
	if err != nil {
		return err
	}
	g, _ := windows.GenerateGUID()
	sub := wf.SublayerID(g)
	if err := s.AddSublayer(&wf.Sublayer{ID: sub, Name: "Hedioum e2e server", Weight: 0xffff}); err != nil {
		return err
	}
	for _, layer := range []wf.LayerID{wf.LayerALEAuthConnectV4, wf.LayerALEAuthConnectV6, wf.LayerALEAuthRecvAcceptV4, wf.LayerALEAuthRecvAcceptV6} {
		g, _ := windows.GenerateGUID()
		if err := s.AddRule(&wf.Rule{ID: wf.RuleID(g), Name: "Hedioum e2e server", Layer: layer, Sublayer: sub, Weight: 15,
			Conditions: []*wf.Match{{Field: wf.FieldALEAppID, Op: wf.MatchTypeEqual, Value: id}}, Action: wf.ActionPermit, HardAction: true}); err != nil {
			return err
		}
	}
	e2eSession = s
	return nil
}
