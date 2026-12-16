#!/usr/bin/env bash
# Sets the one version of the server and every client.
#
#   scripts/set-version.sh X.Y.Z[-pre]   write it everywhere (see below)
#   scripts/set-version.sh --check       fail if any place disagrees with VERSION
#
# VERSION at the top of the repository is the source. The build scripts read it
# (scripts/build-linux.sh, apps/macos/build.sh, apps/mobile/build-go.sh and build-apk.sh,
# .github/workflows/windows.yml and release.yml). This script writes the places that
# cannot read a file:
#   - internal/client/helper.go   the client's Version when built without -ldflags
#   - apps/mobile/pubspec.yaml    version and build number; the build number is Android's
#                                 versionCode, one higher at each new version
#   - cmd/hedioum/main.go         the server's AppVersion ("v" + version), which the
#                                 server's self-update compares with the latest release
#   - README.md, README.fa.md,    the download buttons and per-file download counts: every
#     README.ru.md, README.zh.md  line with a /releases/download/vX.Y.Z/ link names the
#                                 release and its files. Only a release (no -pre part)
#                                 moves them: during a pre-release they keep pointing at
#                                 the last release, so the buttons always work. Push the
#                                 tag soon after the commit: until the release is
#                                 published, the new links do not exist yet.
#
# The server's version only ever goes up: servers on v0.11.1 never "update" to a lower
# number. A version below the server's current one is written for the clients only, with
# a warning, until the release number is chosen.
#
# Nothing else needs it: the apps install the server of their own release, checked with
# its signed manifest; the pin in internal/client/provision.go is only a fallback
# (docs/RELEASING.md).
set -euo pipefail
cd "$(dirname "$0")/.."

SEMVER='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$'
HELPER=internal/client/helper.go
PUBSPEC=apps/mobile/pubspec.yaml
SERVER=cmd/hedioum/main.go

helper_version() { sed -n 's/^var Version = "\(.*\)"$/\1/p' "$HELPER"; }
pubspec_version() { sed -n 's/^version: \([^+]*\)+[0-9]*$/\1/p' "$PUBSPEC"; }
pubspec_build() { sed -n 's/^version: [^+]*+\([0-9]*\)$/\1/p' "$PUBSPEC"; }
server_version() { sed -n 's/^const AppVersion = "v\(.*\)"$/\1/p' "$SERVER"; }
READMES="README.md README.fa.md README.ru.md README.zh.md"
DOWNLOADS='/releases/download/v|/Hedioum-Pool-Tunnel/v[0-9]'
# readme_versions: every X.Y.Z on the READMEs' download lines (the tag and the file
# names), one per line; one line when they all agree.
# shellcheck disable=SC2086 # READMES is a list of names without spaces
readme_versions() { grep -hE "$DOWNLOADS" $READMES | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | sort -u || true; }

