package client

import (
	"context"
	"net"

	"golang.org/x/net/proxy"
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
