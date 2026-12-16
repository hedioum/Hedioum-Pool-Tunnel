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
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

// Pool size for one user on a home line. It stays at the minimum until there is traffic
// to spread; many parallel connections from a home address to one host stand out.
const (
	tcpMinPipes = 5
	tcpMaxPipes = 20 // unless the user sets MaxPipes
	udpMinPipes = 1

	phoneMinPipes = 3 // every idle pipe costs battery
	udpMaxPipes   = 2
	pipeMbps      = 60
	pipeJitter    = 15
	nodeAlias     = "server"
	maxTokenSize  = 8 << 10

	// What the user may choose in the app's Speed section.
	minMaxPipes = 3
	maxMaxPipes = 40
	minPipeMbps = 20
	maxPipeMbps = 200
	// SafePipeMbps is the highest cap per connection that still looks like ordinary
	// traffic; the app warns above it.
	SafePipeMbps = 75
)

// NoLimit as Settings.PipeMbps takes the speed cap off each connection.
const NoLimit = -1

// applyTo sets the pool size and the speed cap the user chose on node.
func (s Settings) applyTo(node *config.ForeignNode) {
	node.MaxConnections = s.MaxPipes
	if node.MinConnections > node.MaxConnections {
		node.MinConnections = node.MaxConnections
	}
	switch {
	case s.PipeMbps == NoLimit:
		node.BandwidthLimitMbps, node.BandwidthJitterMbps = pool.Unlimited, 0
	case s.PipeMbps > 0:
		// The cap moves by a quarter either way, as the default 60±15 does.
		node.BandwidthLimitMbps, node.BandwidthJitterMbps = s.PipeMbps, s.PipeMbps/4
	}
}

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
