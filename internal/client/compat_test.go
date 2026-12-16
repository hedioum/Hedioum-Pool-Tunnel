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
