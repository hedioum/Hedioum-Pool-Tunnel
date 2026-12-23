package egress

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

const (
	rOwner = "00112233445566778899aabbccddeeff"
	rAli   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	rOnly  = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	rHome  = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	rSmall = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
	rRelay = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
	rDev   = "0102030405060708090a0b0c0d0e0f10"
)

var rTehran = config.Relay{Name: "tehran", Key: rRelay, Host: "r.example.ir", Eps: map[string]int{"tls": 443}}

// relayFixture is a foreign with users and one relay, serving the SSH mimic on
// loopback.
func relayFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	restore := config.OverridePath(filepath.Join(dir, "hedioum.json"))
	t.Cleanup(restore)
	list := []config.User{
		{Name: "ali", Key: rAli},
		{Name: "only", Key: rOnly, Routes: config.RoutesRelay},
		{Name: "home", Key: rHome, Routes: config.RoutesDirect},
		{Name: "small", Key: rSmall, QuotaBytes: 1},
	}
	if err := config.SaveUsers(rOwner, list); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveRelays(rOwner, list, []config.Relay{rTehran}); err != nil {
		t.Fatal(err)
	}
	masterKey = rOwner
	accounts = users.New(rOwner, list, usagePath())
	t.Cleanup(func() { accounts = nil })
	accounts.SetDirect(pairing.Route{Host: "198.51.100.9", Endpoints: map[string]int{"ssh": 22}})
	reloadRelays()
	used := accounts.Open(rSmall, "192.0.2.9", nil)
	_, _ = used.Conn(nopConn{}).Write([]byte("xx"))
	used.Close()
	accounts.Enforce()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	decoy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	decoy.Close() // nothing answers there: a stranger is dropped
	m := &mimic.SSHMimic{Token: rOwner, Keys: accounts.Keys, Filter: securestream.NewReplayFilter(0), DecoyAddr: decoy.Addr().String()}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleIncomingConnection(c, c, m, "ssh", func() {})
		}
	}()
	return ln.Addr().String()
}

// pipeFor opens one authenticated pipe with key, as a hub (or a relay) would.
func pipeFor(t *testing.T, addr, key string) (*yamux.Session, error) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	sc, err := (&mimic.SSHClient{Token: key}).Dial(c)
	if err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = false
	cfg.LogOutput = io.Discard
	s, err := yamux.Client(sc, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, nil
}

// closedUnanswered reports whether the server closed the stream without a byte.
func closedUnanswered(s net.Conn) bool {
	_ = s.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := s.Read(make([]byte, 1))
	return n == 0 && errors.Is(err, io.EOF)
}

func openAs(t *testing.T, p *yamux.Session, h tunproto.AsHeader) net.Conn {
	t.Helper()
	s, err := p.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := tunproto.WriteAsHeader(s, h); err != nil {
		t.Fatal(err)
	}
	return s
}

func asAccount(t *testing.T, p *yamux.Session, h tunproto.AsHeader) (users.Account, error) {
	t.Helper()
	s := openAs(t, p, h)
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := s.Write([]byte{tunproto.StreamAccount}); err != nil {
		return users.Account{}, err
	}
	var a users.Account
	err := tunproto.ReadJSON(s, &a)
	return a, err
}

func asSpeedWorks(t *testing.T, p *yamux.Session, h tunproto.AsHeader) bool {
	t.Helper()
	s := openAs(t, p, h)
	defer s.Close()
	if err := tunproto.WriteSpeedtestHeader(s, 0x01, 1); err != nil {
		return false
	}
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	n, _ := io.ReadFull(s, make([]byte, 1024))
	return n == 1024
}

