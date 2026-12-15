package mimic

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Compat decides whether the server still waits for hubs of v0.11 and older.
//
// A current hub sends everything the server needs to tell it from a stranger in
// its first flight: on SSH its salt and auth frame together with its banner, on
// TLS a keyed mark in the ClientHello's session ID. The server can then answer a
// stranger with the timing of the real service (sshd sends its KEXINIT at once,
// Dovecot greets at once). An older hub sends its salt only after the server's
// banner arrived, and its TLS auth record without a mark, so for it the server
// must wait a little before treating a silent peer as a stranger (the "grace").
//
// The grace is kept while an older hub has authenticated within the last 7 days
// ("auto", the default), so it ends by itself a week after the last old hub was
// updated. The first start of this version counts as such an authentication,
// because the server cannot know yet. "on" keeps the grace, "off" drops it at
// once (when every hub is known to be current).
type Compat struct {
	mode string // "auto" | "on" | "off"
	path string // where the last legacy authentication is kept ("" = memory)

	mu         sync.Mutex
	lastLegacy time.Time
	lastSaved  time.Time
	now        func() time.Time
}

// legacyWindow is how long after the last legacy authentication the grace stays.
const legacyWindow = 7 * 24 * time.Hour

// NewCompat returns the compatibility state for mode, persisted at path.
func NewCompat(mode, path string) *Compat {
	c := &Compat{mode: mode, path: path, now: time.Now}
	if c.mode == "" {
		c.mode = "auto"
	}
	c.lastLegacy = c.now()
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			if sec, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
				c.lastLegacy = time.Unix(sec, 0)
				c.lastSaved = c.now()
				return c
			}
		}
		c.save()
	}
	return c
}

// Grace reports whether silent peers get the legacy grace before being treated
// as strangers. A nil Compat keeps the grace (the safe default).
func (c *Compat) Grace() bool {
	if c == nil {
		return true
	}
	switch c.mode {
	case "on":
		return true
	case "off":
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now().Sub(c.lastLegacy) < legacyWindow
}

// SawLegacy records that a hub of the older kind authenticated now.
func (c *Compat) SawLegacy() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.lastLegacy = c.now()
	save := c.path != "" && c.now().Sub(c.lastSaved) > time.Hour
	c.mu.Unlock()
	if save {
		c.save()
	}
}

func (c *Compat) save() {
	c.mu.Lock()
	data := strconv.FormatInt(c.lastLegacy.Unix(), 10) + "\n"
	c.lastSaved = c.now()
	c.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(c.path), 0700); err != nil {
		return
	}
	tmp := c.path + ".tmp"
	if os.WriteFile(tmp, []byte(data), 0600) == nil {
		_ = os.Rename(tmp, c.path)
	}
}
