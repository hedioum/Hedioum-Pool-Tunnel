package main

import (
	"strings"
	"testing"
)

// The 1 GB foreign of the live test: tcp_mem 9810/13080/19620 pages, sockets up to 32 MB.
var oneGBKernel = tcpLimits{mem: [3]uint64{9810, 13080, 19620}, wmem: [3]uint64{4096, 16384, 32 << 20}, rmem: [3]uint64{4096, 131072, 32 << 20}}

func TestTCPTuningSmallServers(t *testing.T) {
	const page = 4096
	for _, c := range []struct {
		name string
		ram  uint64
		cur  tcpLimits
	}{
		{"1 GB", 1 << 30, oneGBKernel},
		{"1 GB", 949 << 20, oneGBKernel}, // the live test's foreign
		{"512 MB", 512 << 20, tcpLimits{mem: [3]uint64{4905, 6540, 9810}, wmem: oneGBKernel.wmem, rmem: oneGBKernel.rmem}},
		{"2 GB", 2 << 30, tcpLimits{mem: [3]uint64{19620, 26160, 39240}, wmem: oneGBKernel.wmem, rmem: oneGBKernel.rmem}},
	} {
		want, ok := tcpTuning(c.ram, page, c.cur)
		if !ok {
			t.Fatalf("%s: not tuned", c.name)
		}
		pressure, high := want.mem[1]*page, want.mem[2]*page
		if busy := tcpBusySockets * want.wmem[2]; busy > pressure && want.wmem[2] > tcpMinSocket {
			t.Errorf("%s: %d busy sockets need %d MB, pressure at %d MB", c.name, tcpBusySockets, busy>>20, pressure>>20)
		}
		if c.name == "1 GB" {
			// One pipe must carry ~110 Mbit/s at 100 ms: about half the buffer is window.
			t.Logf("%d MB: socket %d KB, tcp_mem %v", c.ram>>20, want.rmem[2]>>10, want.mem)
			if win := want.rmem[2] / 2; win*8*10 < 105_000_000 || want.rmem[2] > 3<<20 {
				t.Errorf("1 GB: socket %d KB, window %d Mbit/s at 100 ms", want.rmem[2]>>10, win*8*10/1_000_000)
			}
		}
		if limit := c.ram * 12 / 100; c.ram < tcpTinyRAM {
			limit = c.ram / 10
			if high > limit {
				t.Errorf("%s: tcp_mem high %d MB of %d MB RAM", c.name, high>>20, c.ram>>20)
			}
		} else if high > limit+page {
			t.Errorf("%s: tcp_mem high %d MB of %d MB RAM", c.name, high>>20, c.ram>>20)
		}
		for i := range want.mem {
			if want.mem[i] < c.cur.mem[i] {
				t.Errorf("%s: tcp_mem lowered", c.name)
			}
		}
		if want.wmem[2] < tcpMinSocket || want.wmem[2] > c.cur.wmem[2] || want.wmem[1] > want.wmem[2] || want.rmem[1] > want.rmem[2] {
			t.Errorf("%s: sockets %v / %v", c.name, want.wmem, want.rmem)
		}
		// Stable: applied again, nothing changes.
		if again, _ := tcpTuning(c.ram, page, want); again != want {
			t.Errorf("%s: not stable: %v then %v", c.name, want, again)
		}
	}
	if _, ok := tcpTuning(4<<30, 4096, oneGBKernel); ok {
		t.Error("a 4 GB server was tuned")
	}
	conf := func() string { w, _ := tcpTuning(1<<30, 4096, oneGBKernel); return w.conf() }()
	for _, key := range []string{"net.ipv4.tcp_mem = ", "net.ipv4.tcp_wmem = 4096 16384 ", "net.ipv4.tcp_rmem = 4096 131072 "} {
		if !strings.Contains(conf, key) {
			t.Errorf("conf lacks %q:\n%s", key, conf)
		}
	}
	if v, err := parseTriple("4096\t16384\t33554432\n"); err != nil || v[2] != 32<<20 {
		t.Errorf("%v %v", v, err)
	}
}
