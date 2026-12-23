package users

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pairing"
)

// Limits are the changes asked for a user; a nil field stays as it is.
type Limits struct {
	Expires    *time.Time `json:"expires,omitempty"` // zero time = never
	QuotaBytes *int64     `json:"quota_bytes,omitempty"`
	MaxDevices *int       `json:"max_devices,omitempty"`
	Disabled   *bool      `json:"disabled,omitempty"`
	// Routes (v0.14): config.RoutesAll ("" = every route), RoutesRelay or RoutesDirect.
	Routes *string `json:"routes,omitempty"`
}

func (l Limits) apply(u *config.User) {
	if l.Expires != nil {
		u.Expires = *l.Expires
	}
	if l.QuotaBytes != nil {
		u.QuotaBytes = *l.QuotaBytes
	}
	if l.MaxDevices != nil {
		u.MaxDevices = *l.MaxDevices
	}
	if l.Disabled != nil {
		u.Disabled = *l.Disabled
	}
	if l.Routes != nil {
		u.Routes = *l.Routes
	}
}

// MaxUsers bounds the user list: every login tries every key.
const MaxUsers = 1000

// ErrNoUser means no user has that name.
var ErrNoUser = errors.New("no such user")

// NewKey returns a fresh 32-hex key.
func NewKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Book is a user list being edited, checked against the master key.
type Book struct {
	Master string
	Users  []config.User
}

// LoadBook reads the users file for a server whose master key is master.
func LoadBook(master string) (*Book, error) {
	list, err := config.LoadUsers()
	if err != nil {
		return nil, err
	}
	return &Book{Master: master, Users: list}, nil
}

// Save writes the book to the users file.
func (b *Book) Save() error { return config.SaveUsers(b.Master, b.Users) }

func (b *Book) find(name string) (int, error) {
	i := config.UserIndex(b.Users, name)
	if i < 0 {
		return -1, fmt.Errorf("%w: %q", ErrNoUser, name)
	}
	return i, nil
}

// Add creates a user with a new key.
func (b *Book) Add(name string, l Limits) (config.User, error) {
	if err := config.ValidUserName(name); err != nil {
		return config.User{}, err
	}
	if config.UserIndex(b.Users, name) >= 0 {
		return config.User{}, fmt.Errorf("user %q already exists", name)
	}
	if len(b.Users) >= MaxUsers {
		return config.User{}, fmt.Errorf("a server holds at most %d users", MaxUsers)
	}
	u := config.User{Name: name, Key: NewKey(), Created: time.Now().UTC().Truncate(time.Second)}
	l.apply(&u)
	b.Users = append(b.Users, u)
	return u, config.ValidateUsers(b.Master, b.Users)
}

// Set changes a user's limits.
func (b *Book) Set(name string, l Limits) (config.User, error) {
	i, err := b.find(name)
	if err != nil {
		return config.User{}, err
	}
	l.apply(&b.Users[i])
	return b.Users[i], config.ValidateUsers(b.Master, b.Users)
}

// Remove deletes a user.
func (b *Book) Remove(name string) error {
	i, err := b.find(name)
	if err != nil {
		return err
	}
	b.Users = append(b.Users[:i], b.Users[i+1:]...)
	return nil
}

// ResetKey gives a user a new key: the old token stops working.
func (b *Book) ResetKey(name string) (config.User, error) {
	i, err := b.find(name)
	if err != nil {
		return config.User{}, err
	}
	b.Users[i].Key = NewKey()
	return b.Users[i], config.ValidateUsers(b.Master, b.Users)
}

// ResetUsage asks the running server to set a user's traffic back to zero.
func (b *Book) ResetUsage(name string) (config.User, error) {
	i, err := b.find(name)
	if err != nil {
		return config.User{}, err
	}
	b.Users[i].UsageReset = time.Now().UTC()
	return b.Users[i], nil
}

// Admin requests ride StreamAdmin; only the owner's key may send them.
type AdminRequest struct {
	Op     string `json:"op"` // list | add | set | remove | reset_key | reset_usage, or a server op (serverops.go)
	Name   string `json:"name,omitempty"`
	Limits Limits `json:"limits,omitzero"`
	// Version is the release a server_update installs ("0.14.0", no "v").
	Version string `json:"version,omitempty"`
	// Target is the server a server op is meant for: "" or "self", the server that
	// answers. A relay may later pass "foreign" on; a server refuses targets it does
	// not know (ServerCodeUnsupported) rather than act on itself.
	Target string `json:"target,omitempty"`
}

// UserInfo is one user as the owner sees it.
type UserInfo struct {
	config.User
	Used     int64     `json:"used"`
	LastSeen time.Time `json:"last_seen,omitzero"`
	Online   int       `json:"online"`
	State    Status    `json:"state"`
	// TokenRoutes (v0.14) are the routes the user's token names (see TokenFor), so an
	// app that hands a user's token on can put them in. Its own JSON name: the
	// embedded User already has "routes".
	TokenRoutes []pairing.Route `json:"token_routes,omitempty"`
}

// AdminReply answers an AdminRequest.
type AdminReply struct {
	Error string     `json:"error,omitempty"`
	Users []UserInfo `json:"users,omitempty"` // list
	User  *UserInfo  `json:"user,omitempty"`  // add, set, reset_key
	// The server ops: a code for the app (ServerCode...) and the server's state.
	Code   string      `json:"code,omitempty"`
	Server *ServerInfo `json:"server,omitempty"`
}

// Info describes a configured user with what the manager knows of it.
func (m *Manager) Info(u config.User) UserInfo {
	us := m.UsageOf(u.Name)
	info := UserInfo{User: u, Used: us.Up + us.Down, LastSeen: us.LastSeen, Online: us.Online, State: OK}
	m.mu.Lock()
	info.TokenRoutes = RoutesFor(u, m.direct.Load(), m.relayList)
	if mu := m.users[u.Key]; mu != nil {
		info.State = m.stateLocked(mu, time.Now())
	}
	m.mu.Unlock()
	return info
}
