package client

import (
	"strings"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

func TestShare(t *testing.T) {
	token := testToken("203.0.113.1")
	text, code, err := SealShare("خانه", token)
	if err != nil {
		t.Fatal(err)
	}
	if !IsShare(text) || IsShare(token) || IsShare("nonsense") || len(text) < 100 || text[0] != 'A' {
		t.Fatalf("not recognised: %s", text)
	}
	if len(cleanCode(code)) != shareCodeLen {
		t.Errorf("code %q", code)
	}
	// As it may come back from a chat and a keyboard.
	wrapped := " " + text[:40] + "\n" + text[40:] + "\n"
	for _, c := range []string{code, strings.ToLower(strings.ReplaceAll(code, "-", " "))} {
		name, got, err := OpenShare(wrapped, c)
		if err != nil || name != "خانه" {
			t.Fatalf("%q %v", name, err)
		}
		a, _ := ParseToken(token)
		b, err := ParseToken(got)
		if err != nil || a.AuthToken != b.AuthToken || a.TargetIP != b.TargetIP || len(a.Endpoints) != len(b.Endpoints) {
			t.Errorf("%+v %v", b, err)
		}
	}
	other := byte('A')
	if text[60] == other {
		other = 'B'
	}
	for _, c := range [][2]string{{text, ""}, {text, "0000-0000-0000"}, {text[:60] + string(other) + text[61:], code}} {
		if _, _, err := OpenShare(c[0], c[1]); ErrorCode(err) != CodeBadCode {
			t.Errorf("opened or wrong error: %v", err)
		}
	}
	if cleanCode("oil-0") != "0110" {
		t.Error(cleanCode("oil-0"))
	}
}

func TestHelperShareAndDomain(t *testing.T) {
	h, _ := newTestHelper(t)
	token := testToken("203.0.113.1")
	h.handle(Request{Cmd: "add", Name: "a", Token: token})
	id := h.activeID()
	if r := h.handle(Request{Cmd: "share", ID: id}); !r.OK || r.Text != token {
		t.Errorf("%+v", r)
	}
	if d := h.status().Servers[0].Domain; d != "sni.example" {
		t.Errorf("domain %q", d)
	}
	h.handle(Request{Cmd: "add", Token: pairing.Encode(pairing.Token{ExitIP: "203.0.113.1", AuthKey: strings.Repeat("a", 32),
		SNI: "panel.example.com", Endpoints: map[string]int{"ssh": 22, "tls": 443}})})
	if s := h.status().Servers; len(s) != 1 || s[0].Domain != "panel.example.com" {
		t.Errorf("%+v", s)
	}
	if r := h.handle(Request{Cmd: "share", ID: "nope"}); r.OK || r.Text != "" {
		t.Errorf("%+v", r)
	}
}
