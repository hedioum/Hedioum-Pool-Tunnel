//go:build linux

package tundev

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestTunIndex(t *testing.T) {
	cases := map[string]int{
		"hedioum0":  0,
		"hedioum1":  1,
		"hedioum12": 12,
		"hedioum":   0, // no trailing number → 0
		"eth0":      0,
		"":          0,
	}
	for name, want := range cases {
		if got := tunIndex(name); got != want {
			t.Errorf("tunIndex(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestGatewayTableAndPriorityDistinctPerNode(t *testing.T) {
	// Two nodes on distinct TUN indices must land on distinct route tables and rule
	// priorities so their policy rules never collide.
	t0, p0 := gwTableBase+tunIndex("hedioum0"), gwRuleBase+tunIndex("hedioum0")
	t1, p1 := gwTableBase+tunIndex("hedioum1"), gwRuleBase+tunIndex("hedioum1")
	if t0 == t1 {
		t.Errorf("route tables collide: %d == %d", t0, t1)
	}
	if p0 == p1 {
		t.Errorf("rule priorities collide: %d == %d", p0, p1)
	}
	// Table id must stay clear of the reserved local/main/default (255/254/253).
	if t0 <= 255 {
		t.Errorf("route table %d overlaps reserved tables (<=255)", t0)
	}
}

// TestKillSwitchRouteShape (N3): the kill-switch default is an unreachable route
// with a metric above the TUN default, in our table, for both families.
func TestKillSwitchRouteShape(t *testing.T) {
	for _, fam := range []int{unix.AF_INET, unix.AF_INET6} {
		r := unreachableDefault(fam, 0x6864)
		ones, bits := r.Dst.Mask.Size()
		if r.Type != unix.RTN_UNREACHABLE || r.Table != 0x6864 || ones != 0 || r.Priority == 0 || r.LinkIndex != 0 {
			t.Fatalf("family %d: %+v", fam, r)
		}
		if (fam == unix.AF_INET6) != (bits == 128) {
			t.Fatalf("family %d has a /%d mask", fam, bits)
		}
	}
}
