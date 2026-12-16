package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Platform keys of the manifest's assets.
const (
	AndroidARM64   = "android-arm64"
	AndroidARMv7   = "android-armv7"
	LinuxAMD64Deb  = "linux-amd64-deb"
	LinuxAMD64RPM  = "linux-amd64-rpm"
	LinuxAMD64Tar  = "linux-amd64-tar"
	LinuxARM64Deb  = "linux-arm64-deb"
	LinuxARM64RPM  = "linux-arm64-rpm"
	LinuxARM64Tar  = "linux-arm64-tar"
	MacOSUniversal = "macos-universal"
	WindowsX64     = "windows-x64"

	// The server program, which the apps install on a user's server over SSH.
	ServerLinuxAMD64 = "server-linux-amd64"
	ServerLinuxARM64 = "server-linux-arm64"
	ServerLinuxARMv7 = "server-linux-armv7"
)

// Limits on what a manifest may describe and on what is read at all.
const (
	MaxAssetSize = 200 << 20
	maxManifest  = 64 << 10
	maxAssets    = 64
)

// Manifest is hedioum-manifest.json: the release and its files.
type Manifest struct {
	Version  string           `json:"version"`
	Date     time.Time        `json:"date"`
	Critical bool             `json:"critical"`
	Assets   map[string]Asset `json:"assets"`
}

// Asset is one file of the release.
type Asset struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

var (
	semverRE = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-((?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$`)
	nameRE   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	keyRE    = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	hashRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ValidVersion reports whether v is a plain semantic version: X.Y.Z with an optional
// pre-release, no "v" and no build metadata.
func ValidVersion(v string) bool { return len(v) <= 64 && semverRE.MatchString(v) }

// ParseManifest checks everything in a manifest whose signature was verified.
func ParseManifest(b []byte) (Manifest, error) {
	var m Manifest
	if len(b) > maxManifest {
		return m, errors.New("the manifest is too large")
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("damaged manifest: %w", err)
	}
	if !ValidVersion(m.Version) {
		return m, fmt.Errorf("bad version %q in the manifest", m.Version)
	}
	if len(m.Assets) > maxAssets {
		return m, errors.New("too many files in the manifest")
	}
	for k, a := range m.Assets {
		if !keyRE.MatchString(k) {
			return m, fmt.Errorf("bad platform %q in the manifest", k)
		}
		if err := a.check(); err != nil {
			return m, fmt.Errorf("%s: %w", k, err)
		}
	}
	return m, nil
}

func (a Asset) check() error {
	switch {
	case !nameRE.MatchString(a.Name) || strings.Trim(a.Name, ".") == "" || strings.Contains(a.Name, ".."):
		return fmt.Errorf("bad file name %q", a.Name)
	case !hashRE.MatchString(a.SHA256):
		return errors.New("bad checksum")
	case a.Size <= 0 || a.Size > MaxAssetSize:
		return fmt.Errorf("bad size %d", a.Size)
	}
	return nil
}

// Compare orders two valid versions by semantic versioning: -1, 0 or 1. A release comes
// after its pre-releases, and pre-releases compare field by field.
func Compare(a, b string) int {
	ma, mb := semverRE.FindStringSubmatch(a), semverRE.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		panic("update.Compare: invalid version")
	}
	for i := 1; i <= 3; i++ {
		if c := compareNum(ma[i], mb[i]); c != 0 {
			return c
		}
	}
	switch pa, pb := ma[4], mb[4]; {
	case pa == pb:
		return 0
	case pa == "":
		return 1
	case pb == "":
		return -1
	default:
		fa, fb := strings.Split(pa, "."), strings.Split(pb, ".")
		for i := 0; i < len(fa) && i < len(fb); i++ {
			na, ea := strconv.ParseUint(fa[i], 10, 64)
			nb, eb := strconv.ParseUint(fb[i], 10, 64)
			var c int
			switch {
			case ea == nil && eb == nil:
				c = cmpUint(na, nb)
			case ea == nil: // numbers come before words
				c = -1
			case eb == nil:
				c = 1
			default:
				c = strings.Compare(fa[i], fb[i])
			}
			if c != 0 {
				return c
			}
		}
		return cmpUint(uint64(len(fa)), uint64(len(fb)))
	}
}

// Newer reports whether candidate is a valid version above current.
func Newer(candidate, current string) bool {
	return ValidVersion(candidate) && ValidVersion(current) && Compare(candidate, current) > 0
}

func compareNum(a, b string) int {
	// No leading zeros: a longer number is larger.
	if len(a) != len(b) {
		return cmpUint(uint64(len(a)), uint64(len(b)))
	}
	return strings.Compare(a, b)
}

func cmpUint(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
