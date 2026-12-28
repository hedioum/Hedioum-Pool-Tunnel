package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReverseValidationOnLoad(t *testing.T) {
	const forwardToken = "existing-foreign-credential"
	valid := AppConfig{
		Role: "foreign", AuthToken: forwardToken,
		ReverseHub: &ReverseHub{Address: "hub.example:443", Token: strings.Repeat("ab", 32), Pipes: 3},
	}
	data, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := parseConfig(data)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.AuthToken != forwardToken || loaded.ReverseHub.DialOutOnly {
		t.Fatal("loading reverse settings changed the existing token or listener defaults")
	}
	for _, invalid := range []string{
		`{"role":"foreign","reverse_hub":{"address":"hub.example:443","token":"short","pipes":3}}`,
		`{"role":"iran","foreign_nodes":[{"alias":"reverse","reverse_listener":{"bind":"0.0.0.0:443","allow":"0.0.0.0/0","token":"abababababababababababababababababababababababababababababababab"}}]}`,
	} {
		if _, err := parseConfig([]byte(invalid)); err == nil {
			t.Fatal("loaded a malformed reverse configuration")
		}
	}
}
