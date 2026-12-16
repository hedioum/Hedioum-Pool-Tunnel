#!/usr/bin/env bash
# Writes hedioum-manifest.json for the files of one release in DIR, signs it with
# minisign and checks the signature with the public key. The apps install only files
# named in a manifest whose signature verifies with the key built into them.
# Usage: sign-release.sh DIR VERSION SECRET_KEY_FILE [PUBLIC_KEY_FILE]
#   VERSION without "v", e.g. 0.2.0 or 0.2.0-beta.1. The key's password, if it has one,
#   comes from MINISIGN_PASSWORD. CRITICAL=true marks the release as critical.
set -euo pipefail
[ $# -ge 3 ] || { sed -n '2,7p' "$0" >&2; exit 2; }
DIR=$1 VERSION=$2 KEY=$3 PUB=${4:-$(dirname "$0")/../packaging/minisign.pub}
SEMVER='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$'
[[ $VERSION =~ $SEMVER ]] || { echo "not a version: $VERSION" >&2; exit 2; }
case ${CRITICAL:-false} in true | false) ;; *) echo "CRITICAL must be true or false" >&2; exit 2 ;; esac
command -v minisign >/dev/null || { echo "minisign is not installed" >&2; exit 2; }
[ -s "$PUB" ] || { echo "no public key at $PUB" >&2; exit 2; }

# Platform key of each file the build scripts make; anything else is left out.
platform() {
	case $1 in
	"hedioum-$VERSION-android-arm64.apk") echo android-arm64 ;;
	"hedioum-$VERSION-android-armv7.apk") echo android-armv7 ;;
	"hedioum-client-$VERSION-linux-amd64.deb") echo linux-amd64-deb ;;
	"hedioum-client-$VERSION-linux-amd64.rpm") echo linux-amd64-rpm ;;
	"hedioum-client-$VERSION-linux-amd64.tar.gz") echo linux-amd64-tar ;;
	"hedioum-client-$VERSION-linux-arm64.deb") echo linux-arm64-deb ;;
	"hedioum-client-$VERSION-linux-arm64.rpm") echo linux-arm64-rpm ;;
	"hedioum-client-$VERSION-linux-arm64.tar.gz") echo linux-arm64-tar ;;
	"Hedioum-$VERSION.dmg") echo macos-universal ;;
	"hedioum-client-$VERSION-windows-x64-setup.exe") echo windows-x64 ;;
	hedioum-tunnel) echo server-linux-amd64 ;; # installed by the apps over SSH
	hedioum-tunnel-arm64) echo server-linux-arm64 ;;
	hedioum-tunnel-armv7) echo server-linux-armv7 ;;
	esac
}

MAX=$((200 << 20)) # what the apps accept
entries=() seen=" "
for f in "$DIR"/*; do
	[ -f "$f" ] || continue
	name=$(basename "$f")
	key=$(platform "$name")
	[ -n "$key" ] || { echo "not in the manifest: $name"; continue; }
	[[ $name =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad file name: $name" >&2; exit 1; }
	[[ $seen == *" $key "* ]] && { echo "two files for $key" >&2; exit 1; }
	seen+="$key "
	size=$(stat -c %s "$f")
	[ "$size" -gt 0 ] && [ "$size" -le $MAX ] || { echo "$name: size $size is out of range" >&2; exit 1; }
	sum=$(sha256sum "$f" | cut -d' ' -f1)
	entries+=("$(printf '    "%s": {"name": "%s", "sha256": "%s", "size": %s}' "$key" "$name" "$sum" "$size")")
	echo "$key: $name"
done
[ ${#entries[@]} -gt 0 ] || { echo "no release files in $DIR" >&2; exit 1; }

M=$DIR/hedioum-manifest.json
{
	printf '{\n  "version": "%s",\n  "date": "%s",\n  "critical": %s,\n  "assets": {\n' "$VERSION" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${CRITICAL:-false}"
	for i in "${!entries[@]}"; do
		[ "$i" -gt 0 ] && printf ',\n'
		printf '%s' "${entries[$i]}"
	done
	printf '\n  }\n}\n'
} >"$M"
if command -v python3 >/dev/null; then python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$M"; fi
rm -f "$M.minisig"
# The trusted comment names the version; the apps refuse a manifest whose comment differs.
if [ -n "${MINISIGN_PASSWORD:-}" ]; then
	printf '%s\n' "$MINISIGN_PASSWORD" | minisign -S -s "$KEY" -m "$M" -t "hedioum $VERSION" >/dev/null
else
	minisign -S -s "$KEY" -m "$M" -t "hedioum $VERSION" </dev/null >/dev/null
fi
minisign -V -p "$PUB" -m "$M" >/dev/null
echo "signed $M with the key of $PUB"
