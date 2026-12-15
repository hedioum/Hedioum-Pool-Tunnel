package egress

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// fakeSocks is a minimal no-auth SOCKS5 server. CONNECT echoes the stream; UDP
// ASSOCIATE answers each datagram according to udpMode. It records every destination
// it is asked for.
type fakeSocks struct {
	ln     net.Listener
	dest   chan string // CONNECT destinations and UDP datagram destinations
	refuse byte        // non-zero: reply code for every request
	// udpMode: "" echoes with the target as source; "wrongsrc", "rsv", "frag" first
	// send a bad reply ("evil") and then the good one.
	udpMode    string
	relayAt    net.IP        // BND.ADDR to report for UDP (default 127.0.0.1)
	delay      time.Duration // before answering a UDP ASSOCIATE
	associates atomic.Int32
}

func startFakeSocks(t *testing.T, setup func(*fakeSocks)) *fakeSocks {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSocks{ln: ln, dest: make(chan string, 64)}
	if setup != nil {
		setup(f)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

// readSocksAddr reads ATYP ADDR PORT.
func readSocksAddr(r io.Reader) (string, error) {
	var a [1]byte
	if _, err := io.ReadFull(r, a[:]); err != nil {
		return "", err
	}
	var host string
	switch a[0] {
	case socksAtypIPv4, socksAtypIPv6:
		b := make([]byte, 4)
		if a[0] == socksAtypIPv6 {
			b = make([]byte, 16)
		}
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		host = net.IP(b).String()
	case socksAtypName:
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return "", err
		}
		b := make([]byte, l[0])
		if _, err := io.ReadFull(r, b); err != nil {
			return "", err
		}
		host = string(b)
	default:
		return "", errors.New("bad atyp")
	}
	var p [2]byte
	if _, err := io.ReadFull(r, p[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(p[:])))), nil
}

func (f *fakeSocks) serve(c net.Conn) {
	defer c.Close()
	var g [3]byte
	if _, err := io.ReadFull(c, g[:]); err != nil {
		return
	}
	_, _ = c.Write([]byte{5, 0})
	var h [3]byte // VER CMD RSV
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return
	}
	addr, err := readSocksAddr(c)
	if err != nil {
		return
	}
	if f.refuse != 0 {
		_, _ = c.Write([]byte{5, f.refuse, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	switch h[1] {
	case socksCmdConn:
		f.dest <- addr
		_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		_, _ = io.Copy(c, c)
	case socksCmdUDP:
		f.associates.Add(1)
		u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return
		}
		defer u.Close()
		time.Sleep(f.delay)
		at := net.IPv4(127, 0, 0, 1).To4()
		if f.relayAt != nil {
			at = f.relayAt.To4()
		}
		port := u.LocalAddr().(*net.UDPAddr).Port
		_, _ = c.Write(append(append([]byte{5, 0, 0, 1}, at...), byte(port>>8), byte(port)))
		go f.relayUDP(u)
		_, _ = io.Copy(io.Discard, c) // the association lives while the control connection does
	}
}

func (f *fakeSocks) relayUDP(u *net.UDPConn) {
	buf := make([]byte, 2048)
	for {
		n, from, err := u.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 4 || buf[0] != 0 || buf[1] != 0 || buf[2] != 0 {
			continue
		}
		hdrStart := 3
		r := strings.NewReader(string(buf[hdrStart:n]))
		dst, err := readSocksAddr(r)
		if err != nil {
			continue
		}
		hdrLen := n - hdrStart - r.Len()
		hdr := append([]byte(nil), buf[hdrStart:hdrStart+hdrLen]...) // ATYP ADDR PORT of the target
		payload := append([]byte(nil), buf[hdrStart+hdrLen:n]...)
		f.dest <- dst
		reply := func(rsv0, frag byte, h []byte, p []byte) {
			_, _ = u.WriteToUDP(append(append([]byte{rsv0, 0, frag}, h...), p...), from)
		}
		switch f.udpMode {
		case "wrongsrc":
			bad := append([]byte(nil), hdr...)
			bad[len(bad)-1]++ // same address, another port
			reply(0, 0, bad, []byte("evil"))
		case "rsv":
			reply(1, 0, hdr, []byte("evil"))
		case "frag":
			reply(0, 1, hdr, []byte("evil"))
		}
		reply(0, 0, hdr, payload)
	}
}

func withUpstream(t *testing.T, addr string, names bool) {
	t.Helper()
	old, oldNames := egressUpstream, egressUpstreamNames
	egressUpstream, egressUpstreamNames = addr, names
	t.Cleanup(func() { egressUpstream, egressUpstreamNames = old, oldNames })
}

func withEgressMode(t *testing.T, mode string) {
	t.Helper()
	old := egressMode
	egressMode = mode
	t.Cleanup(func() { egressMode = old })
}

// stubTCPNames makes "example.test" resolve to a public address without DNS.
func stubTCPNames(t *testing.T) {
	t.Helper()
	orig := vetTCPHost
	vetTCPHost = func(host string) (net.IP, bool, error) {
		if host == "example.test" {
			return net.IPv4(93, 184, 216, 34).To4(), true, nil
		}
		return orig(host)
	}
	t.Cleanup(func() { vetTCPHost = orig })
}

func nextDest(t *testing.T, f *fakeSocks) string {
	t.Helper()
	select {
	case d := <-f.dest:
		return d
	case <-time.After(3 * time.Second):
		t.Fatal("the proxy was not asked")
		return ""
	}
}

func echoCheck(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write([]byte("ping"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("stream through the proxy broken: %q %v", buf, err)
	}
}

func TestUpstreamTCPGoesThroughProxy(t *testing.T) {
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), false)
	c, err := safeDialTarget("93.184.216.34:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := nextDest(t, f); got != "93.184.216.34:443" {
		t.Fatalf("proxy asked for %q", got)
	}
	echoCheck(t, c)
}

