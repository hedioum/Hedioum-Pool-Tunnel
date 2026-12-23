package users

import "time"

// The server ops of StreamAdmin (servers after v0.13.1): the owner's app updates or
// restarts the server through the tunnel, without an SSH login. A server without them
// answers "unknown request" (v0.13.x) or closes the stream (older); the app then
// falls back to SSH.
const (
	OpServer        = "server"         // what the server runs and what it can do
	OpServerRestart = "server_restart" // restart the daemon, changing nothing
	OpServerUpdate  = "server_update"  // install the signed release Version
	OpServerConfirm = "server_confirm" // keep the update that is running now
)

// Codes of a refused server op.
const (
	ServerCodeUnsupported = "unsupported" // this server cannot do it through the tunnel
	ServerCodeBusy        = "busy"        // another change runs or ran a moment ago
	ServerCodeBadRequest  = "bad_request" // not a release this server may install
	ServerCodeNotNewer    = "not_newer"   // the server runs that release or a newer one
)

// TargetSelf is the server that answers the op.
const TargetSelf = "self"

// IsServerOp tells the server ops apart from the user ops.
func IsServerOp(op string) bool {
	switch op {
	case OpServer, OpServerRestart, OpServerUpdate, OpServerConfirm:
		return true
	}
	return false
}

// ServerInfo is the server's answer to every server op.
type ServerInfo struct {
	// Which server answers: the app's peer need not be the foreign server (a relay
	// may stand between). Role is "foreign" for the exit server; ID is a stable name
	// derived from its owner key, the same for every app of that owner.
	Role    string `json:"role"`
	ID      string `json:"id,omitempty"`
	Target  string `json:"target"`  // what the op was for: "self"
	Version string `json:"version"` // the release it runs, without "v"
	// Boot changes at every start of the daemon: a restart shows as a new one.
	Boot    string     `json:"boot"`
	Restart bool       `json:"restart,omitempty"` // it can restart through the tunnel
	Update  bool       `json:"update,omitempty"`  // it can update through the tunnel
	Job     *ServerJob `json:"job,omitempty"`     // the last change asked for
}

// ServerJob is a change the owner asked for, as far as it went.
type ServerJob struct {
	ID      string    `json:"id"`
	Action  string    `json:"action"` // restart | update | confirm
	Version string    `json:"version,omitempty"`
	State   string    `json:"state"`
	Error   string    `json:"error,omitempty"`
	Time    time.Time `json:"time"`
}

// The states of a ServerJob.
const (
	JobQueued    = "queued"    // asked for; the helper has not picked it up yet
	JobRunning   = "running"   // the helper works on it
	JobInstalled = "installed" // the new release runs; it is undone unless confirmed
	JobDone      = "done"      // finished and kept
	JobFailed    = "failed"    // nothing changed
	JobReverted  = "reverted"  // the server went back to the release it ran before
)
