package mimic

import (
	"bufio"
	"net"
	"testing"
	"time"
)

// fromAddr presents a connection as coming from addr.
type fromAddr struct {
	net.Conn
	addr net.Addr
}

func (f fromAddr) RemoteAddr() net.Addr { return f.addr }

func tcpAddr(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000} }

// TestSSHPenaltyLikeSSHD: sshd's default weights: 15 banner grabs (1 s each)
// or 3 login attempts (5 s each) get a source refused; the score decays; a
// trusted source (a hub) is never refused.
func TestSSHPenaltyLikeSSHD(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	p := NewSSHPenalty(func(key string) bool { return key == "198.51.100.9" })
	p.now = func() time.Time { return now }
	grabber, guesser, hub := tcpAddr("203.0.113.1"), tcpAddr("203.0.113.2"), tcpAddr("198.51.100.9")
	for i := 0; i < 14; i++ {
		p.Record(grabber, 100, time.Second)
	}
	if p.Refused(grabber) {
		t.Fatal("refused below sshd's 15 s minimum")
	}
	p.Record(grabber, 100, time.Second)
	if !p.Refused(grabber) {
		t.Fatal("15 banner grabs not penalized")
	}
	for i := 0; i < 3; i++ {
		p.Record(guesser, 20000, 10*time.Second)
	}
	if !p.Refused(guesser) {
		t.Fatal("3 login attempts not penalized")
	}
	for i := 0; i < 50; i++ {
		p.Record(hub, 100, time.Second)
	}
	if p.Refused(hub) {
		t.Fatal("a trusted source was penalized")
	}
	now = now.Add(16 * time.Second)
	if p.Refused(grabber) || p.Refused(guesser) {
		t.Fatal("penalty did not end")
	}
	p.Record(grabber, 100, time.Second) // the score has decayed: one more grab is not enough
	if p.Refused(grabber) {
		t.Fatal("the score did not decay")
	}
}

// TestPenalizedSourceGetsSSHDRefusal: the mimic answers a penalized source as
// sshd does, before any banner.
func TestPenalizedSourceGetsSSHDRefusal(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	pen := NewSSHPenalty(nil)
	start := time.Now()
	pen.now = func() time.Time { return start } // 15 grabs at once
	for i := 0; i < 15; i++ {
		pen.Record(tcpAddr("192.0.2.7"), 0, time.Second)
	}
	m := &SSHMimic{Token: "0123456789abcdef0123456789abcdef", DecoyAddr: "127.0.0.1:1",
		Banner: func() string { return defaultSSHBanner }, Penalty: pen}
	go func() {
		if c, err := ln.Accept(); err == nil {
			_, _, _ = m.Accept(fromAddr{Conn: c, addr: tcpAddr("192.0.2.7")})
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || line != sshPenaltyRefusal {
		t.Fatalf("got %q, %v; want sshd's refusal", line, err)
	}
}

// TestSSHPenaltySkipsForwarderAndAdmins: loopback (a local forwarder shared by
// every peer, the hub included) is never scored, nor is a long session.
func TestSSHPenaltySkipsForwarderAndAdmins(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	p := NewSSHPenalty(nil)
	p.now = func() time.Time { return now }
	fwd, admin := tcpAddr("127.0.0.1"), tcpAddr("203.0.113.3")
	for i := 0; i < 50; i++ {
		p.Record(fwd, 100, time.Second)
		p.Record(admin, 50000, 10*time.Minute)
	}
	if p.Refused(fwd) {
		t.Fatal("a loopback forwarder was penalized")
	}
	if p.Refused(admin) {
		t.Fatal("long sessions were scored as failed logins")
	}
}
