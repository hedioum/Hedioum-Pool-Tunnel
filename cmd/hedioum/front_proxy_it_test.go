package main

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Integration test of the printed front-proxy configurations on real nginx and HAProxy,
// run in containers (docker or podman, host network). It checks the configuration with
// `nginx -t` / `haproxy -c`, then starts the proxy and sends real TLS ClientHellos from
// different loopback source addresses to see where each one lands.
//
//	HEDIOUM_PROXY_IT=1 go test ./cmd/hedioum -run TestFrontProxyContainers -v
//
// Images: HEDIOUM_NGINX_IMAGE (default nginx:1.27-alpine), HEDIOUM_HAPROXY_IMAGE
// (default haproxy:3.0-alpine). Skipped unless HEDIOUM_PROXY_IT is set.

const (
	itSNI     = "i3.example.test"
	itOtherSN = "panel.example.test"
)

func containerRuntime(t *testing.T) string {
	t.Helper()
	if os.Getenv("HEDIOUM_PROXY_IT") == "" {
		t.Skip("set HEDIOUM_PROXY_IT=1 to run nginx / HAProxy in containers")
	}
	for _, rt := range []string{"docker", "podman"} {
		if _, err := exec.LookPath(rt); err == nil {
			return rt
		}
	}
	t.Skip("no docker or podman")
	return ""
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", ":0") // free on IPv4 and IPv6: the proxies bind both
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// tagServer answers every connection with its tag, plus "+PP" when the connection
// started with a PROXY protocol header.
func tagServer(t *testing.T, tag string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				head := make([]byte, 6)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				out := tag
				if string(head) == "PROXY " {
					out += "+PP"
				}
				_, _ = c.Write([]byte(out + "\n"))
			}(c)
		}
	}()
	return l.Addr().String()
}

// recordConn keeps what the peer sent, so a TLS client can be pointed at a plain server.
type recordConn struct {
	net.Conn
	mu  sync.Mutex
	got bytes.Buffer
}

func (r *recordConn) Read(p []byte) (int, error) {
	n, err := r.Conn.Read(p)
	r.mu.Lock()
	r.got.Write(p[:n])
	r.mu.Unlock()
	return n, err
}

// probe sends a TLS ClientHello with sni from src to addr and returns the backend's tag.
func probe(src, addr, sni string) string {
	d := net.Dialer{Timeout: 3 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(src)}}
	c, err := d.Dial("tcp", addr)
	if err != nil {
		return "dial error: " + err.Error()
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	rc := &recordConn{Conn: c}
	_ = tls.Client(rc, &tls.Config{ServerName: sni, InsecureSkipVerify: true}).Handshake()
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return strings.TrimSpace(rc.got.String())
}

func waitPort(addr string) bool {
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			c.Close()
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

type itCase struct {
	name    string
	sources []string
	pp      bool
	// want maps "src|port|sni" to the expected tag; port is "p1" (with a --backend) or
	// "p2" (no --backend: Hedioum is the default there).
	want map[string]string
}

func TestFrontProxyContainers(t *testing.T) {
	rt := containerRuntime(t)
	cases := []itCase{
		{name: "sni", want: map[string]string{
			"127.0.0.1|p1|" + itSNI: "T1", "127.0.0.1|p1|" + itOtherSN: "OTHER",
			"127.0.0.2|p2|" + itOtherSN: "T2", "::1|p1|" + itSNI: "T1",
		}},
		{name: "source", sources: []string{"127.0.0.1", "::1"}, want: map[string]string{
			// listed sources reach the tunnel whatever SNI they send
			"127.0.0.1|p1|" + itSNI: "T1", "127.0.0.1|p1|" + itOtherSN: "T1", "::1|p1|" + itOtherSN: "T1",
			"127.0.0.1|p2|" + itOtherSN: "T2",
			// everyone else follows the SNI map, which no longer names the tunnel
			"127.0.0.2|p1|" + itSNI: "OTHER", "127.0.0.2|p1|" + itOtherSN: "OTHER",
			"127.0.0.2|p2|" + itSNI: "T2",
		}},
		{name: "source-pp", sources: []string{"127.0.0.1"}, pp: true, want: map[string]string{
			"127.0.0.1|p1|" + itOtherSN: "T1+PP", "127.0.0.2|p1|" + itSNI: "OTHER+PP", "::1|p1|" + itSNI: "OTHER+PP",
		}},
	}
	for _, kind := range []string{"nginx", "haproxy"} {
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) { runProxyCase(t, rt, kind, tc) })
		}
	}
}

