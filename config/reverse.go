package config

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strconv"
)

func validReverseToken(token string) bool {
	key, err := hex.DecodeString(token)
	return err == nil && len(key) == 32
}

type ReverseListener struct {
	Bind  string `json:"bind"`
	Allow string `json:"allow"`
	Token string `json:"token"`
}

type ReverseHub struct {
	Address     string `json:"address"`
	Token       string `json:"token"`
	Pipes       int    `json:"pipes"`
	DialOutOnly bool   `json:"dial_out_only,omitempty"`
}

func checkReverseAddress(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	n, portErr := strconv.Atoi(port)
	if err != nil || host == "" || portErr != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("reverse address must be host:port with a port in 1-65535")
	}
	return host, nil
}

// ValidateReverse rejects an invalid opt-in configuration before a daemon opens sockets.
func (cfg *AppConfig) ValidateReverse() error {
	if hub := cfg.ReverseHub; hub != nil {
		if cfg.Role != "foreign" || !validReverseToken(hub.Token) || hub.Token == cfg.AuthToken || hub.Pipes < 3 || hub.Pipes > 64 {
			return fmt.Errorf("reverse_hub requires the foreign role, a separate token and 3–64 pipes")
		}
		if _, err := checkReverseAddress(hub.Address); err != nil {
			return err
		}
	}
	seen := false
	for _, node := range cfg.ForeignNodes {
		listener := node.ReverseListener
		if listener == nil {
			continue
		}
		if seen || cfg.Role != "iran" || !validReverseToken(listener.Token) || listener.Token == node.AuthToken {
			return fmt.Errorf("reverse_listener requires one hub node and a separate token")
		}
		seen = true
		host, err := checkReverseAddress(listener.Bind)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("reverse listener requires a specific bind IP")
		}
		prefix, err := netip.ParsePrefix(listener.Allow)
		if err != nil || prefix.Bits() == 0 {
			return fmt.Errorf("reverse listener requires a source CIDR allowlist")
		}
	}
	return nil
}