// The relay's whole path on the foreign: a relay authenticates with its own key,
// syncs the users it may let in (never the owner's key), and its StreamAs streams are
// served as the named user, with the limits and the account answer of a direct pipe.
func TestRelayEndToEnd(t *testing.T) {
	addr := relayFixture(t)
	relay, err := pipeFor(t, addr, rRelay)
	if err != nil {
		t.Fatalf("the relay's key did not open a pipe: %v", err)
	}

	// Sync.
	s, _ := relay.Open()
	if err := tunproto.WriteSyncRequest(s, tunproto.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	rep, err := tunproto.ReadSyncReply(s)
	s.Close()
	if err != nil || !rep.Full || rep.Gen == 0 {
		t.Fatalf("sync: %+v %v", rep, err)
	}
	got := map[string]string{}
	for _, u := range rep.Users {
		got[u.Name] = u.Key
		if u.Key == rOwner || u.Key == rRelay {
			t.Fatalf("sync carried the key of %s", u.Name)
		}
	}
	if got["ali"] != rAli || got["only"] != rOnly || got["small"] != rSmall || len(got) != 3 {
		t.Fatalf("sync users %v", got)
	}
	s, _ = relay.Open()
	_ = tunproto.WriteSyncRequest(s, tunproto.SyncRequest{Since: rep.Gen})
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	same, err := tunproto.ReadSyncReply(s)
	s.Close()
	if err != nil || same.Full || len(same.Users) != 0 || same.Gen != rep.Gen {
		t.Fatalf("sync with the current generation: %+v %v", same, err)
	}

	// Relayed streams as users.
	ali := tunproto.AsHeader{User: "ali", Device: rDev, Src: "5.6.7.8:4000"}
	a, err := asAccount(t, relay, ali)
	if err != nil || a.User != "ali" || a.Owner || a.State != users.OK || len(a.Routes) != 2 {
		t.Fatalf("ali through the relay: %+v %v", a, err)
	}
	if !asSpeedWorks(t, relay, ali) {
		t.Fatal("ali's relayed stream was not served")
	}
	if a, err := asAccount(t, relay, tunproto.AsHeader{User: "only"}); err != nil || a.User != "only" || len(a.Routes) != 1 ||
		a.Routes[0].Kind != pairing.RouteRelay {
		t.Fatalf("relay-only user through the relay: %+v %v", a, err)
	}
	if a, err := asAccount(t, relay, tunproto.AsHeader{User: "small"}); err != nil || a.State != users.Quota {
		t.Fatalf("a user out of quota is not told why: %+v %v", a, err)
	}
	if asSpeedWorks(t, relay, tunproto.AsHeader{User: "small"}) {
		t.Fatal("a user out of quota got a stream through the relay")
	}
	for _, name := range []string{"nobody", "home"} {
		if _, err := asAccount(t, relay, tunproto.AsHeader{User: name}); err == nil {
			t.Fatalf("%s was carried through the relay", name)
		}
	}
	// No admin, device or nested relay frames inside a relayed stream.
	for _, inner := range []byte{tunproto.StreamAdmin, tunproto.StreamAs, tunproto.StreamRelaySync} {
		st := openAs(t, relay, ali)
		_, _ = st.Write([]byte{inner})
		_ = tunproto.WriteJSON(st, users.AdminRequest{Op: "list"})
		if !closedUnanswered(st) {
			t.Fatalf("inner stream 0x%02x was answered", inner)
		}
		st.Close()
	}
	// The relay itself is no user and no owner.
	for _, ty := range []byte{tunproto.StreamAdmin, tunproto.StreamAccount, tunproto.StreamTCP, tunproto.StreamUDP} {
		st, _ := relay.Open()
		_, _ = st.Write([]byte{ty})
		_ = tunproto.WriteJSON(st, users.AdminRequest{Op: "list"})
		if !closedUnanswered(st) {
			t.Fatalf("the relay's own stream 0x%02x was answered", ty)
		}
		st.Close()
	}
	// The version question is fine.
	vs, _ := relay.Open()
	_ = tunproto.WriteVersionRequest(vs, tunproto.Protocol)
	_ = vs.SetDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := tunproto.ReadVersionReply(vs); err != nil {
		t.Fatalf("version through the relay pipe: %v", err)
	}
	vs.Close()

	// The traffic of ali's relayed streams counts on ali.
	if u := accounts.UsageOf("ali"); u.Up+u.Down < 1024 {
		t.Fatalf("ali's relayed traffic was not counted: %+v", u)
	}

	// Removing the relay from the file closes its pipes and its key stops working.
	if err := config.SaveRelays(rOwner, nil, nil); err != nil {
		t.Fatal(err)
	}
	reloadRelays()
	select {
	case <-relay.CloseChan():
	case <-time.After(5 * time.Second):
		t.Fatal("a removed relay's pipe stayed up")
	}
	if _, err := pipeFor(t, addr, rRelay); err == nil {
		t.Fatal("a removed relay's key opened a pipe")
	}
}

// Users' own pipes: a relay-only user's key meets the decoy, and relay frames from a
// user's or the owner's pipe are dropped as unknown streams.
func TestRelayFramesOnlyFromRelays(t *testing.T) {
	addr := relayFixture(t)
	if _, err := pipeFor(t, addr, rOnly); err == nil {
		t.Fatal("a relay-only user opened a direct pipe")
	}
	for _, key := range []string{rAli, rOwner} {
		p, err := pipeFor(t, addr, key)
		if err != nil {
			t.Fatal(err)
		}
		st := openAs(t, p, tunproto.AsHeader{User: "ali"})
		_, _ = st.Write([]byte{tunproto.StreamAccount})
		if !closedUnanswered(st) {
			t.Fatalf("StreamAs from a non-relay pipe (%s) was served", key[:4])
		}
		st.Close()
		st, _ = p.Open()
		_ = tunproto.WriteSyncRequest(st, tunproto.SyncRequest{})
		if !closedUnanswered(st) {
			t.Fatalf("sync from a non-relay pipe (%s) was answered", key[:4])
		}
		st.Close()
	}
}

func TestDirectRouteAndLearnedHost(t *testing.T) {
	cfg := &config.AppConfig{Mimics: []config.MimicListener{{Type: "ssh", Port: 22}, {Type: "tls", Port: 443, ServerName: "www.example.com"}}}
	r := directRoute(cfg)
	if r.Kind != pairing.RouteDirect || r.Host != "" || r.SNI != "www.example.com" || r.Endpoints["tls"] != 443 || r.Endpoints["ssh"] != 22 {
		t.Fatalf("direct route %+v", r)
	}
	accounts = users.New(rOwner, nil, "")
	defer func() { accounts = nil }()
	accounts.SetDirect(r)
	learnDirectHost(&net.TCPAddr{IP: net.ParseIP("10.0.0.5")})
	if accounts.Direct().Host != "" {
		t.Fatal("a private address was learned")
	}
	learnDirectHost(&net.TCPAddr{IP: net.ParseIP("2a01:4f8::1")})
	learnDirectHost(&net.TCPAddr{IP: net.ParseIP("::ffff:198.51.10.20")})
	if h := accounts.Direct().Host; h != "198.51.10.20" {
		t.Fatalf("learned %q, want the IPv4 address", h)
	}
	learnDirectHost(&net.TCPAddr{IP: net.ParseIP("2a01:4f8::2")})
	if h := accounts.Direct().Host; h != "198.51.10.20" {
		t.Fatal("IPv6 replaced IPv4")
	}
	cfg.Domain = "f.example.com"
	accounts.SetDirect(directRoute(cfg))
	learnDirectHost(&net.TCPAddr{IP: net.ParseIP("198.51.10.21")})
	if h := accounts.Direct().Host; h != "f.example.com" {
		t.Fatalf("the domain was replaced by %q", h)
	}
}

// A users file a relay's key now collides with keeps the relays as they were; a
// relays file that cannot be used is not taken.
func TestReloadRelaysRefusesBadFile(t *testing.T) {
	relayFixture(t)
	if err := os.WriteFile(config.RelaysPath(), []byte(`{"relays":[{"name":"x","key":"`+rOwner+`","host":"h","eps":{"tls":1}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloadRelays()
	if rs := accounts.Relays(); len(rs) != 1 || rs[0].Name != "tehran" {
		t.Fatalf("a bad relays file was taken: %+v", rs)
	}
}
