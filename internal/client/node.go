// Package client is the engine of the Hedioum desktop client: it runs the hub role
// for one foreign server on an end-user machine and routes either the whole system
// or a local proxy through it. The wire protocol is exactly the hub's.
package client

import (
	"errors"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// Pool size for one user on a home line. The hub defaults (10-20 pipes plus a UDP
// pool of 2-6) suit a datacenter; from a home address that many parallel connections
// to one host stand out.
const (
	tcpMinPipes  = 3
	tcpMaxPipes  = 6
	udpMinPipes  = 1
	udpMaxPipes  = 2
	pipeMbps     = 30
	pipeJitter   = 10
	nodeAlias    = "server"
	maxTokenSize = 8 << 10
)

// ParseToken validates a pairing token and returns the node it describes.
func ParseToken(raw string) (config.ForeignNode, error) {
	raw = strings.Join(strings.Fields(raw), "") // survives line wraps from a chat or terminal
	if raw == "" {
		return config.ForeignNode{}, errors.New("the pairing token is empty")
	}
	if len(raw) > maxTokenSize {
		return config.ForeignNode{}, errors.New("the pairing token is too long")
	}
	t, v2, err := pairing.Decode(raw)
	if err != nil {
		return config.ForeignNode{}, errors.New("this is not a valid pairing token")
	}
	if !v2 {
		return config.ForeignNode{}, errors.New("this is an old-style token without the server address; print a new pairing token on the server")
	}
	node := config.ForeignNode{
		Alias:               nodeAlias,
		TargetIP:            t.ExitIP,
		AuthToken:           t.AuthKey,
		MinConnections:      tcpMinPipes,
		MaxConnections:      tcpMaxPipes,
		BandwidthLimitMbps:  pipeMbps,
		BandwidthJitterMbps: pipeJitter,
	}
	for mimic, port := range t.Endpoints {
		sni := t.SNI
		if mimic == "ssh" {
			sni = ""
		}
		node.Endpoints = append(node.Endpoints, config.Endpoint{
			Target:     net.JoinHostPort(t.ExitIP, strconv.Itoa(port)),
			Mimic:      mimic,
			ServerName: sni,
		})
	}
	sort.Slice(node.Endpoints, func(a, b int) bool { return node.Endpoints[a].Mimic < node.Endpoints[b].Mimic })
	return node, nil
}