# newer A B: whether A is a higher version than B (semver precedence, numeric parts
# compared as numbers; a pre-release is below its release).
newer() {
	local a=$1 b=$2
	[ "$a" = "$b" ] && return 1
	local ac=${a%%-*} bc=${b%%-*} ap= bp=
	[ "$ac" != "$a" ] && ap=${a#*-}
	[ "$bc" != "$b" ] && bp=${b#*-}
	local i x y
	IFS=. read -r -a x <<<"$ac"
	IFS=. read -r -a y <<<"$bc"
	for i in 0 1 2; do
		((10#${x[i]} > 10#${y[i]})) && return 0
		((10#${x[i]} < 10#${y[i]})) && return 1
	done
	[ -z "$ap" ] && [ -n "$bp" ] && return 0
	[ -n "$ap" ] && [ -z "$bp" ] && return 1
	IFS=. read -r -a x <<<"$ap"
	IFS=. read -r -a y <<<"$bp"
	for ((i = 0; i < ${#x[@]} || i < ${#y[@]}; i++)); do
		[ $i -ge ${#x[@]} ] && return 1
		[ $i -ge ${#y[@]} ] && return 0
		[ "${x[i]}" = "${y[i]}" ] && continue
		if [[ ${x[i]} =~ ^[0-9]+$ && ${y[i]} =~ ^[0-9]+$ ]]; then
			((10#${x[i]} > 10#${y[i]})) && return 0 || return 1
		fi
		[[ ${x[i]} =~ ^[0-9]+$ ]] && return 1 # numbers sort below words
		[[ ${y[i]} =~ ^[0-9]+$ ]] && return 0
		[[ ${x[i]} > ${y[i]} ]] && return 0 || return 1
	done
	return 1
}

check() {
	local v bad=0
	v=$(tr -d '[:space:]' <VERSION)
	[[ $v =~ $SEMVER ]] || { echo "VERSION: not a version: $v" >&2; exit 1; }
	[ "$(helper_version)" = "$v" ] || { echo "$HELPER: $(helper_version), VERSION: $v" >&2; bad=1; }
	[ "$(pubspec_version)" = "$v" ] || { echo "$PUBSPEC: $(pubspec_version), VERSION: $v" >&2; bad=1; }
	local b; b=$(pubspec_build)
	[[ $b =~ ^[0-9]+$ ]] && ((b >= 1 && b < 1000)) || { echo "$PUBSPEC: build number $b must be 1..999" >&2; bad=1; }
	local f r
	for f in $READMES; do
		grep -qE "$DOWNLOADS" "$f" || { echo "$f: no download links" >&2; bad=1; }
	done
	r=$(readme_versions)
	if [ -z "$r" ] || [ "$(printf '%s\n' "$r" | wc -l)" -ne 1 ]; then
		echo "READMEs: the download links name more than one version (or none): $(echo $r)" >&2
		bad=1
	elif [ "$r" != "$v" ]; then
		if [ "${v%%-*}" != "$v" ]; then
			echo "note: the READMEs' downloads stay at $r until a release (no -pre part)" >&2
		else
			echo "READMEs: downloads for $r, VERSION: $v" >&2
			bad=1
		fi
	fi
	local s; s=$(server_version)
	if [ "$s" != "$v" ]; then
		if newer "$v" "$s"; then
			echo "$SERVER: v$s, VERSION: $v" >&2
			bad=1
		else
			echo "note: the server stays at v$s until the release number is above it" >&2
		fi
	fi
	return $bad
}

if [ "${1:-}" = "--check" ]; then
	check && echo "version $(tr -d '[:space:]' <VERSION): every place agrees"
	exit
fi

V=${1:-}
[ $# -eq 1 ] && [[ $V =~ $SEMVER ]] || {
	echo "usage: $0 X.Y.Z[-pre] | --check" >&2
	exit 2
}

old=$(pubspec_version)
build=$(pubspec_build)
[[ $build =~ ^[0-9]+$ ]] || { echo "$PUBSPEC: no build number" >&2; exit 1; }
if [ "$old" != "$V" ]; then
	build=$((build + 1))
fi
# Flutter adds 1000 per ABI to the build number for split APKs; above 999 they overlap.
((build < 1000)) || { echo "the build number would reach $build; see the comment above" >&2; exit 1; }

# rewrite FILE SED-SCRIPT: GNU and BSD (macOS) sed differ in -i, so through a copy.
rewrite() {
	sed "$2" "$1" >"$1.tmp" && cat "$1.tmp" >"$1" && rm -f "$1.tmp"
}

rewrite "$HELPER" "s/^var Version = \".*\"$/var Version = \"$V\"/"
rewrite "$PUBSPEC" "s/^version: .*$/version: $V+$build/"
s=$(server_version)
if [ "$s" = "$V" ] || newer "$V" "$s"; then
	rewrite "$SERVER" "s/^const AppVersion = \"v.*\"$/const AppVersion = \"v$V\"/"
else
	echo "warning: $V is below the server's v$s; the server keeps v$s (servers would never update to $V)" >&2
fi
r=$(readme_versions)
if [ "${V%%-*}" = "$V" ] && [ "$r" != "$V" ]; then
	[ -n "$r" ] && [ "$(printf '%s\n' "$r" | wc -l)" -eq 1 ] || {
		echo "READMEs: the download links name more than one version (or none): $(echo $r)" >&2
		exit 1
	}
	for f in $READMES; do
		rewrite "$f" "/\/releases\/download\/v/s/${r//./\\.}/$V/g;/\/Hedioum-Pool-Tunnel\/v[0-9]/s/${r//./\\.}/$V/g"
	done
fi
printf '%s\n' "$V" >VERSION # last: a failure above leaves the old version as the source
check
echo "set to $V (Android build $build)"
