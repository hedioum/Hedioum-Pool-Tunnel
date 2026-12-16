package client

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// tunnelResolvers are asked through the tunnel, over TCP.
var tunnelResolvers = []string{"1.1.1.1:53", "8.8.8.8:53"}

const (
	dnsTimeout    = 5 * time.Second
	dnsCacheMax   = 4096
	dnsCacheLimit = 5 * time.Minute
)

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Resolver answers every DNS query the system makes while the tunnel is up. Names go
// through the tunnel, except the ones Rules keeps direct. AAAA answers are always
// empty: the tunnel carries IPv4 only, and an IPv6 answer would stall applications.
type Resolver struct {
	rules  *Rules
	tunnel dialFunc // TCP to a resolver, through the tunnel
	direct dialFunc // UDP to a resolver, outside the tunnel

	mu        sync.Mutex
	localDNS  []string // the network's own resolvers, "ip:53"
	cache     map[string]cachedAnswer
	nowForTTL func() time.Time
}

type cachedAnswer struct {
	msg     []byte
	expires time.Time
}

// NewResolver builds a Resolver.
func NewResolver(rules *Rules, tunnel, direct dialFunc) *Resolver {
	return &Resolver{rules: rules, tunnel: tunnel, direct: direct, cache: map[string]cachedAnswer{}, nowForTTL: time.Now}
}

// SetLocalDNS replaces the network's own resolvers and forgets cached answers.
func (r *Resolver) SetLocalDNS(servers []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.localDNS = nil
	for _, s := range servers {
		if a, err := netip.ParseAddr(s); err == nil && a.Is4() {
			r.localDNS = append(r.localDNS, net.JoinHostPort(s, "53"))
		}
	}
	r.cache = map[string]cachedAnswer{}
}

// Resolve answers one wire-format query. It always returns a reply for a query it can
// parse (SERVFAIL when every resolver failed).
func (r *Resolver) Resolve(ctx context.Context, query []byte) ([]byte, error) {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil {
		return nil, err
	}
	q, err := p.Question()
	if err != nil {
		return nil, err
	}
	if h.Response {
		return nil, errors.New("not a query")
	}
	if q.Type == dnsmessage.TypeAAAA {
		return reply(h, q, dnsmessage.RCodeSuccess)
	}

	name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	key := q.Type.String() + "/" + q.Class.String() + "/" + name
	if m := r.cached(key, h.ID); m != nil {
		return m, nil
	}

	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	msg, err := r.lookup(ctx, name, query)
	if err != nil {
		return reply(h, q, dnsmessage.RCodeServerFailure)
	}
	r.store(key, msg)
	return msg, nil
}

func (r *Resolver) lookup(ctx context.Context, name string, query []byte) ([]byte, error) {
	if r.rules.directDomain(name) {
		msg, err := r.askLocal(ctx, query)
		if err == nil {
			addrs, _ := answers(msg)
			r.rules.learn(addrs)
		}
		return msg, err
	}
	if r.rules.iranDomain(name) {
		// Trust the local answer only when it points into Iran. Anything else is a
		// foreign-hosted site or a censor's forged answer, and belongs in the tunnel.
		if msg, err := r.askLocal(ctx, query); err == nil {
			if addrs, _ := answers(msg); len(addrs) > 0 && r.allIran(addrs) {
				return msg, nil
			}
		}
	}
	return r.askTunnel(ctx, query)
}

func (r *Resolver) allIran(addrs []netip.Addr) bool {
	for _, a := range addrs {
		if !r.rules.iran.Contains(a) {
			return false
		}
	}
	return true
}

func (r *Resolver) askTunnel(ctx context.Context, query []byte) ([]byte, error) {
	err := errors.New("no resolver")
	for i, srv := range tunnelResolvers {
		// Leave the second resolver a share of the deadline.
		c, cancel := context.WithTimeout(ctx, dnsTimeout*time.Duration(i+1)/2)
		var msg []byte
		msg, err = exchange(c, r.tunnel, "tcp", srv, query)
		cancel()
		if err == nil {
			return msg, nil
		}
	}
	return nil, err
}

func (r *Resolver) askLocal(ctx context.Context, query []byte) ([]byte, error) {
	r.mu.Lock()
	servers := r.localDNS
	r.mu.Unlock()
	err := errors.New("no local resolver")
	for _, srv := range servers {
		c, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		var msg []byte
		msg, err = exchange(c, r.direct, "udp", srv, query)
		cancel()
		if err == nil {
			return msg, nil
		}
	}
	return nil, err
}

func exchange(ctx context.Context, dial dialFunc, network, srv string, query []byte) ([]byte, error) {
	c, err := dial(ctx, network, srv)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if d, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(d)
	}
	var msg []byte
	if network == "udp" {
		if _, err := c.Write(query); err != nil {
			return nil, err
		}
		buf := make([]byte, 4096)
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		msg = buf[:n]
	} else {
		if err := writeFramed(c, query); err != nil {
			return nil, err
		}
		if msg, err = readFramed(c); err != nil {
			return nil, err
		}
	}
	if len(msg) < 12 || msg[0] != query[0] || msg[1] != query[1] || msg[2]&0x80 == 0 {
		return nil, errors.New("mismatched DNS reply")
	}
	return msg, nil
}

