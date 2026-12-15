package egress

import (
	"errors"
	"net"
	"testing"
)

func TestIsDialableIP(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		// Blocked (non-global / internal).
		{"127.0.0.1", false},       // loopback
		{"::1", false},             // loopback v6
		{"0.0.0.0", false},         // unspecified
		{"10.0.0.1", false},        // RFC1918
		{"172.16.5.4", false},      // RFC1918
		{"192.168.1.1", false},     // RFC1918
		{"169.254.169.254", false}, // link-local: cloud metadata
		{"fe80::1", false},         // link-local v6
		{"fc00::1", false},         // ULA private v6
		{"224.0.0.1", false},       // multicast
		{"100.64.0.1", false},      // CGNAT low edge
		{"100.100.100.200", false}, // CGNAT (Alibaba metadata)
		{"100.127.255.255", false}, // CGNAT high edge
		// Special-purpose ranges (S3).
		{"0.1.2.3", false},                              // "this network"
		{"192.0.0.8", false},                            // IETF assignments
		{"198.18.0.1", false},                           // benchmarking
		{"198.19.255.254", false},                       // benchmarking high edge
		{"240.0.0.1", false},                            // reserved
		{"255.255.255.255", false},                      // broadcast
		{"64:ff9b::a00:1", false},                       // NAT64 of 10.0.0.1
		{"64:ff9b::808:808", false},                     // NAT64 of anything
		{"2002:a00:1::1", false},                        // 6to4 embedding 10.0.0.1
		{"2002:7f00:1::1", false},                       // 6to4 embedding 127.0.0.1
		{"2001:0:4136:e378:8000:63bf:f5ff:fffe", false}, // Teredo client 10.0.0.1
		{"2001:db8::1", false},                          // documentation
		// Allowed (public global unicast).
		{"8.8.8.8", true},
		{"1.1.1.1", true},
		{"100.63.255.255", true}, // just below CGNAT
		{"100.128.0.1", true},    // just above CGNAT
		{"2606:4700:4700::1111", true},
		{"2002:808:808::1", true}, // 6to4 embedding a public address
	}
	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		if ip == nil {
			t.Fatalf("bad test IP %q", c.ip)
		}
		if got := isDialableIP(ip); got != c.want {
			t.Errorf("isDialableIP(%s) = %v, want %v", c.ip, got, c.want)
		}
	}
}

// The server's own addresses are not targets (they reach its own services).
func TestOwnAddressBlocked(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skip(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !isOwnAddress(n.IP) {
			t.Fatalf("own address %s not recognized", n.IP)
		}
	}
	if isOwnAddress(net.ParseIP("8.8.8.8")) {
		t.Fatal("8.8.8.8 is not this host")
	}
}

func TestSafeDialTargetBlocksInternalLiterals(t *testing.T) {
	blocked := []string{
		"127.0.0.1:80",
		"169.254.169.254:80", // cloud metadata
		"10.1.2.3:443",
		"192.168.0.1:22",
		"100.100.100.200:80", // CGNAT metadata
		"[::1]:80",
	}
	for _, target := range blocked {
		_, err := safeDialTarget(target)
		if !errors.Is(err, errBlockedTarget) {
			t.Errorf("safeDialTarget(%q) err = %v, want errBlockedTarget", target, err)
		}
	}
}

func TestSafeDialTargetRejectsMalformed(t *testing.T) {
	if _, err := safeDialTarget("no-port-here"); err == nil {
		t.Fatal("expected error for target without a port")
	} else if errors.Is(err, errBlockedTarget) {
		t.Fatal("malformed target should not be reported as an SSRF block")
	}
}
