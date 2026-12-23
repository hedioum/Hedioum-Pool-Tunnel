package relay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Status is a snapshot of a running relay, written by the daemon for the
// "status" command (which runs in another process).
type Status struct {
	Version   string           `json:"version"`
	Updated   time.Time        `json:"updated"`
	Upstreams []UpstreamStatus `json:"upstreams"`
}

// UpstreamStatus describes one upstream foreign.
type UpstreamStatus struct {
	Name      string           `json:"name"`
	Health    string           `json:"health"` // "ok", "no pipes", "sync failing"
	Pipes     int              `json:"pipes"`  // active pipes to the foreign
	Draining  int              `json:"draining"`
	Mbps      float64          `json:"mbps"`
	BytesUp   uint64           `json:"bytes_up"`   // towards the foreign since the start
	BytesDown uint64           `json:"bytes_down"` // back to the apps
	Streams   int64            `json:"streams"`    // open now
	SyncGen   int64            `json:"sync_gen"`
	LastSync  time.Time        `json:"last_sync,omitzero"`
	SyncError string           `json:"sync_error,omitempty"`
	Users     int              `json:"users"`  // keys the relay accepts for this foreign
	Online    int              `json:"online"` // users with a pipe open
	Endpoints []EndpointStatus `json:"endpoints,omitempty"`
	PerUser   []UserStatus     `json:"per_user,omitempty"`
}

// EndpointStatus is how the last dial of one of the foreign's ports went.
type EndpointStatus struct {
	Mimic  string `json:"mimic"`
	Target string `json:"target"`
	Worked bool   `json:"worked"`
	Reason string `json:"reason,omitempty"`
	RTTms  int64  `json:"rtt_ms,omitempty"`
}

// UserStatus is one user online.
type UserStatus struct {
	Name    string `json:"name"`
	Pipes   int    `json:"pipes"`
	Streams int    `json:"streams"`
}

// PoolStats is what the status needs from an upstream's pool.
type PoolStats struct {
	Active, Draining int
	Mbps             float64
	Endpoints        []EndpointStatus
}

// Snapshot describes the relay now; pool fills in each upstream's pool figures.
func (r *Relay) Snapshot(version string, pool func(name string) PoolStats) Status {
	st := Status{Version: version, Updated: time.Now().UTC()}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.ups {
		online := r.onlineUsersLocked(u)
		us := UpstreamStatus{Name: u.Name, BytesUp: u.bytesUp.Load(), BytesDown: u.bytesDown.Load(), Streams: u.streams.Load(), Online: len(online)}
		u.mu.Lock()
		us.SyncGen, us.LastSync, us.SyncError, us.Users = u.gen, u.lastSync, u.syncErr, len(u.users)
		u.mu.Unlock()
		for name, pipes := range online {
			us.PerUser = append(us.PerUser, UserStatus{Name: name, Pipes: pipes, Streams: r.userOpen[u.Name+"\x00"+name]})
		}
		sort.Slice(us.PerUser, func(i, j int) bool { return us.PerUser[i].Name < us.PerUser[j].Name })
		if pool != nil {
			p := pool(u.Name)
			us.Pipes, us.Draining, us.Mbps, us.Endpoints = p.Active, p.Draining, p.Mbps, p.Endpoints
		}
		switch {
		case us.Pipes == 0:
			us.Health = "no pipes"
		case us.SyncError != "" && time.Since(us.LastSync) > 2*syncEvery:
			us.Health = "sync failing"
		default:
			us.Health = "ok"
		}
		st.Upstreams = append(st.Upstreams, us)
	}
	return st
}

// WriteStatus saves st at path, readable by root only.
func WriteStatus(path string, st Status) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadStatus reads a snapshot WriteStatus saved.
func ReadStatus(path string) (Status, error) {
	var st Status
	b, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}
