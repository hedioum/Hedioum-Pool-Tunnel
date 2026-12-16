package egress

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/client"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// The whole path for users: a user's key opens the server through a real hub, a user
// over the limit keeps the pipes but every stream is refused and the account question
// says why, only the owner may manage users, and what the owner changes reaches the
// users file and the running server.
func TestUsersEndToEnd(t *testing.T) {
	const (
		owner = "00112233445566778899aabbccddeeff"
		ali   = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
		full  = "f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0"
	)
	dir := t.TempDir()
	defer config.OverridePath(filepath.Join(dir, "hedioum.json"))()
	list := []config.User{{Name: "ali", Key: ali}, {Name: "full", Key: full, QuotaBytes: 1}}
	if err := config.SaveUsers(owner, list); err != nil {
		t.Fatal(err)
	}
	masterKey = owner
	accounts = users.New(owner, list, usagePath())
	defer func() { accounts = nil }()
	// "full" has used its byte already.
	used := accounts.Open(full, "192.0.2.9", nil)
	_, _ = used.Conn(nopConn{}).Write([]byte("xx"))
	used.Close()
	accounts.Enforce()

	// The egress refuses loopback targets, so a speed-test stream stands for "a
	// stream the server serves".
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m := &mimic.TLSMimic{Token: owner, Keys: accounts.Keys, Filter: securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleIncomingConnection(c, c, m, "tls", func() {})
		}
	}()
	hubFor := func(key string) *ingress.LocalHub {
		node := config.ForeignNode{Alias: "server", TargetIP: "127.0.0.1", AuthToken: key, MinConnections: 2, MaxConnections: 4,
			BandwidthLimitMbps: 60, BandwidthJitterMbps: 15, Endpoints: []config.Endpoint{{Target: ln.Addr().String(), Mimic: "tls"}}}
		hub := ingress.StartLocalHub(node, 1, 2, nil)
		for end := time.Now().Add(15 * time.Second); hub.Stats().ActiveConns < 1; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("no pipes for key %s", key[:4])
			}
		}
		return hub
	}
	ctx := context.Background()

	// Ali gets in, may use streams, and may not manage users.
	hub := hubFor(ali)
	a, err := hub.Account(ctx)
	if err != nil || a.User != "ali" || a.State != users.OK || a.Owner {
		t.Fatalf("ali's account: %+v, %v", a, err)
	}
	if _, err := hub.Admin(ctx, users.AdminRequest{Op: "list"}); !errors.Is(err, ingress.ErrNoAnswer) {
		t.Fatalf("a user managed users: %v", err)
	}
	if !speedStreamWorks(hub) {
		t.Fatal("ali's streams are refused")
	}
	hub.Close()

	// "full" keeps its pipes but is told why nothing works.
	hub = hubFor(full)
	if a, err := hub.Account(ctx); err != nil || a.State != users.Quota {
		t.Fatalf("full's account: %+v, %v", a, err)
	}
	if speedStreamWorks(hub) {
		t.Fatal("a user over quota got a stream")
	}
	hub.Close()

	// The owner manages users through the tunnel.
	hub = hubFor(owner)
	defer hub.Close()
	if a, err := hub.Account(ctx); err != nil || !a.Owner {
		t.Fatalf("owner's account: %+v, %v", a, err)
	}
	days := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	dev := 2
	r, err := hub.Admin(ctx, users.AdminRequest{Op: "add", Name: "bita", Limits: users.Limits{Expires: &days, MaxDevices: &dev}})
	if err != nil || r.User == nil || len(r.User.Key) != 32 || r.User.MaxDevices != 2 {
		t.Fatalf("add: %+v, %v", r, err)
	}
	bitaKey := r.User.Key
	if _, err := hub.Admin(ctx, users.AdminRequest{Op: "add", Name: "bita"}); err == nil {
		t.Fatal("the same name added twice")
	}
	r, err = hub.Admin(ctx, users.AdminRequest{Op: "list"})
	if err != nil || len(r.Users) != 3 || r.Users[1].State != users.Quota {
		t.Fatalf("list: %+v, %v", r, err)
	}
	saved, err := config.LoadUsers()
	if err != nil || len(saved) != 3 || saved[2].Key != bitaKey {
		t.Fatalf("users file: %+v, %v", saved, err)
	}
	// The new key opens the server at once.
	bhub := hubFor(bitaKey)
	if a, err := bhub.Account(ctx); err != nil || a.User != "bita" {
		t.Fatalf("bita: %+v, %v", a, err)
	}
	// Removing the user closes bita's pipes and the key stops working.
	if _, err := hub.Admin(ctx, users.AdminRequest{Op: "remove", Name: "bita"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); bhub.Stats().ActiveConns > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the removed user's pipes stayed up")
		}
	}
	bhub.Close()
	for _, k := range accounts.Keys() {
		if k == bitaKey {
			t.Fatal("the removed key is still in the key set")
		}
	}
}

// speedStreamWorks opens a short download test: it works only on a stream the
// server serves.
func speedStreamWorks(hub *ingress.LocalHub) bool {
	s, err := hub.Speedtest(0x01, 1)
	if err != nil {
		return false
	}
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(5 * time.Second))
	n, _ := io.ReadFull(s, make([]byte, 1024))
	return n == 1024
}

type nopConn struct{ net.Conn }

func (nopConn) Write(p []byte) (int, error) { return len(p), nil }

