package client

import (
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

func TestCompat(t *testing.T) {
	p := tunproto.Protocol
	for _, c := range []struct {
		server int
		want   string
	}{{p, ""}, {p - 1, ""}, {p + 1, ""}, {p - 2, CompatUpdateServer}, {p + 2, CompatUpdateApp}} {
		if got := compat(c.server); got != c.want {
			t.Errorf("compat(%d) = %q, want %q", c.server, got, c.want)
		}
	}
	if compat(1) != "" {
		t.Error("a server from before the version question must still work")
	}
}

// An update is offered for a server older than the one this app installs, and for one
// too old to say its version.
func TestServerVerJudged(t *testing.T) {
	latest := targetServerVersion()
	for _, c := range []struct {
		release string
		want    bool
	}{{"", true}, {"0.1.0", true}, {latest, false}, {"99.0.0", false}} {
		v := ServerVer{Protocol: tunproto.Protocol, Release: c.release}.judged(nil, false)
		if v.Outdated != c.want || v.Latest != latest {
			t.Errorf("release %q: %+v", c.release, v)
		}
	}
}

// The key is the server's own when the account says so, or when a server older than
// users leaves the question unanswered; a newer one that does not answer lost a pipe.
func TestServerVerOwner(t *testing.T) {
	owner, user := &Account{Owner: true}, &Account{User: "sara"}
	for _, c := range []struct {
		release string
		acct    *Account
		silent  bool
		want    bool
	}{
		{"0.13.1", owner, false, true},
		{"0.13.1", user, false, false},
		{"0.13.1", nil, false, false},
		{"0.13.1", nil, true, false},
		{"0.12.4", nil, true, true},
		{"", nil, true, true},
		{"0.12.4", nil, false, false}, // not asked yet
	} {
		if got := (ServerVer{Release: c.release}).judged(c.acct, c.silent).Owner; got != c.want {
			t.Errorf("%+v: owner %v", c, got)
		}
	}
}

// The helper keeps what the active server said and marks servers this app installed,
// and both survive a re-add of the same server and a restart of the service.
func TestHelperRemembersServer(t *testing.T) {
	h, _ := newTestHelper(t)
	if r := h.handle(Request{Cmd: "add", Token: testToken("203.0.113.7"), Setup: true}); !r.OK {
		t.Fatal(r.Error)
	}
	v := &ServerVer{Protocol: 2, Release: "v1.0.0"}
	h.publish(Event{State: StateConnected, ServerVer: v})
	if r := h.handle(Request{Cmd: "add", Name: "again", Token: testToken("203.0.113.7")}); !r.OK {
		t.Fatal(r.Error)
	}
	h.publish(Event{State: StateConnected, ServerVer: v})
	h2, err := NewHelper(h.dir, h.logs, "")
	if err != nil {
		t.Fatal(err)
	}
	st := h2.status()
	if len(st.Servers) != 1 || !st.Servers[0].Setup || st.Servers[0].Seen == nil || *st.Servers[0].Seen != *v {
		t.Fatalf("%+v", st.Servers)
	}
}
