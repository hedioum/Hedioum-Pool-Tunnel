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

func TestAnyListening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if !anyListening([]string{"127.0.0.1:1", addr}) {
		t.Fatal("a listening address was not found")
	}
	ln.Close()
	if anyListening([]string{addr}) {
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
