package main

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// TCP memory on small servers. A cloud image may let one TCP socket buffer 32 MB while
// the kernel's limit for all of them (tcp_mem, set from RAM at boot) is ~50 MB on a 1 GB
// server: a relay or a hub's pool of 20-odd busy pipes then pushes the kernel under
// memory pressure, and every connection crawls for minutes. On a server with up to
// tcpSmallRAM of memory, the privileged start step (handleOpenFirewall) raises tcp_mem
// to tcpMemShare of RAM where the kernel's is lower, and caps the per-socket buffers
// so tcpBusySockets busy ones fit under its pressure mark. Larger servers are left as
// they are. It runs at every start, so an update by any path (CLI, SSH, through the
// tunnel) applies it.
//
// The arithmetic on 1 GB (949 MB usable, as the live test's foreign): tcp_mem
// pressure at 9% is 85 MB; 3/4 of it over 24 busy pipes is 2.7 MB a socket. The
// kernel advertises about half of a receive buffer as window, so ~1.3 MB in flight:
// 1.3 MB / 100 ms = ~110 Mbit/s a pipe, above the relay's top cap (90±20). 24 such
// pipes full at once hold 64 MB, under the 85 MB pressure mark, and tcp_mem's hard
// limit (12%) is 114 MB of 949. A server under 768 MB keeps the kernel's smaller
// shares (4/6/9%): 512 MB gets 1 MB sockets and at most 46 MB for TCP.
const (
	tcpSmallRAM    = 2 << 30
	tcpTinyRAM     = 768 << 20
	tcpBusySockets = 24
	tcpMinSocket   = 1 << 20
	tcpConfPath    = "/etc/sysctl.d/99-hedioum-tcp.conf"
)

// tcpMemShare is tcp_mem's low, pressure and high marks as shares of RAM, in percent;
// tcpTinyShare a server's under tcpTinyRAM.
var (
	tcpMemShare  = [3]uint64{6, 9, 12}
	tcpTinyShare = [3]uint64{4, 6, 9}
)

// tcpLimits is what the kernel holds: tcp_mem in pages, tcp_wmem and tcp_rmem in bytes
// (min, default, max).
type tcpLimits struct {
	mem, wmem, rmem [3]uint64
}

// tcpTuning is the limits for a server with ram bytes and pages of page bytes, given
// cur; ok is false when nothing should be set (a large server).
func tcpTuning(ram, page uint64, cur tcpLimits) (want tcpLimits, ok bool) {
	if ram == 0 || page == 0 || ram > tcpSmallRAM {
		return cur, false
	}
	want = cur
	shares := tcpMemShare
	if ram < tcpTinyRAM {
		shares = tcpTinyShare
	}
	for i, share := range shares {
		want.mem[i] = max(cur.mem[i], ram*share/100/page)
	}
	pressure := want.mem[1] * page
	socket := pressure * 3 / 4 / tcpBusySockets
	socket = max(socket&^(64<<10-1), tcpMinSocket)
	for _, b := range []*[3]uint64{&want.wmem, &want.rmem} {
		if b[2] > socket {
			b[2] = socket
		}
		b[1] = min(b[1], b[2])
		b[0] = min(b[0], b[1])
	}
	return want, true
}

// conf renders l as a sysctl file.
func (l tcpLimits) conf() string {
	f := func(v [3]uint64) string { return fmt.Sprintf("%d %d %d", v[0], v[1], v[2]) }
	return "# Written by hedioum-tunnel at start: TCP buffers sized to this server's memory.\n" +
		"net.ipv4.tcp_mem = " + f(l.mem) + "\n" +
		"net.ipv4.tcp_wmem = " + f(l.wmem) + "\n" +
		"net.ipv4.tcp_rmem = " + f(l.rmem) + "\n"
}

// tuneTCPMemory applies tcpTuning to this server (Linux, as root). A larger server's old
// file is removed (its values hold until the next boot).
func tuneTCPMemory() {
	cur, err := readTCPLimits()
	if err != nil {
		return // not Linux, or no /proc
	}
	want, ok := tcpTuning(memTotal(), uint64(os.Getpagesize()), cur)
	if !ok {
		_ = os.Remove(tcpConfPath)
		return
	}
	conf := want.conf()
	if old, err := os.ReadFile(tcpConfPath); err == nil && string(old) == conf && want == cur {
		return
	}
	if err := os.WriteFile(tcpConfPath, []byte(conf), 0o644); err != nil {
		slog.Warn("tcp memory: cannot write", "err", err)
		return
	}
	if err := exec.Command("sysctl", "-q", "-p", tcpConfPath).Run(); err != nil {
		slog.Warn("tcp memory: cannot apply", "err", err)
		return
	}
	slog.Info("tcp memory sized to this server", "tcp_mem", want.mem, "socket_max", want.wmem[2])
}

func readTCPLimits() (tcpLimits, error) {
	var l tcpLimits
	for name, dst := range map[string]*[3]uint64{"tcp_mem": &l.mem, "tcp_wmem": &l.wmem, "tcp_rmem": &l.rmem} {
		b, err := os.ReadFile("/proc/sys/net/ipv4/" + name)
		if err != nil {
			return l, err
		}
		v, err := parseTriple(string(b))
		if err != nil {
			return l, err
		}
		*dst = v
	}
	return l, nil
}

func parseTriple(s string) ([3]uint64, error) {
	var v [3]uint64
	f := strings.Fields(s)
	if len(f) != 3 {
		return v, fmt.Errorf("want three numbers, got %q", s)
	}
	for i := range f {
		n, err := strconv.ParseUint(f[i], 10, 64)
		if err != nil {
			return v, err
		}
		v[i] = n
	}
	return v, nil
}

// memTotal is the server's RAM in bytes (0: unknown).
func memTotal() uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseUint(f[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}