func runProxyCase(t *testing.T, rt, kind string, tc itCase) {
	t1, t2, other := tagServer(t, "T1"), tagServer(t, "T2"), tagServer(t, "OTHER")
	p1, p2 := freePort(t), freePort(t)
	plan := frontPlan{SNI: itSNI, ProxyProtocol: tc.pp, Sources: tc.sources,
		Entries:  []frontEntry{{Type: "tls", Public: p1, Upstream: t1}, {Type: "https-alt", Public: p2, Upstream: t2}},
		Backends: map[int]string{p1: other},
	}
	dir := t.TempDir()
	var file, image string
	var check, run []string
	switch kind {
	case "nginx":
		file, image = "nginx.conf", envOr("HEDIOUM_NGINX_IMAGE", "nginx:1.27-alpine")
		conf := "worker_processes 1;\nerror_log stderr notice;\npid /tmp/nginx.pid;\nevents {}\n" + nginxConfig(plan)
		writeIT(t, filepath.Join(dir, file), conf)
		check = []string{"nginx", "-t", "-c", "/cfg/" + file}
		run = []string{"nginx", "-g", "daemon off;", "-c", "/cfg/" + file}
	default:
		file, image = "haproxy.cfg", envOr("HEDIOUM_HAPROXY_IMAGE", "haproxy:3.0-alpine")
		conf := "global\n    log stderr local0\ndefaults\n    log global\n    timeout connect 5s\n    timeout client 1m\n    timeout server 1m\n\n" + haproxyConfig(plan)
		writeIT(t, filepath.Join(dir, file), conf)
		check = []string{"haproxy", "-c", "-V", "-f", "/cfg/" + file}
		run = []string{"haproxy", "-f", "/cfg/" + file}
	}
	base := []string{"run", "--rm", "--network", "host", "--user", "0", "-v", dir + ":/cfg:ro"}
	out, err := exec.Command(rt, append(append(base, "--entrypoint", check[0], image), check[1:]...)...).CombinedOutput()
	t.Logf("%s check:\n%s", kind, out)
	if err != nil {
		t.Fatalf("%s rejected the printed configuration: %v\n%s", kind, err, readIT(t, filepath.Join(dir, file)))
	}
	name := fmt.Sprintf("hedioum-it-%s-%s-%d", kind, tc.name, p1)
	if out, err := exec.Command(rt, append(append([]string{"run", "-d", "--name", name, "--network", "host", "--user", "0", "-v", dir + ":/cfg:ro"}, image), run...)...).CombinedOutput(); err != nil {
		t.Fatalf("start %s: %v\n%s", kind, err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command(rt, "logs", name).CombinedOutput()
			t.Logf("%s logs:\n%s", kind, logs)
		}
		_ = exec.Command(rt, "rm", "-f", name).Run()
	})
	if !waitPort(net.JoinHostPort("127.0.0.1", strconv.Itoa(p1))) || !waitPort(net.JoinHostPort("127.0.0.1", strconv.Itoa(p2))) {
		t.Fatalf("%s did not open its ports", kind)
	}
	for key, want := range tc.want {
		f := strings.SplitN(key, "|", 3)
		port := p1
		if f[1] == "p2" {
			port = p2
		}
		dst := "127.0.0.1"
		if strings.Contains(f[0], ":") {
			dst = "::1"
		}
		if kind == "haproxy" && strings.HasPrefix(want, "OTHER") {
			want = "OTHER" // HAProxy sends the PROXY header only to Hedioum's backend
		}
		if got := probe(f[0], net.JoinHostPort(dst, strconv.Itoa(port)), f[2]); got != want {
			t.Errorf("%s from %s to %s port with SNI %s: got %q, want %q", kind, f[0], f[1], f[2], got, want)
		}
	}
}

func writeIT(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readIT(t *testing.T, path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}
