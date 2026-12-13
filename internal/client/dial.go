package client

import (
	"context"
	"fmt"
	"net"
	"net/netip"

	"golang.org/x/net/proxy"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

// dialSocks connects to host:port through the SOCKS5 listener at socksAddr. The name
// is sent as is, so it is resolved at the far end.
func dialSocks(ctx context.Context, socksAddr, host, port string) (net.Conn, error) {
	d, err := proxy.SOCKS5("tcp", socksAddr, nil, &net.Dialer{})
	if err != nil {
		return nil, err
	}
	return d.(proxy.ContextDialer).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
}

// resolveTargets replaces host names in the endpoints by addresses.
func resolveTargets(ctx context.Context, eps []config.Endpoint) error {
	for i, ep := range eps {
		host, port, err := net.SplitHostPort(ep.Target)
		if err != nil {
			return err
		}
		if _, err := netip.ParseAddr(host); err == nil {
			continue
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil || len(ips) == 0 {
			return fmt.Errorf("cannot find the server %q", host)
		}
		eps[i].Target = net.JoinHostPort(ips[0].Unmap().String(), port)
	}
	return nil
}