// By default the proxy gets the address the SSRF gate vetted, never the name (a
// second resolution by the proxy could land on an internal address). Names only with
// the opt-in.
func TestUpstreamTCPSendsVettedIPUnlessNamesOptIn(t *testing.T) {
	stubTCPNames(t)
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), false)
	c, err := safeDialTarget("example.test:443")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got := nextDest(t, f); got != "93.184.216.34:443" {
		t.Fatalf("default: proxy asked for %q, want the vetted IP", got)
	}

	withUpstream(t, f.ln.Addr().String(), true)
	c, err = safeDialTarget("example.test:443")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got := nextDest(t, f); got != "example.test:443" {
		t.Fatalf("names opt-in: proxy asked for %q", got)
	}
	// The gate still runs first in names mode: a name it refuses never reaches the proxy.
	vetTCPHost = func(string) (net.IP, bool, error) { return nil, false, errBlockedTarget }
	if _, err := safeDialTarget("internal.test:80"); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("blocked name: %v", err)
	}
	select {
	case d := <-f.dest:
		t.Fatalf("a blocked name reached the proxy: %s", d)
	default:
	}
}

func TestUpstreamTCPIPv6(t *testing.T) {
	withEgressMode(t, egressDual)
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), false)
	c, err := safeDialTarget("[2606:4700:4700::1111]:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := nextDest(t, f); got != "[2606:4700:4700::1111]:443" {
		t.Fatalf("proxy asked for %q", got)
	}
	echoCheck(t, c)
}

func TestUpstreamPortRange(t *testing.T) {
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), false)
	for _, bad := range []string{"93.184.216.34:0", "93.184.216.34:65616", "93.184.216.34:-1", "93.184.216.34:http"} {
		if c, err := safeDialTarget(bad); err == nil {
			c.Close()
			t.Errorf("%s must be refused", bad)
		}
	}
	if _, err := socksAddr("93.184.216.34", 65616); err == nil {
		t.Error("socksAddr must refuse a port above 65535 (it would wrap to 80)")
	}
	select {
	case d := <-f.dest:
		t.Fatalf("an invalid port reached the proxy: %s", d)
	default:
	}
}

// An upstream is not a way around the SSRF gate, and a refusing or dead upstream must
// never fall back to a direct connection.
func TestUpstreamKeepsSSRFGateAndFailsClosed(t *testing.T) {
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), false)
	if _, err := safeDialTarget("169.254.169.254:80"); !errors.Is(err, errBlockedTarget) {
		t.Fatalf("a private target must be blocked, got %v", err)
	}
	refusing := startFakeSocks(t, func(f *fakeSocks) { f.refuse = 2 })
	withUpstream(t, refusing.ln.Addr().String(), false)
	if c, err := safeDialTarget("93.184.216.34:443"); err == nil || !strings.Contains(err.Error(), "refused (code 2)") {
		if c != nil {
			c.Close()
		}
		t.Fatalf("a refusing upstream must fail, got %v", err)
	}
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := dead.Addr().String()
	dead.Close()
	withUpstream(t, addr, false)
	if c, err := safeDialTarget("93.184.216.34:443"); err == nil {
		c.Close()
		t.Fatal("a dead upstream must fail, not dial directly")
	}
}

