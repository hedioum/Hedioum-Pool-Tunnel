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