// Share in the apps makes a new user on a server that keeps users, and hands a user's
// own token on as it is.
// A device id from the app decides what one device is: two installs from the same
// address are two devices, and a pipe of an app with no id is counted by address.
func TestDeviceIDEndToEnd(t *testing.T) {
	const (
		owner = "00112233445566778899aabbccddeeff"
		one   = "0e0e0e0e0e0e0e0e0e0e0e0e0e0e0e0e"
	)
	dir := t.TempDir()
	defer config.OverridePath(filepath.Join(dir, "hedioum.json"))()
	list := []config.User{{Name: "one", Key: one, MaxDevices: 1}}
	masterKey = owner
	accounts = users.New(owner, list, usagePath())
	defer func() { accounts = nil }()
	defer ingress.SetDeviceSecret(nil)
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m := &mimic.TLSMimic{Token: owner, Keys: accounts.Keys, Filter: securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleIncomingConnection(c, c, m, "tls", func() {})
		}
	}()
	install := func(secret string) *ingress.LocalHub {
		ingress.SetDeviceSecret([]byte(secret))
		node := config.ForeignNode{Alias: "server", TargetIP: "127.0.0.1", AuthToken: one, MinConnections: 1, MaxConnections: 1,
			Endpoints: []config.Endpoint{{Target: ln.Addr().String(), Mimic: "tls"}}}
		hub := ingress.StartLocalHub(node, 0, 0, nil)
		for end := time.Now().Add(15 * time.Second); hub.Stats().ActiveConns < 1; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("no pipe")
			}
		}
		return hub
	}
	a := install("install-a")
	defer a.Close()
	if !speedStreamWorks(a) {
		t.Fatal("the first device was refused")
	}
	b := install("install-b") // the same address (loopback), another install
	defer b.Close()
	if speedStreamWorks(b) {
		t.Fatal("a second device behind the same address got in")
	}
	if acc, err := b.Account(context.Background()); err != nil || acc.State != users.Devices {
		t.Fatalf("the second device was not told why: %+v %v", acc, err)
	}
	a2 := install("install-a") // the first device again, on another pipe
	defer a2.Close()
	if !speedStreamWorks(a2) {
		t.Fatal("the first device's second pipe was counted as another device")
	}
}

func TestShareMakesUser(t *testing.T) {
	const owner = "00112233445566778899aabbccddeeff"
	dir := t.TempDir()
	defer config.OverridePath(filepath.Join(dir, "hedioum.json"))()
	masterKey = owner
	accounts = users.New(owner, nil, usagePath())
	defer func() { accounts = nil }()
	cert, err := tlscert.LoadOrCreate(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	m := &mimic.TLSMimic{Token: owner, Keys: accounts.Keys, Filter: securestream.NewReplayFilter(0),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil }}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleIncomingConnection(c, c, m, "tls", func() {})
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	token := pairing.Encode(pairing.Token{ExitIP: "127.0.0.1", AuthKey: owner, Endpoints: map[string]int{"tls": port}})

	shared, made, err := client.ShareToken(context.Background(), token, "", nil)
	if err != nil || made == nil {
		t.Fatal(err)
	}
	st, _, err := pairing.Decode(shared)
	if err != nil || st.AuthKey == owner || st.AuthKey != made.Key || st.ExitIP != "127.0.0.1" || st.Endpoints["tls"] != port {
		t.Fatalf("shared token %+v, %v", st, err)
	}
	saved, _ := config.LoadUsers()
	if len(saved) != 1 || saved[0].Name != made.Name || saved[0].Key != st.AuthKey {
		t.Fatalf("users file %+v", saved)
	}
	// Opening Share again hands out the same user while nobody has used it.
	again, made2, err := client.ShareToken(context.Background(), token, "", made)
	if err != nil || again != shared || made2 != made {
		t.Fatalf("second look: %v, same token %v", err, again == shared)
	}
	// Once the friend has connected, the next Share makes a new user.
	s := accounts.Open(made.Key, "198.51.100.7", nil)
	s.Close()
	third, made3, err := client.ShareToken(context.Background(), token, "", made)
	if err != nil || third == shared || made3 == nil || made3.Name == made.Name {
		t.Fatalf("after use: %v, %+v", err, made3)
	}
	// The friend shares on: their token goes as it is (no user can make users).
	fwd, none, err := client.ShareToken(context.Background(), shared, "", nil)
	if err != nil || fwd != shared || none != nil {
		t.Fatalf("re-share: %v (changed: %v)", err, fwd != shared)
	}

	// The apps manage users without ever seeing a key, and get a user's token
	// through share.
	ctx := context.Background()
	q, dev := int64(5<<30), 2
	list, one, err := client.ManageUsers(ctx, token, users.AdminRequest{Op: "add", Name: "sara", Limits: users.Limits{QuotaBytes: &q, MaxDevices: &dev}})
	if err != nil || one == nil || one.Name != "sara" || one.QuotaBytes != q || list != nil {
		t.Fatalf("add: %+v %+v %v", list, one, err)
	}
	list, _, err = client.ManageUsers(ctx, token, users.AdminRequest{Op: "list"})
	if err != nil || len(list) != 3 || list[2].Name != "sara" || list[2].MaxDevices != 2 {
		t.Fatalf("list: %+v %v", list, err)
	}
	sara, err := client.UserToken(ctx, token, "sara")
	if st, _, _ := pairing.Decode(sara); err != nil || st == nil || st.AuthKey == owner || len(st.AuthKey) != 32 {
		t.Fatalf("sara's token: %v", err)
	}
	if _, err := client.UserToken(ctx, token, "nobody"); err == nil {
		t.Fatal("a token for a user that does not exist")
	}
	// A user's token cannot manage users.
	if _, _, err := client.ManageUsers(ctx, sara, users.AdminRequest{Op: "list"}); client.ErrorCode(err) != client.CodeUsersUnsupported {
		t.Fatalf("a user managed users: %v", err)
	}
}
