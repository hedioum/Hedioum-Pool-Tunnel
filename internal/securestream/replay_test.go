package securestream

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestReplayJournalSurvivesRestart (D10): a salt accepted before a restart (or
// a crash: nothing is flushed explicitly) is still refused after it.
func TestReplayJournalSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "replay")
	f, err := OpenReplayFilter(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	salt := bytes.Repeat([]byte{7}, 32)
	if !f.Accept(salt) {
		t.Fatal("fresh salt refused")
	}
	// No Close: simulates SIGKILL.
	g, err := OpenReplayFilter(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if g.Accept(salt) {
		t.Fatal("a salt accepted before the restart was accepted again")
	}
	if !g.Accept(bytes.Repeat([]byte{8}, 32)) {
		t.Fatal("a new salt refused after the restart")
	}
}

// Expired entries and a torn last record are dropped on open.
func TestReplayJournalCompacts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay")
	var data []byte
	rec := make([]byte, journalRecord)
	copy(rec, saltKey([]byte("old")))
	binary.BigEndian.PutUint64(rec[16:], uint64(time.Now().Add(-time.Hour).Unix()))
	data = append(data, rec...)
	copy(rec, saltKey([]byte("live")))
	binary.BigEndian.PutUint64(rec[16:], uint64(time.Now().Add(time.Hour).Unix()))
	data = append(data, rec...)
	data = append(data, 1, 2, 3) // torn
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := OpenReplayFilter(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if !f.Accept([]byte("old")) || f.Accept([]byte("live")) {
		t.Fatal("expired entry kept or live entry lost")
	}
	if st, _ := os.Stat(path); st.Size() != 2*journalRecord {
		t.Fatalf("journal size %d, want %d (one live + one appended)", st.Size(), 2*journalRecord)
	}
}

// An unusable path degrades to an in-memory filter with an error.
func TestReplayJournalUnwritable(t *testing.T) {
	f, err := OpenReplayFilter("/proc/hedioum-no/replay", 0)
	if err == nil || f == nil {
		t.Fatalf("want a memory-only filter and an error, got %v %v", f, err)
	}
	if !f.Accept([]byte("x")) || f.Accept([]byte("x")) {
		t.Fatal("memory-only filter broken")
	}
}
