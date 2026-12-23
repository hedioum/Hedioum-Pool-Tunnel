package egress

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/e2e"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
	"golang.org/x/time/rate"
)

const (
	rOwner = "00112233445566778899aabbccddeeff"
	rAli   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	rOnly  = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	rHome  = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	rSmall = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
	rRelay = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
	rOld   = "f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6"
	rOne   = "a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7a7"
	rDev   = "0102030405060708090a0b0c0d0e0f10"
)

var rTehran = config.Relay{Name: "tehran", Key: rRelay, ID: "e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1", Host: "r.example.ir", Eps: map[string]int{"tls": 443}}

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
		{Name: "old", Key: rOld, Expires: time.Now().Add(-time.Hour)},
		{Name: "one", Key: rOne, MaxDevices: 1},
	}
	if err := config.SaveUsers(rOwner, list); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveRelayFile(rOwner, list, config.RelayFile{Relays: []config.Relay{rTehran}, DirectHost: "198.51.100.9"}); err != nil {
		t.Fatal(err)
	}
	masterKey = rOwner
	syncs.reset()
	accounts = users.New(rOwner, list, usagePath())
	oldSet := authedSources
	authedSources = netx.NewTrustSet()
	t.Cleanup(func() { authedSources = oldSet })
	oldBase := directBase
	directBase = pairing.Route{Kind: pairing.RouteDirect, Endpoints: map[string]int{"ssh": 22}}
	t.Cleanup(func() { accounts, directBase = nil, oldBase })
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

// closedUnanswered reports whether the server closed the stream without a byte (for a
// stream inside the inner layer: refused before or at its handshake).
func closedUnanswered(s net.Conn) bool {
	_ = s.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := s.Read(make([]byte, 1))
	var ne net.Error
	return n == 0 && (errors.Is(err, io.EOF) || errors.Is(err, e2e.ErrAuth) || errors.Is(err, e2e.ErrNoReply)) && !(errors.As(err, &ne) && ne.Timeout())
}

// userKeys are the test users' own keys, which the app holds and the relay does not.
var userKeys = map[string]string{"ali": rAli, "only": rOnly, "home": rHome, "small": rSmall, "old": rOld, "one": rOne, "nobody": rAli}

// openAs opens a stream as a relay does for h, and inside it the app's inner layer with
// the user's own key and the device id h names (the header's own is ignored).
func openAs(t *testing.T, p *yamux.Session, h tunproto.AsHeader) net.Conn {
	t.Helper()
	return openAsWith(t, p, h, userKeys[h.User])
}

