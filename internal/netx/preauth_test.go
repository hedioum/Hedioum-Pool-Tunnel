package netx

import (
	"net"
	"testing"
	"time"
)

type fakeConn struct {
	net.Conn
	closed bool
}

func (c *fakeConn) Close() error { c.closed = true; return nil }

func newTestPreAuth(max int) (*PreAuth, *time.Time) {
	now := time.Unix(1_000_000, 0)
	p := NewPreAuth(max, nil)
	p.now = func() time.Time { return now }
	p.trusted.now = p.now
	return p, &now
}

func TestSourceKey(t *testing.T) {
	cases := map[string]string{
		"192.0.2.7":            "192.0.2.7",
		"::ffff:192.0.2.7":     "192.0.2.7",
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"2001:db8:1:2::ffff":   "2001:db8:1:2::/64",
		"":                     "",
	}
	for in, want := range cases {
		if got := SourceKey(in); got != want {
			t.Errorf("SourceKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// A full table never refuses: the heaviest source's oldest connection goes.
func TestPreAuthEvictsHeaviestOldest(t *testing.T) {
	p, now := newTestPreAuth(4)
	var flood []*fakeConn
	for i := 0; i < 3; i++ {
		c := &fakeConn{}
		flood = append(flood, c)
		p.Admit("10.0.0.1", c)
		*now = now.Add(time.Second)
	}
	other := &fakeConn{}
	p.Admit("10.0.0.2", other)
	*now = now.Add(10 * time.Second)

	hub := &fakeConn{}
	release := p.Admit("10.0.0.9", hub)
	if !flood[0].closed || flood[1].closed || other.closed || hub.closed {
		t.Fatalf("wrong victim: flood=%v/%v other=%v hub=%v", flood[0].closed, flood[1].closed, other.closed, hub.closed)
	}
	if p.InUse() != 4 {
		t.Fatalf("in use %d, want 4", p.InUse())
	}
	release()
	release() // idempotent
	if p.InUse() != 3 {
		t.Fatalf("in use %d after release, want 3", p.InUse())
	}
}

// A burst of young connections (a hub opening its pool) is admitted over the
// budget, up to the hard ceiling; none of them is killed mid-handshake.
func TestPreAuthBurstNotEvicted(t *testing.T) {
	p, now := newTestPreAuth(8) // hard ceiling 10
	var cs []*fakeConn
	for i := 0; i < 10; i++ {
		c := &fakeConn{}
		cs = append(cs, c)
		p.Admit("10.0.0.1", c)
		*now = now.Add(10 * time.Millisecond)
	}
	for i, c := range cs {
		if c.closed {
			t.Fatalf("young connection %d evicted below the hard ceiling", i)
		}
	}
	// Past the ceiling the oldest goes even if young, so memory stays bounded.
	p.Admit("10.0.0.1", &fakeConn{})
	if !cs[0].closed || p.InUse() != 10 {
		t.Fatalf("ceiling not enforced: oldest closed=%v in use=%d", cs[0].closed, p.InUse())
	}
}

// A source that authenticated recently is evicted after the others.
func TestPreAuthTrustedEvictedLast(t *testing.T) {
	p, now := newTestPreAuth(3)
	hub := &fakeConn{}
	p.Admit("10.0.0.9", hub)
	p.Admit("10.0.0.9", &fakeConn{})
	p.trusted.Add("10.0.0.9")
	scan := &fakeConn{}
	p.Admit("10.0.0.1", scan)
	*now = now.Add(10 * time.Second)
	p.Admit("10.0.0.2", &fakeConn{})
	if hub.closed || !scan.closed {
		t.Fatalf("trusted source evicted first: hub=%v scan=%v", hub.closed, scan.closed)
	}
	*now = now.Add(2 * time.Hour) // trust expires
	if p.trusted.Has("10.0.0.9") {
		t.Fatal("trust did not expire")
	}
}

// End to end: a flood that holds the whole budget cannot keep a new source out.
func TestPreAuthFloodCannotLockOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	p := NewPreAuth(16, nil)
	p.minAge = 0
	go AcceptLoop(ln, "t", func(c net.Conn) {
		release := p.Admit(SourceKey(c.RemoteAddr().(*net.TCPAddr).IP.String()), c)
		go func() {
			defer release()
			defer c.Close()
			_, _ = c.Write([]byte("hi"))
			buf := make([]byte, 1)
			_, _ = c.Read(buf) // hold until the peer closes or is evicted
		}()
	})
	var held []net.Conn
	for i := 0; i < 40; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
		_, _ = c.Read(make([]byte, 2))
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2)
	if _, err := c.Read(buf); err != nil || string(buf) != "hi" {
		t.Fatalf("new connection not served: %q %v", buf, err)
	}
	if n := p.InUse(); n > 20 {
		t.Fatalf("held %d, budget 16 (+ceiling)", n)
	}
}

// TestCeilingOneSourceFloodPaysItself: at the ceiling, with every connection
// young (a fast flood), a source holding many connections loses its own; a
// cold hub's burst and a trusted hub's connections stay.
func TestCeilingOneSourceFloodPaysItself(t *testing.T) {
	p, now := newTestPreAuth(200) // hard ceiling 250
	p.trusted.Add("10.0.0.8")
	var hub []*fakeConn
	for i := 0; i < 17; i++ { // a cold hub opens its pool
		c := &fakeConn{}
		hub = append(hub, c)
		p.Admit("10.0.0.9", c)
	}
	trustedHub := &fakeConn{}
	p.Admit("10.0.0.8", trustedHub)
	for i := 0; i < 2000; i++ { // one address floods, all young
		*now = now.Add(time.Millisecond)
		p.Admit("203.0.113.5", &fakeConn{})
	}
	for i, c := range hub {
		if c.closed {
			t.Fatalf("the cold hub's connection %d was evicted by a one-source flood", i)
		}
	}
	if trustedHub.closed {
		t.Fatal("the trusted hub's connection was evicted by a one-source flood")
	}
}

// TestCeilingManySourceFloodAgesOut: a flood from many addresses (one
// connection each) loses its oldest connections first, not a cold hub's
// fresh burst.
func TestCeilingManySourceFloodAgesOut(t *testing.T) {
	p, now := newTestPreAuth(200) // hard ceiling 250
	for i := 0; i < 250; i++ {
		*now = now.Add(time.Millisecond)
		p.Admit(SourceKey(net.IPv4(198, 51, byte(i/250), byte(i%250)).String()), &fakeConn{})
	}
	var hub []*fakeConn
	for i := 0; i < 17; i++ {
		*now = now.Add(time.Millisecond)
		c := &fakeConn{}
		hub = append(hub, c)
		p.Admit("10.0.0.9", c)
	}
	for i := 0; i < 200; i++ { // the flood goes on, still young
		*now = now.Add(time.Millisecond)
		p.Admit(SourceKey(net.IPv4(198, 52, byte(i/250), byte(i%250)).String()), &fakeConn{})
	}
	for i, c := range hub {
		if c.closed {
			t.Fatalf("the cold hub's connection %d was evicted before older flood connections", i)
		}
	}
}
