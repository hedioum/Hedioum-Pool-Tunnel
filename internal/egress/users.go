package egress

import (
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/tunproto"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/users"
)

// accounts is the book of users (nil in tests that build no daemon: every pipe is
// the owner's).
var accounts *users.Manager

// usagePath keeps each user's traffic across restarts, next to the users file (the
// one place besides the certificates the sandboxed daemon may write, and inside the
// Docker volume).
func usagePath() string { return filepath.Join(config.UsersDir(), "usage.json") }

// masterKey is the owner's key (the config's auth_token).
var masterKey string

// usersPoll is how often the users file is checked: the CLI edits the file, and the
// running server picks the users up without a restart or a dropped pipe.
var usersPoll = 3 * time.Second

// adminMu serialises the config edits of the admin streams.
var adminMu sync.Mutex

// watchUsers reloads the user list whenever the users file changes (the CLI edits it).
func watchUsers(path string) {
	var last time.Time
	if fi, err := os.Stat(path); err == nil {
		last = fi.ModTime()
	}
	for range time.Tick(usersPoll) {
		fi, err := os.Stat(path)
		if err != nil || fi.ModTime().Equal(last) {
			continue
		}
		last = fi.ModTime()
		reloadUsers()
	}
}

func reloadUsers() {
	list, err := config.LoadUsers()
	if err == nil {
		err = config.ValidateUsers(masterKey, list)
	}
	if err != nil {
		slog.Warn("the users file changed but cannot be used; users unchanged", "err", err)
		return
	}
	accounts.Update(list)
	slog.Info("users reloaded", "count", len(list))
}

// handleAdminStream answers one user-management request from the owner. The caller
// has checked that the pipe uses the owner's key.
func handleAdminStream(stream net.Conn) {
	_ = stream.SetDeadline(time.Now().Add(20 * time.Second))
	var req users.AdminRequest
	if err := tunproto.ReadJSON(stream, &req); err != nil {
		return
	}
	if users.IsServerOp(req.Op) {
		answerServerOp(stream, req)
		return
	}
	reply := adminDo(req)
	_ = tunproto.WriteJSON(stream, reply)
}

func adminDo(req users.AdminRequest) users.AdminReply {
	adminMu.Lock()
	defer adminMu.Unlock()
	if accounts == nil {
		return users.AdminReply{Error: "this server keeps no users"}
	}
	book, err := users.LoadBook(masterKey)
	if err != nil {
		return users.AdminReply{Error: "cannot read the users file"}
	}
	book.Relays = accounts.Relays()
	var u config.User
	switch req.Op {
	case "list":
		out := users.AdminReply{Users: []users.UserInfo{}}
		for _, r := range book.Relays {
			out.Relays = append(out.Relays, r.Name)
		}
		for _, cu := range book.Users {
			out.Users = append(out.Users, accounts.Info(cu))
		}
		return out
	case "add":
		u, err = book.Add(req.Name, req.Limits)
	case "set":
		u, err = book.Set(req.Name, req.Limits)
	case "reset_key":
		u, err = book.ResetKey(req.Name)
	case "remove":
		err = book.Remove(req.Name)
	case "reset_usage":
		u, err = book.ResetUsage(req.Name)
	default:
		err = errors.New("unknown request")
	}
	if err == nil {
		err = book.Save()
	}
	if err != nil {
		return users.AdminReply{Error: err.Error()}
	}
	accounts.Update(book.Users)
	slog.Info("users changed by the owner", "op", req.Op, "user", req.Name)
	out := users.AdminReply{}
	if req.Op != "remove" {
		info := accounts.Info(u)
		out.User = &info
	}
	return out
}
