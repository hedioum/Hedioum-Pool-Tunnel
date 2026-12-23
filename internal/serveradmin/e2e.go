//go:build e2e

package serveradmin

import (
	"net/http"
	"os"
	"strings"
	"time"
)

// The container test of an update through the tunnel serves a release signed with a
// test key from a folder on the server: e2eRelease holds that folder's file:// URL.
// Only the e2e build reads it; a released program always fetches from GitHub.
const e2eRelease = "/etc/hedioum/e2e-release"

func init() {
	b, err := os.ReadFile(e2eRelease)
	if err != nil {
		return
	}
	t := &http.Transport{}
	t.RegisterProtocol("file", http.NewFileTransport(http.Dir("/")))
	releaseBase, releaseTransport = strings.TrimSpace(string(b)), t
	// The test waits for the pause and the undo timer; it need not wait minutes.
	Pause, failedPause, ConfirmWindow = 30*time.Second, 5*time.Second, 45*time.Second
}