func writeFramed(w io.Writer, msg []byte) error {
	_, err := w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...))
	return err
}

func readFramed(r io.Reader) ([]byte, error) {
	var l [2]byte
	if _, err := io.ReadFull(r, l[:]); err != nil {
		return nil, err
	}
	msg := make([]byte, binary.BigEndian.Uint16(l[:]))
	_, err := io.ReadFull(r, msg)
	return msg, err
}

// reply builds an answerless response to q.
func reply(h dnsmessage.Header, q dnsmessage.Question, code dnsmessage.RCode) ([]byte, error) {
	return (&dnsmessage.Message{
		Header: dnsmessage.Header{ID: h.ID, Response: true, OpCode: h.OpCode,
			RecursionDesired: h.RecursionDesired, RecursionAvailable: true, RCode: code},
		Questions: []dnsmessage.Question{q},
	}).Pack()
}

// answers returns the A records of msg and the lowest TTL among all answers.
func answers(msg []byte) (addrs []netip.Addr, ttl time.Duration) {
	var p dnsmessage.Parser
	if _, err := p.Start(msg); err != nil {
		return nil, 0
	}
	if p.SkipAllQuestions() != nil {
		return nil, 0
	}
	first := true
	for {
		h, err := p.AnswerHeader()
		if err != nil {
			return addrs, ttl
		}
		if t := time.Duration(h.TTL) * time.Second; first || t < ttl {
			ttl, first = t, false
		}
		if h.Type != dnsmessage.TypeA {
			if p.SkipAnswer() != nil {
				return addrs, ttl
			}
			continue
		}
		a, err := p.AResource()
		if err != nil {
			return addrs, ttl
		}
		addrs = append(addrs, netip.AddrFrom4(a.A))
	}
}

func (r *Resolver) cached(key string, id uint16) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cache[key]
	if !ok || r.nowForTTL().After(c.expires) {
		return nil
	}
	m := append([]byte(nil), c.msg...)
	binary.BigEndian.PutUint16(m, id)
	return m
}

func (r *Resolver) store(key string, msg []byte) {
	if msg[3]&0x0f != 0 || msg[2]&0x02 != 0 { // errors and truncated replies
		return
	}
	_, ttl := answers(msg)
	if ttl <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cache) >= dnsCacheMax {
		r.cache = map[string]cachedAnswer{}
	}
	r.cache[key] = cachedAnswer{append([]byte(nil), msg...), r.nowForTTL().Add(min(ttl, dnsCacheLimit))}
}

// ServeStream answers length-prefixed queries on c until it closes (DNS over TCP).
func (r *Resolver) ServeStream(c net.Conn) {
	defer c.Close()
	for {
		_ = c.SetDeadline(time.Now().Add(30 * time.Second))
		q, err := readFramed(c)
		if err != nil {
			return
		}
		m, err := r.Resolve(context.Background(), q)
		if err != nil || writeFramed(c, m) != nil {
			return
		}
	}
}

// dnsPacketConn is the "remote" side of one intercepted UDP DNS flow.
type dnsPacketConn struct {
	r      *Resolver
	from   net.Addr
	out    chan []byte
	closed chan struct{}
	once   sync.Once

	mu       sync.Mutex
	deadline time.Time
}

func (r *Resolver) packetConn(from net.Addr) net.PacketConn {
	return &dnsPacketConn{r: r, from: from, out: make(chan []byte, 16), closed: make(chan struct{})}
}

func (c *dnsPacketConn) WriteTo(b []byte, _ net.Addr) (int, error) {
	q := append([]byte(nil), b...)
	go func() {
		m, err := c.r.Resolve(context.Background(), q)
		if err != nil {
			return
		}
		select {
		case c.out <- m:
		case <-c.closed:
		}
	}()
	return len(b), nil
}

func (c *dnsPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	c.mu.Lock()
	d := c.deadline
	c.mu.Unlock()
	var timeout <-chan time.Time
	if !d.IsZero() {
		t := time.NewTimer(time.Until(d))
		defer t.Stop()
		timeout = t.C
	}
	select {
	case m := <-c.out:
		return copy(b, m), c.from, nil
	case <-c.closed:
		return 0, nil, io.EOF
	case <-timeout:
		return 0, nil, errTimeout{}
	}
}

func (c *dnsPacketConn) Close() error                  { c.once.Do(func() { close(c.closed) }); return nil }
func (c *dnsPacketConn) LocalAddr() net.Addr           { return &net.UDPAddr{} }
func (c *dnsPacketConn) SetDeadline(t time.Time) error { return c.SetReadDeadline(t) }
func (c *dnsPacketConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}
func (c *dnsPacketConn) SetWriteDeadline(time.Time) error { return nil }

type errTimeout struct{}

func (errTimeout) Error() string   { return "i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }
