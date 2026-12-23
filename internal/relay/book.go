package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
)

// keyHex is a user key as the foreign hands it out: 128 bits in hex.
var keyHex = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// userList is what a relay knows about the users of one upstream: key -> name.
type userList map[string]string

// applySync returns the list after a sync reply. A full reply replaces the list;
// a change list adds or renames the users it names and drops those marked Off.
// Entries without a usable key or name are skipped.
//
// RelayUser.Off is read two ways in the v0.14 notes: "removed, drop the key" (the
// tunproto comment) and "disabled, the foreign refuses with the reason" (the spec).
// Both hold here: in a full list every listed user still authenticates, Off or not,
// so the app reaches the foreign and learns why it is refused; in a change list Off
// removes the key.
func applySync(cur userList, rep tunproto.SyncReply) userList {
	next := userList{}
	if !rep.Full {
		for k, n := range cur {
			next[k] = n
		}
	}
	for _, u := range rep.Users {
		if !keyHex.MatchString(u.Key) || u.Name == "" {
			continue
		}
		k := strings.ToLower(u.Key)
		if u.Off && !rep.Full {
			delete(next, k)
			continue
		}
		next[k] = u.Name
	}
	return next
}

// cacheFile is the last list of one upstream, kept so the relay can start while its
// foreign is down.
type cacheFile struct {
	Gen   int64                `json:"gen"`
	Saved time.Time            `json:"saved"`
	Users []tunproto.RelayUser `json:"users"`
}

// unsafeName matches what must not reach a file name.
var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// cachePath is where the list of upstream alias is kept under dir.
func cachePath(dir, alias string) string {
	return filepath.Join(dir, "relay-users-"+unsafeName.ReplaceAllString(alias, "_")+".json")
}

// saveCache writes the list readable by root only, atomically.
func saveCache(path string, gen int64, list userList) error {
	f := cacheFile{Gen: gen, Saved: time.Now().UTC(), Users: make([]tunproto.RelayUser, 0, len(list))}
	for k, n := range list {
		f.Users = append(f.Users, tunproto.RelayUser{Name: n, Key: k})
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".relay-users-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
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
	return os.Rename(tmp.Name(), path)
}

// loadCache reads a list saveCache wrote. A missing file is no list and no error.
func loadCache(path string) (int64, userList, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	var f cacheFile
	if err := json.Unmarshal(b, &f); err != nil {
		return 0, nil, fmt.Errorf("%s: %w", path, err)
	}
	return f.Gen, applySync(nil, tunproto.SyncReply{Gen: f.Gen, Full: true, Users: f.Users}), nil
}
