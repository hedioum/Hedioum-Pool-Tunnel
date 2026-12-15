package securestream

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// A replay journal keeps the accepted salts across restarts, so restarting the
// foreign does not reopen a 24 h window for replaying a recorded handshake. It is
// an append-only file of fixed records (16-byte salt hash, 8-byte expiry in Unix
// seconds): each accepted salt is appended before the handshake completes, so
// it survives a crash or SIGKILL, and the file is compacted on open. Nothing on
// the wire changes.
const journalRecord = 16 + 8

// OpenReplayFilter returns a filter that loads the unexpired salts of the
// journal at path and appends every newly accepted salt to it. On any file
// error it returns a memory-only filter together with the error, so the caller
// can log it and carry on.
func OpenReplayFilter(path string, maxSize int) (*ReplayFilter, error) {
	f := NewReplayFilter(maxSize)
	now := time.Now()
	if err := f.load(path, now); err != nil && !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	if err := f.compact(path, now); err != nil {
		return f, err
	}
	jf, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return f, err
	}
	f.journal = jf
	f.journalPath = path
	return f, nil
}

func (f *ReplayFilter) load(path string, now time.Time) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	r := bufio.NewReader(file)
	rec := make([]byte, journalRecord)
	for {
		if _, err := io.ReadFull(r, rec); err != nil {
			return nil // EOF, or a torn last record from a crash: ignore it
		}
		exp := time.Unix(int64(binary.BigEndian.Uint64(rec[16:])), 0)
		if exp.After(now) && len(f.seen) < f.maxSize {
			f.seen[string(rec[:16])] = exp
		}
	}
}

// compact rewrites the journal with the live entries only (atomic rename).
func (f *ReplayFilter) compact(path string, now time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".replay-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := bufio.NewWriter(tmp)
	rec := make([]byte, journalRecord)
	for k, exp := range f.seen {
		if !exp.After(now) {
			continue
		}
		copy(rec, k)
		binary.BigEndian.PutUint64(rec[16:], uint64(exp.Unix()))
		if _, err := w.Write(rec); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	f.journalRecords = len(f.seen)
	return nil
}

// appendJournal records one accepted salt. Caller holds f.mu.
func (f *ReplayFilter) appendJournal(key string, exp time.Time) {
	if f.journal == nil {
		return
	}
	var rec [journalRecord]byte
	copy(rec[:], key)
	binary.BigEndian.PutUint64(rec[16:], uint64(exp.Unix()))
	if _, err := f.journal.Write(rec[:]); err != nil {
		return
	}
	f.journalRecords++
	// Bound the file: once it holds far more records than live entries, rewrite.
	if f.journalRecords > 4*len(f.seen)+1024 {
		f.journal.Close()
		f.journal = nil
		if f.compact(f.journalPath, time.Now()) == nil {
			if jf, err := os.OpenFile(f.journalPath, os.O_WRONLY|os.O_APPEND, 0600); err == nil {
				f.journal = jf
			}
		}
	}
}

// Close closes the journal file (the filter keeps working in memory).
func (f *ReplayFilter) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.journal == nil {
		return nil
	}
	err := f.journal.Close()
	f.journal = nil
	return err
}

// saltKey is the map and journal key of a salt: the first 16 bytes of its
// SHA-256 (fixed size; salts are high-entropy, so collisions do not matter).
func saltKey(salt []byte) string {
	h := sha256.Sum256(salt)
	return string(h[:16])
}
