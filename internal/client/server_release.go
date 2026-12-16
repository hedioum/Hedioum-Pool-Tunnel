package client

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/update"
)

// serverBinary is the server program a setup or an update installs: where the server
// downloads it from, and the SHA-256 it must have.
type serverBinary struct {
	version string
	url     string
	sum     string
}

// serverKeys are the manifest's names of the server program, by `uname -m`.
var serverKeys = map[string]string{
	"x86_64":  update.ServerLinuxAMD64,
	"aarch64": update.ServerLinuxARM64,
	"armv7l":  update.ServerLinuxARMv7,
}

// ownServerRelease reports whether this app installs the server of its own release,
// checked with the signed manifest of that release. A build without the release key
// installs the pinned one.
func ownServerRelease() bool { return update.PublicKey != "" && update.ValidVersion(Version) }

// targetServerVersion is the version a server is brought to.
func targetServerVersion() string {
	if ownServerRelease() {
		return Version
	}
	return serverVersion
}

// pinnedServer is the program pinned in this file, for builds without the release key
// and for versions that were never released (development builds).
func pinnedServer(arch string) (serverBinary, bool) {
	a, ok := serverAssets[arch]
	return serverBinary{version: serverVersion, url: serverRelease + a[0], sum: a[1]}, ok
}

// fetchManifest runs on the server, which reaches GitHub in any case to download the
// program: it fetches the release's manifest and signature and prints them, for this app
// to check. The app itself never contacts GitHub for a setup.
// BASE is set in front of it.
const fetchManifest = `set -u
t=$(mktemp -d) || exit 1
trap 'rm -rf "$t"' EXIT
get() {
	if command -v curl >/dev/null; then
		curl -fsSL --retry 2 --connect-timeout 15 --max-time 60 -o "$2" "$1" </dev/null
		case $? in 0) return 0 ;; 22) return 2 ;; *) return 1 ;; esac
	fi
	wget -q -T 30 -O "$2" "$1" </dev/null
	case $? in 0) return 0 ;; 8) return 2 ;; *) return 1 ;; esac
}
get "${BASE}hedioum-manifest.json" "$t/m"; r=$?
[ $r -eq 2 ] && { echo missing; exit 0; }
[ $r -ne 0 ] && { echo offline; exit 0; }
get "${BASE}hedioum-manifest.json.minisig" "$t/s" || { echo nosignature; exit 0; }
printf 'manifest %s\n' "$(head -c 65537 "$t/m" | base64 | tr -d '\n')"
printf 'signature %s\n' "$(head -c 4097 "$t/s" | base64 | tr -d '\n')"
`

// errNotReleased: the release of this app's version has no manifest.
var errNotReleased = errors.New("this version was not released")

// serverBinaryFor finds the program for a server with processor arch: the one of this
// app's own release, checked as an update of the app is (signature, then version, then
// the file's hash on the server). Only a build without the release key, or a version
// that was never released, falls back to the pinned program; a manifest that does not
// verify always stops the setup.
func (s *server) serverBinaryFor(arch string) (serverBinary, error) {
	pinned, known := pinnedServer(arch)
	if !known {
		return serverBinary{}, coded(CodeUnsupported, fmt.Errorf("processor %s", arch))
	}
	if !ownServerRelease() {
		return pinned, nil
	}
	key, err := update.ParseKey(update.PublicKey)
	if err != nil {
		return serverBinary{}, err
	}
	base := update.Source{}.VersionURL(Version)
	// base is a constant URL and a checked version: nothing to quote.
	out, err := s.run(2*time.Minute, false, "BASE='"+base+"'\n"+fetchManifest)
	if err != nil {
		return serverBinary{}, fmt.Errorf("the server could not fetch the release's manifest: %w", err)
	}
	b, err := checkServerManifest(out, key, base, Version, arch)
	if errors.Is(err, errNotReleased) {
		slog.Info("this version has no release; installing the pinned server", "version", Version, "pinned", serverVersion)
		return pinned, nil
	}
	return b, err
}

// checkServerManifest reads what fetchManifest printed and checks it with key.
func checkServerManifest(out string, key update.Key, base, version, arch string) (serverBinary, error) {
	var body, sig []byte
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 1 && f[0] == "missing":
			return serverBinary{}, errNotReleased
		case len(f) == 1 && f[0] == "offline":
			return serverBinary{}, errors.New("the server cannot reach GitHub to download Hedioum")
		case len(f) == 1 && f[0] == "nosignature":
			return serverBinary{}, errors.New("the release's manifest has no signature")
		case len(f) == 2 && f[0] == "manifest":
			body = decoded(f[1])
		case len(f) == 2 && f[0] == "signature":
			sig = decoded(f[1])
		}
	}
	if body == nil || sig == nil {
		return serverBinary{}, errors.New("the server did not return the release's manifest")
	}
	m, err := key.Manifest(body, sig)
	if err != nil {
		return serverBinary{}, fmt.Errorf("the release's manifest does not verify: %w", err)
	}
	if m.Version != version {
		return serverBinary{}, fmt.Errorf("the manifest is of %s, not %s", m.Version, version)
	}
	name, ok := serverKeys[arch]
	if !ok {
		return serverBinary{}, coded(CodeUnsupported, fmt.Errorf("processor %s", arch))
	}
	a, ok := m.Assets[name]
	if !ok {
		return serverBinary{}, coded(CodeUnsupported, fmt.Errorf("the release has no server program for %s", arch))
	}
	// The name and the hash were checked by the manifest's rules: plain characters only,
	// safe inside the script's quotes.
	return serverBinary{version: m.Version, url: base + a.Name, sum: a.SHA256}, nil
}

func decoded(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}
