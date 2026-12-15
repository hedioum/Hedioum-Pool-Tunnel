package securestream

import (
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"
)

// replayTTL is how long an accepted salt is remembered, measured on the egress's
// own clock. It does not depend on the client's clock, so the two nodes need no
// clock synchronization.
//
// The auth frame carries no timestamp (that would need a wire change, see
// docs/PROTOCOL_V2_NOTE.md D10), so a recorded login is refused only while the
// filter remembers its salt. A replayed login passes the auth check but cannot
// use the session (the replayer lacks the token); what it learns is that the
// server answered as a tunnel. The filter therefore keeps salts for 30 days,
// bounded by defaultReplayEntries; when full it forgets the oldest first.
const replayTTL = 30 * 24 * time.Hour

// defaultReplayEntries bounds the filter (about 40 bytes an entry in memory, 24
// in the journal): 30 days at about 10 000 accepted logins a day.
const defaultReplayEntries = 300_000

type replayKey [16]byte

// ReplayFilter remembers recently-accepted client salts so a captured handshake
// cannot be replayed. Entries expire after replayTTL (server-local), and the
// total size is bounded to stay memory-safe.
type ReplayFilter struct {
	mu      sync.Mutex
	seen    map[replayKey]int64 // salt key -> expiry (Unix seconds)
	maxSize int
	warned  bool

	journal        *os.File // nil = memory only (see replay_journal.go)
	journalPath    string
	journalRecords int
}

// NewReplayFilter returns a filter bounded to roughly maxSize live entries
// (0 = the default).
func NewReplayFilter(maxSize int) *ReplayFilter {
	if maxSize <= 0 {
		maxSize = defaultReplayEntries
	}
	return &ReplayFilter{
		seen:    make(map[replayKey]int64),
		maxSize: maxSize,
	}
}

// Accept records salt as used and reports whether it was previously unseen. A
// replayed salt returns false.
func (f *ReplayFilter) Accept(salt []byte) bool {
	key := saltKey(salt)

	f.mu.Lock()
	defer f.mu.Unlock()

	if _, exists := f.seen[key]; exists {
		return false
	}

	now := time.Now()
	if len(f.seen) >= f.maxSize {
		f.evict(now)
	}
	exp := now.Add(replayTTL).Unix()
	f.seen[key] = exp
	f.appendJournal(key, exp)
	return true
}

// evict drops expired entries; if that is not enough, it drops the quarter of
// the entries that expire first (the oldest), so the filter keeps the most
// recent salts rather than forgetting everything at once.
func (f *ReplayFilter) evict(now time.Time) {
	nowU := now.Unix()
	for k, exp := range f.seen {
		if exp <= nowU {
			delete(f.seen, k)
		}
	}
	if len(f.seen) < f.maxSize {
		return
	}
	f.dropOldestQuarter()
}

// dropOldestQuarter drops the quarter of the entries that expire first (at
// least one). Caller holds mu (or owns f).
func (f *ReplayFilter) dropOldestQuarter() {
	exps := make([]int64, 0, len(f.seen))
	for _, exp := range f.seen {
		exps = append(exps, exp)
	}
	slices.Sort(exps)
	cut := exps[len(exps)/4]
	for k, exp := range f.seen {
		if exp <= cut {
			delete(f.seen, k)
		}
	}
	if !f.warned {
		f.warned = true
		slog.Warn("replay filter full: forgetting the oldest logins before 30 days", "entries", f.maxSize,
			"kept_since", time.Unix(cut-int64(replayTTL/time.Second), 0).Format(time.RFC3339))
	}
}