// startUDP runs a UDP association whose hub end is returned.
func startUDP(t *testing.T) net.Conn {
	t.Helper()
	hub, egress := net.Pipe()
	done := make(chan struct{})
	t.Cleanup(func() { hub.Close(); <-done })
	go func() { handleUDPStream(egress); close(done) }()
	return hub
}

func TestUpstreamUDPGoesThroughProxy(t *testing.T) {
	withEgressMode(t, egressDual)
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), false)
	hub := startUDP(t)
	for _, to := range []tunproto.Addr{
		{IP: net.IPv4(93, 184, 216, 34), Port: 53},
		{IP: net.ParseIP("2606:4700:4700::1111"), Port: 53},
		{IP: net.IPv4(1, 1, 1, 1), Port: 3478},
	} {
		from, got := udpRoundTrip(t, hub, to, "hello")
		if got != "hello" || from.HostPort() != to.HostPort() {
			t.Fatalf("reply %q from %s, want hello from %s", got, from.HostPort(), to.HostPort())
		}
		if d := nextDest(t, f); d != to.HostPort() {
			t.Fatalf("proxy was told %q, want %s", d, to.HostPort())
		}
	}
	if n := f.associates.Load(); n != 1 {
		t.Fatalf("one UDP association per stream, got %d", n)
	}
}

// A reply from an address the association never sent to, or with RSV or FRAG set, is
// dropped; the good reply that follows still arrives.
func TestUpstreamUDPDropsBadReplies(t *testing.T) {
	for _, mode := range []string{"wrongsrc", "rsv", "frag"} {
		t.Run(mode, func(t *testing.T) {
			f := startFakeSocks(t, func(f *fakeSocks) { f.udpMode = mode })
			withUpstream(t, f.ln.Addr().String(), false)
			hub := startUDP(t)
			to := tunproto.Addr{IP: net.IPv4(93, 184, 216, 34), Port: 53}
			from, got := udpRoundTrip(t, hub, to, "good")
			if got != "good" || from.HostPort() != to.HostPort() {
				t.Fatalf("got %q from %s, want only the good reply", got, from.HostPort())
			}
		})
	}
}

// UDP to a blocked target never reaches the proxy; with a refusing proxy nothing
// leaves directly (the local echo server would answer if it did).
func TestUpstreamUDPGateAndFailClosed(t *testing.T) {
	allowLoopback(t)
	e := echoServer(t, "direct")
	f := startFakeSocks(t, func(f *fakeSocks) { f.refuse = 1 })
	withUpstream(t, f.ln.Addr().String(), false)
	hub := startUDP(t)
	_ = tunproto.WriteDatagram(hub, tunproto.Addr{IP: net.IPv4(10, 0, 0, 1), Port: 53}, []byte("x"))
	_ = tunproto.WriteDatagram(hub, tunproto.Addr{IP: net.IPv4(127, 0, 0, 1), Port: uint16(e.LocalAddr().(*net.UDPAddr).Port)}, []byte("x"))
	_ = hub.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if addr, got, err := tunproto.ReadDatagram(hub); err == nil {
		t.Fatalf("got %q from %s: traffic left without the proxy", got, addr.HostPort())
	}
	select {
	case d := <-f.dest:
		t.Fatalf("proxy relayed %s", d)
	default:
	}
}

// Opening the association runs outside the association's lock: datagrams keep being
// read from the stream (queued) while a slow proxy answers.
func TestUpstreamUDPSlowProxyDoesNotBlock(t *testing.T) {
	f := startFakeSocks(t, func(f *fakeSocks) { f.delay = 600 * time.Millisecond })
	withUpstream(t, f.ln.Addr().String(), false)
	hub := startUDP(t)
	start := time.Now()
	for i := 0; i < 5; i++ {
		if err := tunproto.WriteDatagram(hub, tunproto.Addr{IP: net.IPv4(93, 184, 216, 34), Port: uint16(1000 + i)}, []byte("q")); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("the stream was blocked for %v while the proxy answered", d)
	}
	_ = hub.SetReadDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 5; i++ {
		if _, got, err := tunproto.ReadDatagram(hub); err != nil || string(got) != "q" {
			t.Fatalf("queued datagram %d: %q %v", i, got, err)
		}
	}
	if n := f.associates.Load(); n != 1 {
		t.Fatalf("one association expected, got %d", n)
	}
}