func openAsWith(t *testing.T, p *yamux.Session, h tunproto.AsHeader, key string) net.Conn {
	t.Helper()
	s, err := p.Open()
	if err != nil {
		t.Fatal(err)
	}
	dev, _ := hex.DecodeString(h.Device)
	h.Device = ""
	if err := tunproto.WriteAsHeader(s, h); err != nil {
		t.Fatal(err)
	}
	return e2e.Client(s, key, rTehran.ID, dev)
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
	// The relay's address is trusted once it logged in (evicted last, no SSH penalty).
	for end := time.Now().Add(5 * time.Second); !authedSources.Has(netx.SourceKey("127.0.0.1")); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the relay's address is not trusted")
		}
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
	// Each key is the user's key derived for this relay: none of them opens a direct pipe.
	if got["ali"] != tunproto.RelayAuthKey(rAli, rTehran.ID) || got["only"] != tunproto.RelayAuthKey(rOnly, rTehran.ID) ||
		got["small"] != tunproto.RelayAuthKey(rSmall, rTehran.ID) || len(got) != 5 {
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
	ali := tunproto.AsHeader{User: "ali", Device: rDev, Src: "5.6.7.8:4000", KeyID: rk(rAli)}
	a, err := asAccount(t, relay, ali)
	if err != nil || a.User != "ali" || a.Owner || a.State != users.OK || len(a.Routes) != 1 || a.Routes[0].Name != "tehran" || a.Routes[0].ID != rTehran.ID {
		t.Fatalf("ali through the relay: %+v %v", a, err)
	}
	if !asSpeedWorks(t, relay, ali) {
		t.Fatal("ali's relayed stream was not served")
	}
	if a, err := asAccount(t, relay, tunproto.AsHeader{User: "only", KeyID: rk(rOnly)}); err != nil || a.User != "only" || len(a.Routes) != 1 ||
		a.Routes[0].Kind != pairing.RouteRelay {
		t.Fatalf("relay-only user through the relay: %+v %v", a, err)
	}
	if a, err := asAccount(t, relay, tunproto.AsHeader{User: "small", KeyID: rk(rSmall)}); err != nil || a.State != users.Quota {
		t.Fatalf("a user out of quota is not told why: %+v %v", a, err)
	}
	if asSpeedWorks(t, relay, tunproto.AsHeader{User: "small", KeyID: rk(rSmall)}) {
		t.Fatal("a user out of quota got a stream through the relay")
	}
	if a, err := asAccount(t, relay, tunproto.AsHeader{User: "old", KeyID: rk(rOld)}); err != nil || a.State != users.Expired {
		t.Fatalf("an expired user is not told why: %+v %v", a, err)
	}
	if asSpeedWorks(t, relay, tunproto.AsHeader{User: "old", KeyID: rk(rOld)}) {
		t.Fatal("an expired user got a stream through the relay")
	}
	// Device limit: two devices of "one" behind the relay; the second is refused and
	// told why, the first keeps working.
	one1 := tunproto.AsHeader{User: "one", Device: rDev, KeyID: rk(rOne)}
	one2 := tunproto.AsHeader{User: "one", Device: "1112131415161718191a1b1c1d1e1f20", KeyID: rk(rOne)}
	if !asSpeedWorks(t, relay, one1) {
		t.Fatal("the first device of a one-device user was refused")
	}
	if asSpeedWorks(t, relay, one2) {
		t.Fatal("a second device got in through the relay")
	}
	if a, err := asAccount(t, relay, one2); err != nil || a.State != users.Devices {
		t.Fatalf("the second device is not told why: %+v %v", a, err)
	}
	if !asSpeedWorks(t, relay, one1) {
		t.Fatal("the first device lost its slot")
	}
	// The key the app used: the current one is served, an old one (reset) is not.
	if a, err := asAccount(t, relay, tunproto.AsHeader{User: "ali", KeyID: rk(rAli)}); err != nil || a.User != "ali" {
		t.Fatalf("ali with the current key id: %+v %v", a, err)
	}
	if _, err := asAccount(t, relay, tunproto.AsHeader{User: "ali", KeyID: rk(rOnly)}); err == nil {
		t.Fatal("ali was served with a key id that is not ali's key")
	}
	if _, err := asAccount(t, relay, tunproto.AsHeader{User: "ali"}); err == nil {
		t.Fatal("ali was served with no key id")
	}
	for name, key := range map[string]string{"nobody": rAli, "home": rHome} {
		if _, err := asAccount(t, relay, tunproto.AsHeader{User: name, KeyID: rk(key)}); err == nil {
			t.Fatalf("%s was carried through the relay", name)
		}
	}
	// A relay holds only keys derived for it: with one of them, or with no inner layer
	// at all (an app before v0.14), it cannot make a stream of ali's.
	forged := openAsWith(t, relay, ali, tunproto.RelayAuthKey(rAli, rTehran.ID))
	_, _ = forged.Write([]byte{tunproto.StreamAccount})
	if !closedUnanswered(forged) {
		t.Fatal("a stream made with the derived key was served")
	}
	forged.Close()
	plain, _ := relay.Open()
	_ = tunproto.WriteAsHeader(plain, ali)
	_, _ = plain.Write([]byte{tunproto.StreamTCP})
	_ = tunproto.WriteTCPHeader(plain, "canary.example.org:443") // what an app before v0.14 sends
	_, _ = plain.Write(make([]byte, 64))
	if !closedUnanswered(plain) {
		t.Fatal("a stream without the inner layer was served")
	}
	plain.Close()
	usage := func() int64 { u := accounts.UsageOf("ali"); return u.Up + u.Down }
	before := usage()
	// A replayed hello: the foreign answers it, but without the app's private key no
	// first record follows, and nothing counts for ali.
	rec, _ := relay.Open()
	_ = tunproto.WriteAsHeader(rec, tunproto.AsHeader{User: "ali", KeyID: rk(rAli)})
	hello := make([]byte, 1+1+32+16)
	hello[0], hello[1] = tunproto.StreamAccount, e2e.Version
	_, _ = rec.Write(hello)
	if !closedUnanswered(rec) {
		t.Fatal("a hello without the user's key was answered")
	}
	rec.Close()
	if usage() != before {
		t.Fatal("a refused stream counted for ali")
	}

	// No admin, device or nested relay frames inside a relayed stream.
	for _, inner := range []byte{tunproto.StreamAdmin, tunproto.StreamDevice, tunproto.StreamAs, tunproto.StreamRelaySync} {
		st := openAs(t, relay, ali)
		_, _ = st.Write([]byte{inner})
		_ = tunproto.WriteJSON(st, users.AdminRequest{Op: "list"})
		if !closedUnanswered(st) {
			t.Fatalf("inner stream 0x%02x was answered", inner)
		}
		st.Close()
	}
	// The relay itself is no user and no owner.
	for _, ty := range []byte{tunproto.StreamAdmin, tunproto.StreamAccount, tunproto.StreamTCP, tunproto.StreamUDP, tunproto.StreamSpeedtest} {
		st, _ := relay.Open()
		_, _ = st.Write([]byte{ty})
		if ty == tunproto.StreamSpeedtest {
			_ = tunproto.WriteSpeedtestHeader(st, 0x01, 1)
		} else {
			_ = tunproto.WriteJSON(st, users.AdminRequest{Op: "list"})
		}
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
		st := openAs(t, p, tunproto.AsHeader{User: "ali", KeyID: rk(rAli)})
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

func TestDirectRoute(t *testing.T) {
	dir := t.TempDir()
	defer config.OverridePath(filepath.Join(dir, "hedioum.json"))()
	cfg := &config.AppConfig{Mimics: []config.MimicListener{{Type: "ssh", Port: 22}, {Type: "tls", Port: 443, ServerName: "www.example.com"}}}
	r := directRoute(cfg)
	if r.Kind != pairing.RouteDirect || r.Host != "" || r.SNI != "www.example.com" || r.Endpoints["tls"] != 443 || r.Endpoints["ssh"] != 22 {
		t.Fatalf("direct route %+v", r)
	}
	masterKey = rOwner
	accounts = users.New(rOwner, nil, "")
	oldBase := directBase
	defer func() { accounts, directBase = nil, oldBase }()
	// No domain, no address from the CLI: no direct address is told.
	startRelays(cfg)
	if accounts.Direct().Host != "" {
		t.Fatalf("direct host %q from nowhere", accounts.Direct().Host)
	}
	// The address the owner gave relays add.
	if err := config.SaveRelayFile(rOwner, nil, config.RelayFile{Relays: []config.Relay{rTehran}, DirectHost: "198.51.100.9"}); err != nil {
		t.Fatal(err)
	}
	reloadRelays()
	if h := accounts.Direct().Host; h != "198.51.100.9" {
		t.Fatalf("direct host %q", h)
	}
	// Removing a relay keeps it; a domain wins over it.
	if err := config.SaveRelays(rOwner, nil, nil); err != nil {
		t.Fatal(err)
	}
	if f, _ := config.LoadRelayFile(); f.DirectHost != "198.51.100.9" {
		t.Fatal("SaveRelays lost the direct host")
	}
	cfg.Domain = "f.example.com"
	startRelays(cfg)
	if h := accounts.Direct().Host; h != "f.example.com" {
		t.Fatalf("the domain lost to %q", h)
	}
}

// A relays file that cannot be used adds and changes nothing, but its removals apply
// (a removal never waits for a fix); an unreadable users file does not stop a reload.
func TestReloadRelaysRefusesBadFile(t *testing.T) {
	relayFixture(t)
	bad := `{"name":"x","key":"` + rOwner + `","host":"h","eps":{"tls":1}}`
	tehran, _ := json.Marshal(rTehran)
	if err := os.WriteFile(config.RelaysPath(), []byte(`{"relays":[`+string(tehran)+`,`+bad+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloadRelays()
	if rs := accounts.Relays(); len(rs) != 1 || rs[0].Name != "tehran" {
		t.Fatalf("a bad relays file was taken: %+v", rs)
	}
	if err := os.WriteFile(config.RelaysPath(), []byte(`{"relays":[`+bad+`]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reloadRelays()
	if rs := accounts.Relays(); len(rs) != 0 {
		t.Fatalf("a relay the bad file no longer lists stayed: %+v", rs)
	}
	// The users file broken: the relays file is checked against the users in use.
	if err := config.SaveRelayFile(rOwner, nil, config.RelayFile{Relays: []config.Relay{rTehran}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.UsersPath(), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	reloadRelays()
	if rs := accounts.Relays(); len(rs) != 1 {
		t.Fatalf("a broken users file stopped the relays: %+v", rs)
	}
}

// rk is the key id of key derived for the test relay, as a relay names it.
func rk(key string) string { return tunproto.KeyID(tunproto.RelayAuthKey(key, rTehran.ID)) }

// A relay's long poll: up to date, it gets its answer when the users change, at once.
func TestSyncLongPoll(t *testing.T) {
	addr := relayFixture(t)
	relay, err := pipeFor(t, addr, rRelay)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := relay.Open()
	_ = tunproto.WriteSyncRequest(s, tunproto.SyncRequest{})
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	first, err := tunproto.ReadSyncReply(s)
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, _ = relay.Open()
	defer s.Close()
	_ = tunproto.WriteSyncRequest(s, tunproto.SyncRequest{Since: first.Gen, Wait: 30})
	got := make(chan tunproto.SyncReply, 1)
	go func() {
		_ = s.SetDeadline(time.Now().Add(10 * time.Second))
		rep, _ := tunproto.ReadSyncReply(s)
		got <- rep
	}()
	select {
	case rep := <-got:
		t.Fatalf("answered before any change: %+v", rep)
	case <-time.After(300 * time.Millisecond):
	}
	list, err := config.LoadUsers()
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	accounts.Update(list[:len(list)-1])
	select {
	case rep := <-got:
		if !rep.Full || rep.Gen == first.Gen || len(rep.Users) != len(first.Users)-1 && len(rep.Users) != len(first.Users) {
			t.Fatalf("after a change: %+v", rep)
		}
		if time.Since(began) > time.Second {
			t.Fatal("the change took too long to reach the relay")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the long poll was not answered on a change")
	}
}

// A relay holds only a few long polls at once; more are answered at once.
func TestLongPollsPerRelayBounded(t *testing.T) {
	for range maxWaitingPolls {
		if !polls.take("x") {
			t.Fatal("refused within the bound")
		}
	}
	if polls.take("x") {
		t.Fatal("one more long poll held")
	}
	if !polls.take("y") {
		t.Fatal("another relay was refused")
	}
	polls.give("y")
	polls.give("x")
	if !polls.take("x") {
		t.Fatal("a freed place was not given again")
	}
	for range maxWaitingPolls {
		polls.give("x")
	}
	if len(polls.n) != 0 {
		t.Fatalf("left %v", polls.n)
	}
}

// A relay's syncs are bounded: two answers at once, full lists at most a few in a
// burst and then one every fullSyncEvery; another relay is not held back.
func TestSyncsPerRelayBounded(t *testing.T) {
	l := &syncLimits{busy: map[string]int{}, full: map[string]*rate.Limiter{}}
	for range maxSyncsAtOnce {
		if !l.allow("x", false) {
			t.Fatal("refused within the bound")
		}
	}
	if l.allow("x", false) || !l.allow("y", false) {
		t.Fatal("the bound is not per relay")
	}
	l.done("x")
	l.done("x")
	l.done("y")
	n := 0
	for range 10 {
		if l.allow("x", true) {
			n++
			l.done("x")
		}
	}
	if n != fullSyncBurst {
		t.Fatalf("%d full lists in a burst, want %d", n, fullSyncBurst)
	}
	if !l.allow("x", false) {
		t.Fatal("a question for changes was refused with the full lists used up")
	}
	l.done("x")
	if len(l.busy) != 0 {
		t.Fatalf("left %v", l.busy)
	}
}

// recorder is a relay's view of one stream: every byte it copies, both ways.
type recorder struct {
	net.Conn
	mu   sync.Mutex
	seen strings.Builder
}

func (r *recorder) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	r.mu.Lock()
	r.seen.Write(p[:n])
	r.mu.Unlock()
	return n, err
}

func (r *recorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.seen.Write(p)
	r.mu.Unlock()
	return r.Conn.Write(p)
}

func (r *recorder) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen.String()
}

// What a relay copies is sealed: neither the app's target and payload nor the
// foreign's answer is in it. The header the relay writes is (the positive control:
// the recorder sees the stream).
func TestRelaySeesNoPlaintext(t *testing.T) {
	addr := relayFixture(t)
	relay, err := pipeFor(t, addr, rRelay)
	if err != nil {
		t.Fatal(err)
	}
	open := func() (*recorder, net.Conn) {
		s, err := relay.Open()
		if err != nil {
			t.Fatal(err)
		}
		rec := &recorder{Conn: s}
		if err := tunproto.WriteAsHeader(rec, tunproto.AsHeader{User: "ali", KeyID: rk(rAli)}); err != nil {
			t.Fatal(err)
		}
		return rec, e2e.Client(rec, rAli, rTehran.ID, nil)
	}
	// The account answer: the app reads it, the relay never sees it.
	rec, app := open()
	_ = app.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := app.Write([]byte{tunproto.StreamAccount}); err != nil {
		t.Fatal(err)
	}
	var a users.Account
	if err := tunproto.ReadJSON(app, &a); err != nil || a.User != "ali" || len(a.Routes) != 1 {
		t.Fatalf("%+v %v", a, err)
	}
	app.Close()
	if w := rec.String(); strings.Contains(w, "r.example.ir") || strings.Contains(w, `"user"`) {
		t.Fatalf("the relay saw the account answer: %q", w)
	} else if !strings.Contains(w, "ali") {
		t.Fatal("the recorder saw nothing of the stream")
	}
	// A TCP stream to a canary name, and UDP with a canary payload.
	rec, app = open()
	_ = app.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tunproto.WriteTCPHeader(app, "canary-host.invalid:443"); err != nil {
		t.Fatal(err)
	}
	_, _ = app.Write([]byte("GET /canary-path HTTP/1.1\r\n\r\n"))
	_, _ = io.Copy(io.Discard, app)
	app.Close()
	rec2, udp := open()
	_ = udp.SetDeadline(time.Now().Add(2 * time.Second))
	if err := tunproto.WriteUDPHeader(udp); err != nil {
		t.Fatal(err)
	}
	_ = tunproto.WriteDatagram(udp, tunproto.Addr{Domain: "canary-udp.invalid", Port: 53}, []byte("canary-datagram"))
	time.Sleep(200 * time.Millisecond)
	udp.Close()
	// Wait for the foreign's side to end (it closes the stream once its handler is
	// done), so nothing of it runs after the test.
	_, _ = io.Copy(io.Discard, udp)
	for _, w := range []string{rec.String(), rec2.String()} {
		if strings.Contains(w, "canary") {
			t.Fatalf("the relay saw plaintext: %q", w)
		}
	}
}
