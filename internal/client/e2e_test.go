package client

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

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