// The proxy cannot move the UDP relay to another host.
func TestUpstreamRelayMustBeTheProxy(t *testing.T) {
	f := startFakeSocks(t, func(f *fakeSocks) { f.relayAt = net.IPv4(10, 1, 2, 3) })
	if _, err := socksAssociate(f.ln.Addr().String()); err == nil || !strings.Contains(err.Error(), "not on the proxy's own address") {
		t.Fatalf("relay on another host: %v", err)
	}
	ok := startFakeSocks(t, func(f *fakeSocks) { f.relayAt = net.IPv4zero })
	r, err := socksAssociate(ok.ln.Addr().String())
	if err != nil {
		t.Fatalf("unspecified relay = the proxy's host: %v", err)
	}
	r.Close()
}

func TestParseSocksDatagram(t *testing.T) {
	good := []byte{0, 0, 0, 1, 93, 184, 216, 34, 0, 53, 'h', 'i'}
	src, data, err := parseSocksDatagram(good)
	if err != nil || src != netip.MustParseAddrPort("93.184.216.34:53") || string(data) != "hi" {
		t.Fatalf("%v %q %v", src, data, err)
	}
	v6 := append([]byte{0, 0, 0, 4}, net.ParseIP("2606:4700:4700::1111")...)
	v6 = append(v6, 0, 53, 'x')
	if src, _, err := parseSocksDatagram(v6); err != nil || src.Addr().String() != "2606:4700:4700::1111" {
		t.Fatalf("v6: %v %v", src, err)
	}
	for _, bad := range [][]byte{
		{0, 0, 0},
		{1, 0, 0, 1, 93, 184, 216, 34, 0, 53},      // RSV
		{0, 0, 1, 1, 93, 184, 216, 34, 0, 53},      // FRAG
		{0, 0, 0, 3, 3, 'a', '.', 'b', 0, 53, 'x'}, // a name cannot match a peer
		{0, 0, 0, 1, 93, 184, 216},                 // short
		{0, 0, 0, 9, 0, 0, 0, 0, 0, 0},             // unknown ATYP
	} {
		if _, _, err := parseSocksDatagram(bad); err == nil {
			t.Errorf("%v must be dropped", bad)
		}
	}
}

// configureUpstream applies the same rules at daemon start as SaveConfig: a
// hand-edited config cannot point the egress at a remote proxy.
func TestConfigureUpstream(t *testing.T) {
	t.Cleanup(func() { egressUpstream, egressUpstreamNames = "", false })
	for _, c := range []struct {
		cfg config.AppConfig
		ok  bool
	}{
		{config.AppConfig{}, true},
		{config.AppConfig{EgressUpstream: "127.0.0.1:10808"}, true},
		{config.AppConfig{EgressUpstream: "[::1]:1080", EgressUpstreamNames: true}, true},
		{config.AppConfig{EgressUpstream: "203.0.113.5:1080"}, false},
		{config.AppConfig{EgressUpstream: "203.0.113.5:1080", EgressUpstreamRemote: true}, true},
		{config.AppConfig{EgressUpstream: "localhost:1080"}, false},
		{config.AppConfig{EgressUpstream: "127.0.0.1:70000"}, false},
		{config.AppConfig{EgressUpstreamNames: true}, false},
	} {
		err := configureUpstream(&c.cfg)
		if (err == nil) != c.ok {
			t.Errorf("%+v: err %v, want ok=%v", c.cfg, err, c.ok)
		}
		if err != nil && egressUpstream != "" {
			t.Errorf("%+v: a refused upstream must not stay set", c.cfg)
		}
	}
}

// A UDP name target is vetted on the foreign: the proxy is told the vetted IP, and
// the reply is reported to the hub under the name, as on the direct path.
func TestUpstreamUDPNameSendsVettedIP(t *testing.T) {
	allowLoopback(t) // "echo.test" vets to 127.0.0.1
	f := startFakeSocks(t, nil)
	withUpstream(t, f.ln.Addr().String(), true) // names opt-in is TCP only
	hub := startUDP(t)
	named := tunproto.Addr{Domain: "echo.test", Port: 5353}
	from, got := udpRoundTrip(t, hub, named, "q")
	if got != "q" || from.HostPort() != named.HostPort() {
		t.Fatalf("reply %q from %s, want q from %s", got, from.HostPort(), named.HostPort())
	}
	if d := nextDest(t, f); d != "127.0.0.1:5353" {
		t.Fatalf("proxy was told %q, want the vetted IP", d)
	}
}
