package serveradmin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/sysutil"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// The helper's units. The path unit starts the service whenever the daemon leaves a
// request; the service runs as root outside the daemon's sandbox, because it replaces
// the program and restarts the daemon. It acts only on what it checks itself.
const (
	PathUnitText = `[Unit]
Description=Hedioum: wait for an update or restart the owner asks for

[Path]
PathExists=/var/lib/hedioum/admin/request.json

[Install]
WantedBy=paths.target
`
	ServiceUnitText = `[Unit]
Description=Hedioum: carry out an update or restart the owner asked for
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
Type=oneshot
ExecStart=/usr/local/bin/hedioum-tunnel admin-helper
TimeoutStartSec=15min
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
`
)

// releaseBase and releaseTransport are where releases come from: GitHub, unless the
// e2e build points them at a test release on the machine itself.
var (
	releaseBase      = ""
	releaseTransport http.RoundTripper
)

// NewHelper is the helper of the installed server, for the program of release version.
func NewHelper(version string) *Helper {
	return &Helper{
		L: Default, Version: strings.TrimPrefix(version, "v"),
		Now: time.Now, Sleep: time.Sleep,
		Run: func(name string, args ...string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			return exec.CommandContext(ctx, name, args...).Run()
		},
		Listening: sysutil.ListeningNow,
		Healthy:   sysutil.WaitHealthy,
		Fetch:     fetchRelease,
		Check:     checkProgram,
	}
}

// assetKey is the manifest's name of the server program for this machine.
func assetKey() (string, error) {
	switch runtime.GOARCH {
	case "amd64":
		return update.ServerLinuxAMD64, nil
	case "arm64":
		return update.ServerLinuxARM64, nil
	case "arm": // the releases are built with GOARM=7
		return update.ServerLinuxARMv7, nil
	}
	return "", fmt.Errorf("no release program for %s", runtime.GOARCH)
}

// fetchRelease downloads the program of release version, checked as the apps check
// their own updates: the manifest's signature with the release key built into this
// program, the manifest's version, then the file's size and hash.
func fetchRelease(ctx context.Context, version, dir string) (string, error) {
	if update.PublicKey == "" {
		return "", errors.New("this program carries no release key")
	}
	key, err := update.ParseKey(update.PublicKey)
	if err != nil {
		return "", err
	}
	name, err := assetKey()
	if err != nil {
		return "", err
	}
	src := update.Source{Key: key, Client: &http.Client{Transport: releaseTransport}, Base: releaseBase}
	m, err := src.Release(ctx, version)
	if err != nil {
		return "", err
	}
	return src.Download(ctx, m, name, dir, nil)
}

// checkProgram runs "version" of the downloaded program: it must start on this machine
// and be the release asked for.
func checkProgram(ctx context.Context, path, version string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return err
	}
	f := strings.Fields(string(out))
	if len(f) < 2 || f[0] != "hedioum-tunnel" || strings.TrimPrefix(f[1], "v") != version {
		return fmt.Errorf("it says %q", strings.TrimSpace(string(out)))
	}
	return nil
}
