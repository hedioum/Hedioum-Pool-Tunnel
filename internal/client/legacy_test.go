package client

import (
	"context"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/persona"
)

func TestUpgradeToken(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	set := func(name string) []string {
		types, err := persona.Resolve(name, key)
		if err != nil {
			t.Fatal(err)
		}
		return types
	}
	without := func(types []string, drop ...string) []string {
		return slices.DeleteFunc(slices.Clone(types), func(ty string) bool { return slices.Contains(drop, ty) })
	}
	type result struct {
		open, want []string
		persona    string
	}
	cases := map[string]result{
		"custom set":       {[]string{"ssh", "tls"}, []string{"ssh", "tls"}, ""},
		"mixed custom set": {[]string{"tls", "cpanel", "directadmin"}, []string{"tls", "cpanel", "directadmin"}, ""},
		"every mimic":      {slices.Collect(maps.Keys(pairing.DefaultPorts)), slices.Collect(maps.Keys(pairing.DefaultPorts)), ""},
		"nothing answers":  {},
	}
	for _, name := range persona.Names() { // one is the key's own, the others were forced
		cases[name] = result{set(name), set(name), name}
		cases[name+", ports blocked here"] = result{without(set(name), "ssh", "smtp", "imap"), set(name), name}
	}
	for name, c := range cases {
		probe := func(ep config.Endpoint, k string) bool { return k == key && slices.Contains(c.open, ep.Mimic) }
		raw, err := upgradeToken(context.Background(), " "+key+"\n", "203.0.113.1", probe)
		if len(c.want) == 0 {
			if err == nil {
				t.Errorf("%s: accepted", name)
			}
			continue
		}
		got, _, derr := pairing.Decode(raw)
		if err != nil || derr != nil {
			t.Errorf("%s: %v %v", name, err, derr)
			continue
		}
		have, want := slices.Sorted(maps.Keys(got.Endpoints)), slices.Sorted(slices.Values(c.want))
		if !slices.Equal(have, want) || got.Persona != c.persona || got.ExitIP != "203.0.113.1" {
			t.Errorf("%s: %q %v, want %q %v", name, got.Persona, have, c.persona, want)
		}
	}
}

// Against a real server: the old key alone must lead to the same endpoints as its token.
func TestUpgradeTokenLive(t *testing.T) {
	raw := os.Getenv("HEDIOUM_LIVE_TOKEN")
	if raw == "" {
		t.Skip("needs HEDIOUM_LIVE_TOKEN")
	}
	want, _, err := pairing.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	up, err := UpgradeToken(context.Background(), want.AuthKey, want.ExitIP)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := pairing.Decode(up); !maps.Equal(got.Endpoints, want.Endpoints) || got.Persona != want.Persona {
		t.Errorf("got %s %v, want %s %v", got.Persona, got.Endpoints, want.Persona, want.Endpoints)
	}
}
