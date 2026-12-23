package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

// MaxRelays bounds the relays of one foreign: every login tries every key.
const MaxRelays = 64

type relayFile struct {
	Relays []Relay `json:"relays"`
}

// LoadRelays reads the relays file; a missing file is no relays.
func LoadRelays() ([]Relay, error) {
	b, err := os.ReadFile(RelaysPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f relayFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", RelaysPath(), err)
	}
	return f.Relays, nil
}

// SaveRelays checks the relays against the master key and the users and writes them
// atomically (0600), next to the users.
func SaveRelays(master string, users []User, list []Relay) error {
	if err := ValidateRelays(master, users, list); err != nil {
		return fmt.Errorf("not saved: %w", err)
	}
	if list == nil {
		list = []Relay{}
	}
	b, err := json.MarshalIndent(relayFile{Relays: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(UsersDir(), 0o700); err != nil {
		return err
	}
	return writeAtomic(RelaysPath(), b, 0o600)
}

// ValidateRelays checks names (the same form as user names, unique among the
// relays), keys (32 lower-case hex, unique, never the master key or a user's key)
// and what the relays advertise to the apps (an address and valid ports).
func ValidateRelays(master string, users []User, list []Relay) error {
	if len(list) > MaxRelays {
		return fmt.Errorf("a server holds at most %d relays", MaxRelays)
	}
	taken := map[string]string{strings.ToLower(master): "the server's own key"}
	for _, u := range users {
		taken[strings.ToLower(u.Key)] = "user " + u.Name
	}
	names := map[string]bool{}
	for _, r := range list {
		if err := ValidUserName(r.Name); err != nil {
			return fmt.Errorf("relay: %w", err)
		}
		if names[strings.ToLower(r.Name)] {
			return fmt.Errorf("relay %q appears twice", r.Name)
		}
		names[strings.ToLower(r.Name)] = true
		if !userKeyForm.MatchString(r.Key) {
			return fmt.Errorf("relay %q: the key must be 32 lower-case hex characters", r.Name)
		}
		if who, ok := taken[r.Key]; ok {
			return fmt.Errorf("relay %q: the key is already used by %s", r.Name, who)
		}
		taken[r.Key] = "relay " + r.Name
		if err := validRelayRoute(r); err != nil {
			return fmt.Errorf("relay %q: %w", r.Name, err)
		}
	}
	return nil
}

func validRelayRoute(r Relay) error {
	if r.Host == "" && len(r.IPs) == 0 {
		return errors.New("give a host or at least one address the apps can dial")
	}
	if r.Host != "" && net.ParseIP(r.Host) == nil && !validHostName(r.Host) {
		return fmt.Errorf("%q is not a host name or address", r.Host)
	}
	for _, ip := range r.IPs {
		if net.ParseIP(ip) == nil {
			return fmt.Errorf("%q is not an IP address", ip)
		}
	}
	if r.SNI != "" && !validHostName(r.SNI) {
		return fmt.Errorf("SNI %q is not a host name", r.SNI)
	}
	if len(r.Eps) == 0 {
		return errors.New("no ports: the apps need at least one mimic port on the relay")
	}
	for ty, p := range r.Eps {
		if ty == "" || p < 1 || p > 65535 {
			return fmt.Errorf("port %q=%d is not valid", ty, p)
		}
	}
	return nil
}

// validHostName accepts a DNS name of letters, digits, '-' and '.' labels.
func validHostName(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// RelayIndex returns the index of the relay called name (any case), or -1.
func RelayIndex(list []Relay, name string) int {
	for i, r := range list {
		if strings.EqualFold(r.Name, name) {
			return i
		}
	}
	return -1
}

// ValidRoutes reports why s is not a User.Routes value, or nil.
func ValidRoutes(s string) error {
	switch s {
	case RoutesAll, RoutesRelay, RoutesDirect:
		return nil
	}
	return fmt.Errorf("routes %q: use all, relay or direct", s)
}
