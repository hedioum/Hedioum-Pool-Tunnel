package securestream

import (
	"os"
	"sync"
	"time"
)

// replayTTL is how long an accepted salt is remembered, measured on the egress's
// own clock. It does not depend on the client's clock, so the two nodes need no
// clock synchronization.
const replayTTL = 24 * time.Hour

// ReplayFilter remembers recently-accepted client salts so a captured handshake
// cannot be replayed. Entries expire after replayTTL (server-local), and the
// total size is bounded to stay memory-safe under flooding.
type ReplayFilter struct {
	mu      sync.Mutex
	seen    map[string]time.Time // salt key -> expiry
	maxSize int

	journal        *os.File // nil = memory only (see replay_journal.go)
	journalPath    string
	journalRecords int
}

// NewReplayFilter returns a filter bounded to roughly maxSize live entries.
func NewReplayFilter(maxSize int) *ReplayFilter {
	if maxSize <= 0 {
		maxSize = 50000
	}
	return &ReplayFilter{
		seen:    make(map[string]time.Time),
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
	exp := now.Add(replayTTL)
	f.seen[key] = exp
	f.appendJournal(key, exp)
	return true
}

// evict drops expired entries; if that is not enough, it clears the map wholesale
// to enforce the hard size bound (fail-safe against flooding, at the cost of a
// brief replay window for very old salts that are outside the auth window anyway).
func (f *ReplayFilter) evict(now time.Time) {
	for k, exp := range f.seen {
		if now.After(exp) {
			delete(f.seen, k)
		}
	}
	if len(f.seen) >= f.maxSize {
		f.seen = make(map[string]time.Time)
	}
}
