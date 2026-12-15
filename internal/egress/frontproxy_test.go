package egress

import (
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
)

const frontProxyToken = "0123456789abcdef0123456789abcdef"

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startTLSListener runs one TLS mimic listener. With proxied, it sits behind a front
// proxy (FrontProxy) on bind and the returned port is its local port.
func startTLSListener(t *testing.T, proxied bool, bind string, proxyProtocol bool) int {
	t.Helper()
	port := freeLoopbackPort(t)
	cfg := &config.AppConfig{Role: "foreign", AuthToken: frontProxyToken, DecoyStyle: "apache", ListenBind: bind, ProxyProtocol: proxyProtocol}
	public := port
	if proxied {
		cfg.FrontProxy = map[string]int{"tls": port}
		public = 443 // the proxy's port; never bound by the listener
	}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ml := config.MimicListener{Type: "tls", Port: public}
	m, err := buildServerMimic(cfg, ml, securestream.NewReplayFilter(0), certMgr)
	if err != nil {
		t.Fatal(err)
	}
	ln, addr, isProxied, err := bindMimicListener(cfg, ml)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go serveMimicListener(cfg, ml, m, ln, addr, isProxied, netx.NewLimiter(maxPreAuthTotal, maxPreAuthPerIP))
	waitListening(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	return port
}

func waitListening(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener %s did not come up: %v", addr, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// handshake dials addr, optionally sends a PROXY v1 header first (as a front proxy
// does), and runs the client side of the TLS mimic with the right token.
func handshake(addr string, header bool) error {
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if header {
		if _, err := io.WriteString(c, "PROXY TCP4 203.0.113.9 198.51.100.1 40000 443\r\n"); err != nil {
			return err
		}
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	authed, err := (&mimic.TLSClient{Token: frontProxyToken}).Dial(c)
	if err != nil {
		return err
	}
	return authed.Close()
}

// Behind a front proxy: a connection that carries the PROXY header is served, one that
// skipped the proxy is dropped.
func TestForeignListenerRequiresProxyHeader(t *testing.T) {
	port := startTLSListener(t, true, "127.0.0.1", true)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if err := handshake(addr, true); err != nil {
		t.Fatalf("a connection through the proxy must authenticate: %v", err)
	}
	if err := handshake(addr, false); err == nil {
		t.Fatal("a connection without a PROXY header must be dropped")
	}
}

// Without the setting, nothing changes: no header expected.
func TestForeignListenerPlainByDefault(t *testing.T) {
	port := startTLSListener(t, false, "", false)
	if err := handshake(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), false); err != nil {
		t.Fatalf("default listener must keep working: %v", err)
	}
}

// A front-proxied listener binds its local port on the proxy-facing address only, and
// without PROXY protocol it serves plain connections from the proxy.
func TestFrontProxiedListenerBindsLoopbackOnly(t *testing.T) {
	port := startTLSListener(t, true, "", false) // "" = 127.0.0.1
	if err := handshake(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), false); err != nil {
		t.Fatalf("a proxied listener without PROXY protocol must serve plain connections: %v", err)
	}
	if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.2", strconv.Itoa(port))); err != nil {
		t.Fatalf("the listener must be on 127.0.0.1 only, not on every interface: %v", err)
	} else {
		l.Close()
	}
}

// The SSH mimic cannot be routed by a front proxy (no SNI): even if the config names it,
// it keeps listening on its public port on every interface.
func TestSSHListenerIgnoresFrontProxy(t *testing.T) {
	port := freeLoopbackPort(t)
	cfg := &config.AppConfig{Role: "foreign", AuthToken: frontProxyToken, DecoyStyle: "apache",
		FrontProxy: map[string]int{"ssh": freeLoopbackPort(t)}, ProxyProtocol: true}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	go startMimicListener(cfg, config.MimicListener{Type: "ssh", Port: port, Decoy: "127.0.0.1:1"}, securestream.NewReplayFilter(0), certMgr)
	waitListening(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.2", strconv.Itoa(port))); err == nil {
		l.Close()
		t.Fatal("the SSH listener must stay on all interfaces")
	}
}

// Only the mimic types chosen for the front proxy are bound to it and require the PROXY
// header. Another listener stays public and plain.
func TestOnlyChosenMimicsAreBehindTheProxy(t *testing.T) {
	port := freeLoopbackPort(t)
	cfg := &config.AppConfig{
		Role: "foreign", AuthToken: frontProxyToken, DecoyStyle: "apache", ProxyProtocol: true,
		FrontProxy: map[string]int{"smtps": 20465}, // the tls listener below is NOT chosen
	}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	go startMimicListener(cfg, config.MimicListener{Type: "tls", Port: port}, securestream.NewReplayFilter(0), certMgr)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	waitListening(t, addr)
	if err := handshake(addr, false); err != nil {
		t.Fatalf("an unchosen listener must keep working without a PROXY header: %v", err)
	}
	if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.2", strconv.Itoa(port))); err == nil {
		l.Close()
		t.Fatal("an unchosen listener must stay on all interfaces")
	}
}

// A front-proxied listener whose local port is briefly taken keeps trying to bind it.
func TestFrontProxiedListenerRetriesBind(t *testing.T) {
	hold, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := hold.Addr().(*net.TCPAddr).Port
	cfg := &config.AppConfig{Role: "foreign", AuthToken: frontProxyToken, DecoyStyle: "apache", FrontProxy: map[string]int{"tls": port}}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	go startMimicListener(cfg, config.MimicListener{Type: "tls", Port: 443}, securestream.NewReplayFilter(0), certMgr)
	time.Sleep(time.Second)
	hold.Close()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	waitListening(t, addr)
	if err := handshake(addr, false); err != nil {
		t.Fatalf("the listener must come up once the port is free: %v", err)
	}
}
