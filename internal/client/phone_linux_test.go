package client

import (
	"bytes"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

func phoneToken(ip string) string {
	return pairing.Encode(pairing.Token{ExitIP: ip, AuthKey: testKey, Endpoints: map[string]int{"tls": 443}})
}

func TestPhoneRoutesAreThePublicAddresses(t *testing.T) {
	var r []netip.Prefix
	for _, s := range phoneRoutes {
		r = append(r, netip.MustParsePrefix(s))
	}
	in := func(s string) bool {
		a := netip.MustParseAddr(s)
		for _, p := range r {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	for _, s := range []string{"1.1.1.1", "9.255.255.255", "11.0.0.0", "100.64.0.1", "172.15.255.255", "172.32.0.0", "192.167.255.255", "192.169.0.0", "169.253.0.1", "198.18.0.2", "223.255.255.255"} {
		if !in(s) {
			t.Errorf("%s would leave outside the tunnel", s)
		}
	}
	for _, s := range []string{"10.0.0.1", "127.0.0.1", "169.254.1.1", "172.16.0.1", "172.31.255.255", "192.168.1.1", "224.0.0.251"} {
		if in(s) {
			t.Errorf("%s would not be reachable", s)
		}
	}
}

// The saved servers survive a restart, are unreadable on disk, and a wrong key means an
// empty list rather than an app that does not start.
func TestPhoneStateIsSealed(t *testing.T) {
	dir, key := t.TempDir(), bytes.Repeat([]byte{7}, 32)
	a, err := NewPhoneApp(dir, key, NewPhone())
	if err != nil {
		t.Fatal(err)
	}
	if r := a.Do(AppRequest{Request: Request{Cmd: "add", Name: "Home", Token: phoneToken("5.6.7.8")}}); !r.OK {
		t.Fatal(r.Error)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if bytes.Contains(raw, []byte("Home")) || bytes.Contains(raw, []byte("servers")) {
		t.Error("the state is readable")
	}
	for want := 1; want >= 0; want-- { // the right key, then a wrong one
		k := byte(8 - want)
		a, err := NewPhoneApp(dir, bytes.Repeat([]byte{k}, 32), NewPhone())
		if err != nil {
			t.Fatal(err)
		}
		if n := len(a.Do(AppRequest{Request: Request{Cmd: "status"}}).Status.Servers); n != want {
			t.Errorf("key %d: %d servers, want %d", k, n, want)
		}
	}
}

// A shared server goes through the app's socket from one phone to another.
func TestPhoneSharesOverItsSocket(t *testing.T) {
	a, err := NewPhoneApp(t.TempDir(), make([]byte, 32), NewPhone())
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "s")
	ctx := t.Context()
	go func() { _ = a.Run(ctx, sock) }()
	ask := func(req AppRequest) (r AppResponse) {
		t.Helper()
		var c net.Conn
		for range 100 {
			if c, err = net.Dial("unix", sock); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = json.NewEncoder(c).Encode(req)
		if err := json.NewDecoder(c).Decode(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	id := ask(AppRequest{Request: Request{Cmd: "add", Name: "خانه", Token: phoneToken("5.6.7.8")}}).Status.Active
	s := ask(AppRequest{Request: Request{Cmd: "share", ID: id}})
	if !s.OK || !IsShare(s.Share) || s.Passcode == "" || s.Text != "" {
		t.Fatalf("%+v", s)
	}
	if r := ask(AppRequest{Request: Request{Cmd: "add", Token: s.Share}, Code: "AAAA-AAAA-AAAA"}); r.OK || r.Code == "" {
		t.Errorf("a wrong code was accepted: %+v", r)
	}
	ask(AppRequest{Request: Request{Cmd: "remove", ID: id}})
	r := ask(AppRequest{Request: Request{Cmd: "add", Token: s.Share}, Code: s.Passcode})
	if !r.OK || len(r.Status.Servers) != 1 || r.Status.Servers[0].Name != "خانه" {
		t.Errorf("%+v", r)
	}
}

// While the kill switch holds the TUN it outlives the engine, and a new TUN replaces it.
func TestPhoneHoldsTheTunnel(t *testing.T) {
	p := NewPhone()
	open := func() (ours int) {
		t.Helper()
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			if c := p.Next(); c.TUN == nil || c.TUN.AppsMode != "except" {
				t.Errorf("%+v", c)
			}
			p.Answer(fds[1])
		}()
		if _, err := p.OpenTUN(Settings{AppsMode: "except", Apps: []string{"a"}}); err != nil {
			t.Fatal(err)
		}
		return fds[0]
	}
	alive := func(fd int) bool { // whether anybody still holds the other end
		n, err := unix.Write(fd, []byte{1})
		return n == 1 && err == nil
	}
	lock := phoneLock{p}
	first := open()
	defer unix.Close(first)
	if err := lock.Close(lockState{ServerID: "x"}); err != nil {
		t.Fatal(err)
	}
	p.tun.closeAfter(func() {})
	if !alive(first) {
		t.Fatal("the network opened when the engine ended")
	}
	second := open()
	defer unix.Close(second)
	if alive(first) {
		t.Error("the old TUN was kept")
	}
	p.tun.closeAfter(func() {})
	if st, on := lock.State(); !on || st.ServerID != "x" || !alive(second) {
		t.Error("the lock did not move to the new TUN")
	}
	_ = lock.Open()
	if _, on := lock.State(); on || alive(second) {
		t.Error("still locked")
	}
}
