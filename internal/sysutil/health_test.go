package sysutil

import (
	"net"
	"reflect"
	"testing"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
)

func TestListenerAddrs(t *testing.T) {
	foreign := &config.AppConfig{Role: "foreign", Mimics: []config.MimicListener{{Type: "ssh", Port: 2200}, {Type: "tls", Port: 443}},
		FrontProxy: map[string]int{"tls": 20443}}
	want := []string{"127.0.0.1:2200", "127.0.0.1:20443"}
	if got := listenerAddrs(foreign); !reflect.DeepEqual(got, want) {
		t.Fatalf("foreign: %v, want %v", got, want)
	}
	hub := &config.AppConfig{Role: "iran", ForeignNodes: []config.ForeignNode{{LocalSocksPort: 40001}, {LocalSocksPort: 40002, SocksBind: "0.0.0.0"}, {LocalSocksPort: 40003, SocksBind: "172.17.0.2"}}}
	want = []string{"127.0.0.1:40001", "127.0.0.1:40002", "172.17.0.2:40003"}
	if got := listenerAddrs(hub); !reflect.DeepEqual(got, want) {
		t.Fatalf("hub: %v, want %v", got, want)
	}
}

func TestAllListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if !allListening([]string{addr}) || !allListening(nil) {
		t.Fatal("a listening address (or the empty set) was not healthy")
	}
	if allListening([]string{"127.0.0.1:1", addr}) {
		t.Fatal("a set with a closed port counted as listening")
	}
	ln.Close()
	if allListening([]string{addr}) {
		t.Fatal("a closed port counted as listening")
	}
}

func TestChecksumFor(t *testing.T) {
	sums := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789ABCDEF  hedioum-tunnel\n" +
		"1111111111111111111111111111111111111111111111111111111111111111 *hedioum-tunnel-arm64\n")
	if h, ok := checksumFor(sums, "hedioum-tunnel"); !ok || h != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("amd64: %q %v", h, ok)
	}
	if h, ok := checksumFor(sums, "hedioum-tunnel-arm64"); !ok || h[0] != '1' {
		t.Fatalf("arm64 (binary mode): %q %v", h, ok)
	}
	if _, ok := checksumFor(sums, "hedioum-tunnel-armv7"); ok {
		t.Fatal("missing entry found")
	}
}

// TestRewriteSSHDPort (O10): only active Port lines are disabled; the port goes
// to a drop-in when sshd_config includes sshd_config.d.
func TestRewriteSSHDPort(t *testing.T) {
	withInclude := "Include /etc/ssh/sshd_config.d/*.conf\n#Port 22\nPort 22\n  port 2222\nPermitRootLogin yes\n"
	out, dropIn := rewriteSSHDPort(withInclude, 2022)
	if !dropIn {
		t.Fatal("an Include of sshd_config.d must use the drop-in")
	}
	want := "Include /etc/ssh/sshd_config.d/*.conf\n#Port 22\n#Port 22 # disabled by hedioum-tunnel\n#port 2222 # disabled by hedioum-tunnel\nPermitRootLogin yes\n"
	if out != want {
		t.Fatalf("got\n%q\nwant\n%q", out, want)
	}
	out, dropIn = rewriteSSHDPort("#Port 22\nUsePAM yes", 2022)
	if dropIn || out != "#Port 22\nUsePAM yes\nPort 2022\n" {
		t.Fatalf("no include: %q %v", out, dropIn)
	}
	out, _ = rewriteSSHDPort("Port 22\nMatch User sftp\n  ForceCommand internal-sftp\n", 2022)
	if out != "#Port 22 # disabled by hedioum-tunnel\nPort 2022\nMatch User sftp\n  ForceCommand internal-sftp\n" {
		t.Fatalf("Port must go before the first Match block: %q", out)
	}
}

func TestSSHDPorts(t *testing.T) {
	if got := sshdPorts("port 2022\nlistenaddress 0.0.0.0:2022\nport 22\n"); !reflect.DeepEqual(got, []int{2022, 22}) {
		t.Fatalf("%v", got)
	}
	// OpenSSH 10 (Ubuntu 26.10) prints "Port 22".
	if got := sshdPorts("Port 2022\nListenAddress 0.0.0.0:2022\n"); !reflect.DeepEqual(got, []int{2022}) {
		t.Fatalf("OpenSSH 10 dump: %v", got)
	}
}
