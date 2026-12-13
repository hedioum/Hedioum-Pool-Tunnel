package client

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	M "github.com/xjasonlyu/tun2socks/v2/metadata"
	"github.com/xjasonlyu/tun2socks/v2/proxy/socks5"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/egress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// TestEngineThroughRealServer runs the engine in proxy mode against an in-process
// foreign node. It needs the internet, so it only runs with HEDIOUM_E2E=1.
func TestEngineThroughRealServer(t *testing.T) {
	if os.Getenv("HEDIOUM_E2E") == "" {
		t.Skip("set HEDIOUM_E2E=1")
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	t.Chdir(t.TempDir())
	go egress.StartForeignDaemon(&config.AppConfig{Role: "foreign", AuthToken: testKey, EgressIPMode: "ipv4", HTTPDecoyPort: -1,
		DecoyStyle: "apache", Mimics: []config.MimicListener{{Type: "tls", Port: port}}})

	f := &fakeMac{}
	run := func(key string, ctx context.Context, emit func(Event)) error {
		tok := pairing.Encode(pairing.Token{ExitIP: "127.0.0.1", AuthKey: key, Endpoints: map[string]int{"tls": port}})
		s := DefaultSettings()
		s.Mode, s.SocksPort = ModeProxy, 41080
		e := &engine{cfg: EngineConfig{Token: tok, Settings: s}, emit: emit, physical: &Physical{},
			conf: &NetConf{run: func(in, name string, a ...string) (string, error) {
				if filepath.Base(name) == "scutil" {
					return "  PrimaryInterface : lo\n", nil
				}
				return f.run(in, name, a...)
			}, journal: filepath.Join(t.TempDir(), "j")}}
		return e.run(ctx)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var exit string
	err := run(testKey, ctx, func(ev Event) {
		t.Logf("%+v", ev)
		if ev.State == StateConnected && ev.Pipes >= 3 {
			if err := udpRoundTrip("127.0.0.1:41080"); err != nil {
				t.Errorf("UDP: %v", err)
			}
			exit = ev.ExitIP
			cancel()
		}
	})
	if err != nil || exit == "" {
		t.Fatalf("exit %q: %v", exit, err)
	}
	if !f.has("-setsocksfirewallproxystate Wi-Fi on") || !f.has("-setproxybypassdomains Wi-Fi *.local 169.254/16") {
		t.Errorf("proxy not set and restored: %q", f.calls)
	}
}

// udpRoundTrip asks a public time server through the SOCKS5 listener the way the TUN does.
func udpRoundTrip(socks string) error {
	p, err := socks5.New(socks, "", "")
	if err != nil {
		return err
	}
	ips, err := net.DefaultResolver.LookupNetIP(context.Background(), "ip4", "time.cloudflare.com")
	if err != nil {
		return err
	}
	md := &M.Metadata{Network: M.UDP, DstIP: ips[0].Unmap(), DstPort: 123}
	pc, err := p.DialUDP(md)
	if err != nil {
		return err
	}
	defer pc.Close()
	q := make([]byte, 48)
	q[0] = 0x23
	copy(q[40:], "hedioum!")
	if _, err := pc.WriteTo(q, md.UDPAddr()); err != nil {
		return err
	}
	_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 1500)
	n, from, err := pc.ReadFrom(buf)
	if err != nil {
		return err
	}
	if n != 48 || string(buf[24:32]) != "hedioum!" || from.String() != md.UDPAddr().String() {
		return fmt.Errorf("bad reply from %v: %x", from, buf[:n])
	}
	return nil
}
