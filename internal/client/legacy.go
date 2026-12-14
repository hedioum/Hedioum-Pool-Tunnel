package client

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/persona"
)

// lookupIPv4 turns an address or host name into an IPv4 address.
func lookupIPv4(ctx context.Context, host string) (string, error) {
	host = strings.TrimSpace(host)
	if a, err := netip.ParseAddr(host); err == nil {
		if !a.Unmap().Is4() {
			return "", errors.New("only IPv4 servers are supported")
		}
		return a.Unmap().String(), nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return "", coded(CodeUnreachable, errors.New("cannot find this server address"))
	}
	return ips[0].Unmap().String(), nil
}

// probeFunc reports whether an authenticated pipe to the endpoint works.
type probeFunc func(ep config.Endpoint, key string) bool

func probeEndpoint(ep config.Endpoint, key string) bool {
	_, err := ingress.ProbeEndpoint(ep, key)
	return err == nil
}

// reachable probes endpoints of t, a few at a time, and returns the mimics that answered
// with the right key before ctx ended.
func reachable(ctx context.Context, t pairing.Token, types []string, probe probeFunc) map[string]int {
	hits := make(chan string, len(types))
	slots := make(chan struct{}, 5)
	for _, ty := range types {
		go func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			sni := t.SNI
			if ty == "ssh" {
				sni = ""
			}
			if ctx.Err() != nil || !probe(config.Endpoint{Target: net.JoinHostPort(t.ExitIP, strconv.Itoa(t.Endpoints[ty])), Mimic: ty, ServerName: sni}, t.AuthKey) {
				ty = ""
			}
			hits <- ty
		}()
	}
	out := map[string]int{}
	for range types {
		select {
		case ty := <-hits:
			if ty != "" {
				out[ty] = t.Endpoints[ty]
			}
		case <-ctx.Done():
			return out
		}
	}
	return out
}

// marks are the mimics that only one persona ever has.
var marks = map[string]string{
	"cpanel": "cpanel", "whm": "cpanel", "webmail": "cpanel", "directadmin": "directadmin", "prometheus": "devops",
}

// UpgradeToken turns an old-style key, which carries no address or ports, into a full
// pairing token by asking the server which of the default ports accept the key.
func UpgradeToken(ctx context.Context, key, host string) (string, error) {
	return upgradeToken(ctx, key, host, probeEndpoint)
}

func upgradeToken(ctx context.Context, key, host string, probe probeFunc) (string, error) {
	key, host = strings.TrimSpace(key), strings.TrimSpace(host)
	if !pairing.IsLegacyHex(key) {
		return "", coded(CodeBadToken, errors.New("this is not a valid token"))
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	ip, err := lookupIPv4(ctx, host)
	if err != nil {
		return "", err
	}
	t := pairing.Token{ExitIP: ip, AuthKey: key, Endpoints: pairing.DefaultPorts}
	if ip != host {
		t.SNI = host
	}
	found := reachable(ctx, t, slices.Collect(maps.Keys(t.Endpoints)), probe)
	if len(found) == 0 {
		return "", coded(CodeUnreachable, errors.New("no standard port of this server accepts this token"))
	}
	t.Endpoints = found
	if t.Persona = personaOf(found, key); t.Persona != "" {
		// Keep the ports that did not answer too: this network may block them, the next
		// one may not.
		types, _ := persona.Resolve(t.Persona, key)
		t.Endpoints = make(map[string]int, len(types))
		for _, ty := range types {
			t.Endpoints[ty] = pairing.DefaultPorts[ty]
		}
	}
	return pairing.Encode(t), nil
}

// personaOf names the persona that explains every mimic in found, or "" when none does
// for certain (a hand-picked set, or only mimics that all personas share).
func personaOf(found map[string]int, key string) string {
	for ty := range found {
		name := marks[ty]
		if name == "" {
			continue
		}
		types, err := persona.Resolve(name, key)
		if err != nil {
			return ""
		}
		for ty := range found {
			if !slices.Contains(types, ty) {
				return ""
			}
		}
		return name
	}
	return ""
}
