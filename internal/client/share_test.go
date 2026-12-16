package client

import (
	"context"
	"errors"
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

// The service remembers the user Share made, gives it back to the next Share of that
// server, and passes the server's answer codes on to the app.
func TestHelperRemembersSharedUser(t *testing.T) {
	h, _ := newTestHelper(t)
	token := testToken("203.0.113.1")
	h.handle(Request{Cmd: "add", Name: "a", Token: token})
	id := h.activeID()
	old := makeShareToken
	defer func() { makeShareToken = old }()
	var got []*SharedUser
	made := &SharedUser{Name: "share-1216-abcd", Key: strings.Repeat("c", 32)}
	makeShareToken = func(_ context.Context, tok, _ string, pending *SharedUser) (string, *SharedUser, error) {
		got = append(got, pending)
		if pending != nil {
			return "user-token", pending, nil
		}
		return "user-token", made, nil
	}
	for range 2 {
		if r := h.handle(Request{Cmd: "share", ID: id}); !r.OK || r.Text != "user-token" {
			t.Fatalf("%+v", r)
		}
	}
	if len(got) != 2 || got[0] != nil || got[1] == nil || *got[1] != *made {
		t.Fatalf("pending users passed: %+v", got)
	}
	h2, err := NewHelper(h.dir, h.logs, "")
	if err != nil {
		t.Fatal(err)
	}
	if s := h2.store.Servers[0].Shared; s == nil || *s != *made {
		t.Fatalf("not kept across a restart: %+v", s)
	}
	makeShareToken = func(context.Context, string, string, *SharedUser) (string, *SharedUser, error) {
		return "", nil, coded(CodeShareUnreachable, errors.New("no answer"))
	}
	if r := h.handle(Request{Cmd: "share", ID: id}); r.OK || r.Code != CodeShareUnreachable {
		t.Fatalf("the code did not reach the app: %+v", r)
	}
	// Sharing the server's own token asks the server nothing.
	if r := h.handle(Request{Cmd: "share", ID: id, Owner: true}); !r.OK || r.Text != token || r.Shared != "" {
		t.Fatalf("own token: %+v", r)
	}
	if len(h2.store.Device) != 64 || h2.store.Device != h.store.Device {
		t.Fatal("the device secret is not kept across a restart")
	}
}
