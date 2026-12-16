package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// User is one person allowed on a foreign with a key of their own. The users live
// in their own file next to the configuration (UsersPath), which the running server
// may write; the configuration itself stays read-only to it. The config's
// auth_token stays the owner's (and the hubs') key and the only seed of the
// server's persona, so adding or removing a user never changes how the server looks.
type User struct {
	Name    string    `json:"name"`
	Key     string    `json:"key"` // 32 hex, the auth key of the user's pairing token
	Created time.Time `json:"created"`
	// Disabled users still authenticate, then every stream is refused with a reason
	// the app shows. A removed user is a stranger (decoy).
	Disabled bool `json:"disabled,omitempty"`
	// Expires is when the user stops working (zero = never).
	Expires time.Time `json:"expires,omitzero"`
	// QuotaBytes is the traffic allowed, both ways together (0 = unlimited).
	QuotaBytes int64 `json:"quota_bytes,omitempty"`
	// MaxDevices is how many addresses may use the user at once (0 = unlimited).
	MaxDevices int `json:"max_devices,omitempty"`
	// UsageReset, when later than the server's last reset, sets the user's traffic
	// back to zero (the running server owns the counters; this asks it to).
	UsageReset time.Time `json:"usage_reset,omitzero"`
}

type userFile struct {
	Users []User `json:"users"`
}

// UsersDir holds the users file and their usage; the running server may write it.
func UsersDir() string { return filepath.Join(filepath.Dir(configPath()), "users") }

// UsersPath is the users file.
func UsersPath() string { return filepath.Join(UsersDir(), "users.json") }

// LoadUsers reads the users file; a missing file is no users.
func LoadUsers() ([]User, error) {
	b, err := os.ReadFile(UsersPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f userFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", UsersPath(), err)
	}
	return f.Users, nil
}

// SaveUsers checks the list against the master key and writes it atomically.
func SaveUsers(master string, list []User) error {
	if err := ValidateUsers(master, list); err != nil {
		return fmt.Errorf("not saved: %w", err)
	}
	if list == nil {
		list = []User{}
	}
	b, err := json.MarshalIndent(userFile{Users: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(UsersDir(), 0o700); err != nil {
		return err
	}
	return writeAtomic(UsersPath(), b, 0o600)
}

var (
	userNameForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	userKeyForm  = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

// ValidUserName reports why name cannot name a user, or nil.
func ValidUserName(name string) error {
	if !userNameForm.MatchString(name) {
		return fmt.Errorf("user name %q: use 1-32 letters, digits, '.', '_' or '-', starting with a letter or digit", name)
	}
	return nil
}

// ValidateUsers checks names, keys (none may equal the master key) and limits.
func ValidateUsers(master string, list []User) error {
	names := map[string]bool{}
	keys := map[string]bool{strings.ToLower(master): true}
	for _, u := range list {
		if err := ValidUserName(u.Name); err != nil {
			return err
		}
		if names[strings.ToLower(u.Name)] {
			return fmt.Errorf("user %q appears twice", u.Name)
		}
		names[strings.ToLower(u.Name)] = true
		if !userKeyForm.MatchString(u.Key) {
			return fmt.Errorf("user %q: the key must be 32 lower-case hex characters", u.Name)
		}
		if keys[u.Key] {
			return fmt.Errorf("user %q: the key is already in use", u.Name)
		}
		keys[u.Key] = true
		if u.QuotaBytes < 0 || u.MaxDevices < 0 {
			return fmt.Errorf("user %q: limits cannot be negative", u.Name)
		}
	}
	return nil
}

// UserIndex returns the index of the user called name (any case), or -1.
func UserIndex(list []User, name string) int {
	for i, u := range list {
		if strings.EqualFold(u.Name, name) {
			return i
		}
	}
	return -1
}

// OverridePath points the configuration, and the users next to it, at path until
// restore is called. For tests in other packages.
func OverridePath(path string) (restore func()) {
	old := configPath
	configPath = func() string { return path }
	return func() { configPath = old }
}
