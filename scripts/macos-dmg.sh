#!/bin/bash
# Installs the shipped disk image the way a user does, quarantine included.
# Usage: macos-dmg.sh DMG
set -euo pipefail
[ "$(uname)" = Darwin ] && [ -n "${CI:-}" ] || { echo "only for a disposable CI Mac" >&2; exit 1; }
(cd "$(dirname "$1")" && shasum -a 256 -c "$(basename "$1").sha256")
hdiutil attach -quiet -nobrowse -mountpoint /tmp/hedioum-dmg "$1"
cp -R /tmp/hedioum-dmg/Hedioum.app /Applications/
hdiutil detach -quiet /tmp/hedioum-dmg
APP=/Applications/Hedioum.app
xattr -w com.apple.quarantine "0083;$(printf %x "$(date +%s)");Safari;" "$APP"
echo "Gatekeeper's verdict (expected: rejected, hence Open Anyway):"
spctl -a -vv "$APP" 2>&1 || true
xattr -dr com.apple.quarantine "$APP"
codesign --verify --deep --strict "$APP"
"$APP/Contents/MacOS/hedioum-client" version
