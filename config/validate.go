package config

import (
	"fmt"
	"net"
	"strconv"
)

// Validate checks the invariants every front end (wizard, setup-*, edit-*,
// dashboard) must keep: ports in range and not shared by two listeners on the
// same address, unique node aliases. SaveConfig refuses a config that fails it,
// so no front end can write one; the daemon only warns about an existing one.
func (cfg *AppConfig) Validate() error {
	if err := cfg.ValidateReverse(); err != nil {
		return err
	}
	inRange := func(what string, p int) error {
		if p < 1 || p > 65535 {
			return fmt.Errorf("%s port %d is out of range 1-65535", what, p)
		}
		return nil
	}
	switch cfg.LegacyHubs {
	case "", "auto", "on", "off":
	default:
		return fmt.Errorf("legacy_hubs %q must be auto, on or off", cfg.LegacyHubs)
	}
	switch cfg.Role {
	case "foreign":
		if err := cfg.validateInbound(); err != nil {
			return err
		}
		if cfg.EgressUpstream != "" {
			norm, err := NormalizeEgressUpstream(cfg.EgressUpstream, cfg.EgressUpstreamRemote)
			if err != nil {
				return fmt.Errorf("egress_upstream: %w", err)
			}
			if norm != cfg.EgressUpstream {
				return fmt.Errorf("egress_upstream %q must be written as %s", cfg.EgressUpstream, norm)
			}
		} else if cfg.EgressUpstreamNames || cfg.EgressUpstreamRemote {
			return fmt.Errorf("egress_upstream_names and egress_upstream_allow_remote need egress_upstream")
		}
	case "relay":
		if err := cfg.validateInbound(); err != nil {
			return err
		}
		if err := cfg.validateRelayUpstreams(); err != nil {
			return err
		}
	case "iran":
		aliases := map[string]bool{}
		socks := map[string]string{}
		for _, n := range cfg.ForeignNodes {
			if n.Alias == "" {
				return fmt.Errorf("a node has no alias")
			}
			if aliases[n.Alias] {
				return fmt.Errorf("node alias %q is used twice", n.Alias)
			}
			aliases[n.Alias] = true
			if err := inRange("node "+n.Alias+" SOCKS", n.LocalSocksPort); err != nil {
				return err
			}
			bind := n.SocksBind
			if bind == "" {
				bind = "127.0.0.1"
			}
			key := net.JoinHostPort(bind, strconv.Itoa(n.LocalSocksPort))
			if other, ok := socks[key]; ok {
				return fmt.Errorf("SOCKS address %s is used by both nodes %q and %q", key, other, n.Alias)
			}
			socks[key] = n.Alias
			for _, c := range n.SocksAllow {
				if _, _, err := net.ParseCIDR(c); err != nil {
					return fmt.Errorf("node %q: socks_allow entry %q is not a CIDR", n.Alias, c)
				}
			}
		}
	}
	return nil
}

// validateInbound checks the listeners of a server that apps and hubs dial (a
// foreign or a relay): ports in range and not shared, the decoys' ports included.
func (cfg *AppConfig) validateInbound() error {
	inRange := func(what string, p int) error {
		if p < 1 || p > 65535 {
			return fmt.Errorf("%s port %d is out of range 1-65535", what, p)
		}
		return nil
	}
	used := map[int]string{}
	claim := func(what string, p int) error {
		if err := inRange(what, p); err != nil {
			return err
		}
		if other, ok := used[p]; ok {
			return fmt.Errorf("port %d is used by both %s and %s", p, other, what)
		}
		used[p] = what
		return nil
	}
	for _, ml := range cfg.Mimics {
		// A listener behind a front proxy binds its local port; its public
		// port belongs to the proxy and may be shared by several types.
		if local, ok := cfg.FrontProxyLocal(ml.Type); ok {
			if err := claim("mimic "+ml.Type+" (local, behind the front proxy)", local); err != nil {
				return err
			}
			continue
		}
		if err := claim("mimic "+ml.Type, ml.Port); err != nil {
			return err
		}
	}
	if cfg.HTTPDecoyPort > 0 {
		if err := claim("the HTTP decoy", cfg.HTTPDecoyPort); err != nil {
			return err
		}
	}
	if cfg.DecoyPort > 0 {
		if err := inRange("decoy sshd", cfg.DecoyPort); err != nil {
			return err
		}
		if other, ok := used[cfg.DecoyPort]; ok {
			return fmt.Errorf("decoy sshd port %d is also used by %s", cfg.DecoyPort, other)
		}
	}
	return nil
}

// validateRelayUpstreams checks a relay's foreigns: at least one, unique aliases,
// each with endpoints and a relay key of its own.
func (cfg *AppConfig) validateRelayUpstreams() error {
	if len(cfg.ForeignNodes) == 0 {
		return fmt.Errorf("a relay needs at least one upstream foreign")
	}
	aliases := map[string]bool{}
	keys := map[string]string{}
	for _, n := range cfg.ForeignNodes {
		if n.Alias == "" {
			return fmt.Errorf("an upstream has no name")
		}
		if aliases[n.Alias] {
			return fmt.Errorf("upstream name %q is used twice", n.Alias)
		}
		aliases[n.Alias] = true
		if len(n.Endpoints) == 0 {
			return fmt.Errorf("upstream %q has no endpoints", n.Alias)
		}
		if !isHexKey(n.AuthToken) {
			return fmt.Errorf("upstream %q: the relay key must be 32 or more hex characters", n.Alias)
		}
		if n.AuthToken == cfg.AuthToken {
			return fmt.Errorf("upstream %q: the relay key must differ from the relay's own key", n.Alias)
		}
		if other, ok := keys[n.AuthToken]; ok {
			return fmt.Errorf("upstreams %q and %q use the same relay key", other, n.Alias)
		}
		keys[n.AuthToken] = n.Alias
		for _, ep := range n.Endpoints {
			if _, _, err := net.SplitHostPort(ep.Target); err != nil {
				return fmt.Errorf("upstream %q: endpoint %q: %w", n.Alias, ep.Target, err)
			}
		}
	}
	return nil
}

func isHexKey(s string) bool {
	if len(s) < 32 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
