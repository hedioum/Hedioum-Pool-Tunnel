package mimic

import (
	"path/filepath"
	"testing"
	"time"
)

func TestCompatWindow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy-hub")
	c := NewCompat("auto", path)
	if !c.Grace() {
		t.Fatal("first start must keep the grace (older hubs may exist)")
	}
	// The first start was persisted: a restart a week later ends the grace.
	c2 := NewCompat("auto", path)
	c2.now = func() time.Time { return time.Now().Add(legacyWindow + time.Hour) }
	if c2.Grace() {
		t.Fatal("grace still on a week after the last older hub")
	}
	c2.SawLegacy()
	if !c2.Grace() {
		t.Fatal("an older hub did not bring the grace back")
	}
	if NewCompat("off", "").Grace() || !NewCompat("on", "").Grace() {
		t.Fatal("on/off override ignored")
	}
	var nilCompat *Compat
	if !nilCompat.Grace() {
		t.Fatal("nil Compat must keep the grace")
	}
}

func TestLooksLikeKexInit(t *testing.T) {
	if !looksLikeKexInit([]byte{0, 0, 0x05, 0xdc, 0x07, 20}) {
		t.Fatal("KEXINIT not recognized")
	}
	for _, b := range [][]byte{
		{0, 0, 0x05, 0xdc, 0x07, 21},       // another message
		{0x7f, 0x13, 0x22, 0x01, 0x07, 20}, // length far too big (a salt)
		{0, 0, 0, 0x08, 0x07, 20},          // length too small
	} {
		if looksLikeKexInit(b) {
			t.Fatalf("%x taken for a KEXINIT", b)
		}
	}
}
