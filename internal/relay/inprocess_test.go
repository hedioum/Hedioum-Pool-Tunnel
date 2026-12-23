package relay

import (
	"crypto/sha256"
	"crypto/tls"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/inbound"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/ingress"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/mimic"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/netx"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/securestream"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tlscert"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

const (
	foreignSeed = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	relaySeed   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	relayKey    = "cccccccccccccccccccccccccccccccc"
	carolKey    = "dddddddddddddddddddddddddddddddd"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", ":0") // every address, as the listeners bind
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startFakeForeign runs a foreign's real camouflage (internal/inbound, a TLS mimic)
// that lets only the relay key in, and serves its pipes with ff.
func startFakeForeign(t *testing.T, ff *fakeForeign) int {
	t.Helper()
	port := freePort(t)
	cfg := &config.AppConfig{Role: "foreign", AuthToken: foreignSeed, DecoyStyle: "apache",
		Mimics: []config.MimicListener{{Type: "tls", Port: port}}}
	certMgr, err := tlscert.NewCertManager(t.TempDir(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	srv := &inbound.Server{Cfg: cfg, Keys: func() []string { return []string{foreignSeed, relayKey} },
		Filter: securestream.NewReplayFilter(0), CertMgr: certMgr, Compat: mimic.NewCompat("off", ""), Authed: netx.NewTrustSet(),
		OnPipe: func(p inbound.Pipe) {
			if mimic.KeyOf(p.Conn) != relayKey {
				p.Conn.Close()
				return
			}
			sess, err := yamux.Server(p.Conn, nil)
			if err != nil {
				return
			}
			go ff.serve(sess)
		}}
	if _, err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return port
}

// waitCached waits until the relay's cached list of "nl" names key.
func waitCached(t *testing.T, state, key string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if _, list, err := loadCache(cachePath(state, "nl")); err == nil && list[key] != "" {
			return
		}
	}
	t.Fatalf("the relay never learned key %s…", key[:4])
}

// stranger is a web client on the relay's TLS port: TLS, then plain HTTP.
func stranger(t *testing.T, port int) {
	t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", "127.0.0.1:"+strconv.Itoa(port), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _ = c.Read(make([]byte, 512)) // the persona's web page
	c.Close()
}

func certFingerprint(t *testing.T, port int) [32]byte {
	t.Helper()
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", "127.0.0.1:"+strconv.Itoa(port), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return sha256.Sum256(c.ConnectionState().PeerCertificates[0].Raw)
}

// appDial connects like an app: TLS mimic with the user's key, then yamux.
func appDial(port int, key string) (*yamux.Session, error) {
	ep := config.Endpoint{Target: "127.0.0.1:" + strconv.Itoa(port), Mimic: "tls"}
	return ingress.DialEndpoint(ep, key, nil)
}

// The whole relay in one process: an app with a user's key reaches a foreign's real
// camouflage through the relay's real camouflage and its pool; a key the relay has
// not seen gets the decoy and makes the relay ask the foreign at once; the relay
// shows its own certificate, not the foreign's.
func TestRelayInProcess(t *testing.T) {
	failResolver(t)
	ff := newFakeForeign(t, tunproto.RelayUser{Name: "alice", Key: aliceKey})
	fPort := startFakeForeign(t, ff)
	rPort := freePort(t)
	cfg := &config.AppConfig{Role: "relay", AuthToken: relaySeed, DecoyStyle: "apache",
		Mimics: []config.MimicListener{{Type: "tls", Port: rPort}},
		ForeignNodes: []config.ForeignNode{{Alias: "nl", AuthToken: relayKey, AdaptiveMbps: true,
			MinConnections: 2, MaxConnections: 4, BandwidthLimitMbps: 8, BandwidthJitterMbps: 2,
			Endpoints: []config.Endpoint{{Target: "127.0.0.1:" + strconv.Itoa(fPort), Mimic: "tls"}}}}}
	state := t.TempDir()
	stop, err := launch(cfg, "v-test", state, t.TempDir(), syncTiming{every: time.Hour, pokeGap: 200 * time.Millisecond, retry: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// The first sync arrives over the relay's own pool. (A refused app waits for
	// the decoy to give up on it, so the test dials only once the key is known.)
	waitCached(t, state, aliceKey)
	app, err := appDial(rPort, aliceKey)
	if err != nil {
		t.Fatalf("alice did not get in: %v", err)
	}
	defer app.Close()
	st, line := tcpStream(t, app, "blocked.example.test:443")
	st.Close()
	if line != "ok blocked.example.test:443" {
		t.Fatalf("through the relay: %q", line)
	}
	if s := recv(t, ff.got); s.hdr.User != "alice" || s.hdr.Src != "127.0.0.1" {
		t.Fatalf("header %+v", s.hdr)
	}

	// carol is new on the foreign: her first login waits for the sync it starts and
	// gets in at once, long before the 2-minute sync.
	ff.setUsers(tunproto.RelayUser{Name: "alice", Key: aliceKey}, tunproto.RelayUser{Name: "carol", Key: carolKey})
	time.Sleep(250 * time.Millisecond) // past the gap after the last sync
	// A web client on the port is no login: it makes the relay ask for nothing.
	syncs := ff.syncs1()
	stranger(t, rPort)
	if ff.syncs1() != syncs {
		t.Error("a web client made the relay sync")
	}
	began := time.Now()
	carol, err := appDial(rPort, carolKey)
	if err != nil {
		t.Fatalf("carol did not get in on her first try: %v", err)
	}
	carol.Close()
	if took := time.Since(began); took >= keyWaitMin {
		t.Errorf("carol's first login took %v", took)
	}

	// The relay looks like another machine.
	if certFingerprint(t, rPort) == certFingerprint(t, fPort) {
		t.Fatal("the relay presents the foreign's certificate")
	}
	// The users are cached for a restart while the foreign is down.
	if fi, err := os.Stat(cachePath(state, "nl")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache: %v %v", fi, err)
	}
}
