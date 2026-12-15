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
	k := saltKey([]byte("old"))
	copy(rec, k[:])
	binary.BigEndian.PutUint64(rec[16:], uint64(time.Now().Add(-time.Hour).Unix()))
	data = append(data, rec...)
	k = saltKey([]byte("live"))
	copy(rec, k[:])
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

// TestReplayFilterForgetsOldestWhenFull: a full filter drops its oldest entries,
// never the newest, and does not forget everything at once.
func TestReplayFilterForgetsOldestWhenFull(t *testing.T) {
	f := NewReplayFilter(8)
	var salts [][]byte
	for i := 0; i < 8; i++ {
		s := bytes.Repeat([]byte{byte(i)}, 32)
		salts = append(salts, s)
		f.Accept(s)
		f.mu.Lock()
		f.seen[saltKey(s)] -= int64(8 - i) // older salts expire first
		f.mu.Unlock()
	}
	f.Accept(bytes.Repeat([]byte{99}, 32)) // full: evicts the oldest quarter
	if f.Accept(salts[7]) || f.Accept(salts[6]) {
		t.Fatal("a recent salt was forgotten")
	}
	if !f.Accept(salts[0]) {
		t.Fatal("the oldest salt was kept in a full filter")
	}
}

// TestReplayTTLCoversAMonth: a recorded login is refused for 30 days.
func TestReplayTTLCoversAMonth(t *testing.T) {
	if replayTTL < 30*24*time.Hour {
		t.Fatalf("replay TTL %v is shorter than 30 days", replayTTL)
	}
}

// writeJournal writes records (salt i, expiry exps[i]) in this order.
func writeJournal(t *testing.T, path string, exps []int64) {
	t.Helper()
	var data []byte
	rec := make([]byte, journalRecord)
	for i, exp := range exps {
		k := saltKey([]byte{byte(i)})
		copy(rec, k[:])
		binary.BigEndian.PutUint64(rec[16:], uint64(exp))
		data = append(data, rec...)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

// TestReplayJournalOverfullKeepsNewest (R3-1): a journal with more live records
// than the bound keeps the newest after a reopen, not the first ones in file.
func TestReplayJournalOverfullKeepsNewest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay")
	base := time.Now().Add(time.Hour).Unix()
	var exps []int64
	for i := 0; i < 12; i++ {
		exps = append(exps, base+int64(i)*60) // written oldest first
	}
	writeJournal(t, path, exps)
	f, err := OpenReplayFilter(path, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i := 4; i < 12; i++ {
		if f.Accept([]byte{byte(i)}) {
			t.Fatalf("recent salt %d forgotten after a reopen", i)
		}
	}
}

// TestReplayJournalCapsExpiry (R3-5): a junk record with a far-future expiry
// still expires within the TTL.
func TestReplayJournalCapsExpiry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay")
	writeJournal(t, path, []int64{time.Now().Add(10 * 365 * 24 * time.Hour).Unix()})
	f, err := OpenReplayFilter(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, exp := range f.seen {
		if exp > time.Now().Add(replayTTL+time.Minute).Unix() {
			t.Fatalf("loaded expiry %v is beyond the TTL", time.Unix(exp, 0))
		}
	}
}
