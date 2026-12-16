package users

import (
	"encoding/hex"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

const master = "00112233445566778899aabbccddeeff"

func newUser(name, key string) config.User { return config.User{Name: name, Key: key} }

func TestKeysAndOwner(t *testing.T) {
	m := New(master, []config.User{newUser("ali", "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1")}, "")
	if k := m.Keys(); len(k) != 2 || k[0] != master {
		t.Fatalf("keys %v", k)
	}
	if s := m.Open(master, "1.1.1.1", nil); s == nil || !s.Owner() || s.Allow() != OK {
		t.Fatal("the owner must always get in")
	}
	if s := m.Open("ffffffffffffffffffffffffffffffff", "1.1.1.1", nil); s != nil {
		t.Fatal("an unknown key opened a session")
	}
	s := m.Open("a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "1.1.1.1", nil)
	if s == nil || s.Owner() || s.User() != "ali" || s.Allow() != OK {
		t.Fatalf("ali: %+v", s)
	}
}

func TestLimits(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	m := New(master, []config.User{
		{Name: "off", Key: "11111111111111111111111111111111", Disabled: true},
		{Name: "old", Key: "22222222222222222222222222222222", Expires: past},
		{Name: "small", Key: "33333333333333333333333333333333", QuotaBytes: 10},
	}, "")
	if st := m.Open("11111111111111111111111111111111", "a", nil).Allow(); st != Disabled {
		t.Errorf("disabled: %s", st)
	}
	if st := m.Open("22222222222222222222222222222222", "a", nil).Allow(); st != Expired {
		t.Errorf("expired: %s", st)
	}
	s := m.Open("33333333333333333333333333333333", "a", nil)
	if st := s.Allow(); st != OK {
		t.Fatalf("under quota: %s", st)
	}
	c := s.Conn(&fakeConn{})
	_, _ = c.Write(make([]byte, 6))
	_, _ = c.Read(make([]byte, 6))
	if st := s.Allow(); st != Quota {
		t.Errorf("12 of 10 bytes used: %s", st)
	}
	if a := s.Account(); a.State != Quota || a.Used != 12 || a.QuotaBytes != 10 || a.User != "small" {
		t.Errorf("account %+v", a)
	}
}

// Going over the limit closes the user's pipes once; the pipes that come back (and
// are told why) stay open.
func TestEnforceClosesOnce(t *testing.T) {
	m := New(master, []config.User{{Name: "small", Key: "33333333333333333333333333333333", QuotaBytes: 4}}, "")
	var closed atomic.Int32
	s := m.Open("33333333333333333333333333333333", "a", func() { closed.Add(1) })
	_, _ = s.Conn(&fakeConn{}).Write(make([]byte, 8))
	m.Enforce()
	if closed.Load() != 1 {
		t.Fatalf("closed %d times", closed.Load())
	}
	s.Close()
	again := m.Open("33333333333333333333333333333333", "a", func() { closed.Add(1) })
	m.Enforce()
	m.Enforce()
	if closed.Load() != 1 {
		t.Fatal("a refused pipe was closed again: the app would redial forever")
	}
	if again.Allow() != Quota {
		t.Fatal("the new pipe is not told about the quota")
	}
}

func TestDevices(t *testing.T) {
	const k = "44444444444444444444444444444444"
	m := New(master, []config.User{{Name: "two", Key: k, MaxDevices: 2}}, "")
	a1 := m.Open(k, "10.0.1.1", nil)
	a2 := m.Open(k, "10.0.1.77", nil) // the same phone, another address of its carrier's pool
	b := m.Open(k, "10.0.2.1", nil)
	c := m.Open(k, "10.0.3.1", nil)
	for i, s := range []*Session{a1, a2, b} {
		if st := s.Allow(); st != OK {
			t.Fatalf("pipe %d: %s", i, st)
		}
	}
	if st := c.Allow(); st != Devices {
		t.Fatalf("a third device got in: %s", st)
	}
	// The second device leaves (its pipes close): the third gets in.
	b.Close()
	if st := c.Allow(); st != OK {
		t.Fatalf("after a device left: %s", st)
	}
	// A device that went quiet (no ping for longer than the window) frees its slot.
	d := m.Open(k, "10.0.4.1", nil)
	if d.Allow() != Devices {
		t.Fatal("a fourth device while two are active")
	}
	a1.active.Store(time.Now().Add(-2 * activeWindow).UnixNano())
	a2.active.Store(time.Now().Add(-2 * activeWindow).UnixNano())
	if st := d.Allow(); st != OK {
		t.Fatalf("after the first device went quiet: %s", st)
	}
	// Asking about the account does not take a slot.
	e := m.Open(k, "2001:db8:5::1", nil)
	if e.Account().State != Devices || e.admitted.Load() {
		t.Fatal("the account question took a device slot")
	}
	if deviceOf("2001:db8:5::1") != deviceOf("2001:db8:5::9:1") || deviceOf("2001:db8:5::1") == deviceOf("2001:db8:6::1") {
		t.Fatal("IPv6 devices are not counted by /64")
	}
}

// Apps that name their device are counted by that name, not by address: two phones
// behind one address are two devices, one phone on two networks is one.
func TestNamedDevices(t *testing.T) {
	const k = "66666666666666666666666666666666"
	m := New(master, []config.User{{Name: "one", Key: k, MaxDevices: 1}}, "")
	phoneA := m.Open(k, "10.0.1.1", nil)
	phoneA.SetDevice([]byte("phone-a"))
	if st := phoneA.Allow(); st != OK {
		t.Fatal(st)
	}
	phoneB := m.Open(k, "10.0.1.1", nil) // the same address: a relay, or a home router
	phoneB.SetDevice([]byte("phone-b"))
	if st := phoneB.Allow(); st != Devices {
		t.Fatalf("a second device behind the same address got in: %s", st)
	}
	phoneAOnData := m.Open(k, "10.9.9.9", nil)
	phoneAOnData.SetDevice([]byte("phone-a"))
	if st := phoneAOnData.Allow(); st != OK {
		t.Fatalf("one device on two networks was counted twice: %s", st)
	}
	// The name is said once, before the pipe is used.
	phoneAOnData.SetDevice([]byte("phone-c"))
	if phoneAOnData.device != "id:"+hex.EncodeToString([]byte("phone-a")) {
		t.Fatal("a pipe changed its device")
	}
	if u := m.UsageOf("one"); u.Online != 1 {
		t.Fatalf("online devices: %d", u.Online)
	}
}

func TestUpdateRemovesAndResets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage.json")
	const k = "55555555555555555555555555555555"
	m := New(master, []config.User{{Name: "eve", Key: k}}, path)
	var closed atomic.Int32
	s := m.Open(k, "a", func() { closed.Add(1) })
	_, _ = s.Conn(&fakeConn{}).Write(make([]byte, 100))
	m.Save()

	// The usage survives a restart.
	m2 := New(master, []config.User{{Name: "eve", Key: k}}, path)
	if u := m2.UsageOf("eve"); u.Down != 100 {
		t.Fatalf("usage after a restart: %+v", u)
	}
	// A reset asked through the users file sets it to zero once.
	reset := time.Now()
	m2.Update([]config.User{{Name: "eve", Key: k, UsageReset: reset}})
	if u := m2.UsageOf("eve"); u.Down != 0 {
		t.Fatalf("after the reset: %+v", u)
	}
	s2 := m2.Open(k, "a", nil)
	_, _ = s2.Conn(&fakeConn{}).Write(make([]byte, 7))
	m2.Update([]config.User{{Name: "eve", Key: k, UsageReset: reset}})
	if u := m2.UsageOf("eve"); u.Down != 7 {
		t.Fatalf("the same reset applied twice: %+v", u)
	}

	// Removing the user closes their pipes and forgets the key.
	m.Update(nil)
	if closed.Load() != 1 {
		t.Fatal("the removed user's pipe stayed open")
	}
	if len(m.Keys()) != 1 || m.Open(k, "a", nil) != nil {
		t.Fatal("the removed key still opens the server")
	}
}

type fakeConn struct{ net.Conn }

func (*fakeConn) Read(p []byte) (int, error)  { return len(p), nil }
func (*fakeConn) Write(p []byte) (int, error) { return len(p), nil }
