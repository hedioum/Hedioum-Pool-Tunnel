#!/bin/bash
# Builds Hedioum.app and Hedioum-<version>-arm64.dmg into out/. Needs macOS with the
# Xcode command line tools and Go; no Apple developer account: the signature is ad-hoc.
set -euo pipefail
cd "$(dirname "$0")/../.."
VERSION=$(sed -n 's/^const Version = "\(.*\)"/\1/p' internal/client/helper.go)
APP=out/Hedioum.app
rm -rf "$APP" out/dmg && mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"

CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o "$APP/Contents/MacOS/hedioum-client" ./cmd/hedioum-client
swiftc -O -swift-version 5 -target arm64-apple-macos13.0 -o "$APP/Contents/MacOS/Hedioum" apps/macos/Sources/*.swift
sed -e "s/@VERSION@/$VERSION/" -e "s/@SHORT@/${VERSION%%-*}/" apps/macos/Info.plist >"$APP/Contents/Info.plist"

SET=$(mktemp -d)/AppIcon.iconset
mkdir "$SET"
for s in 16 32 128 256 512; do
	sips -z $s $s apps/macos/icon.png --out "$SET/icon_${s}x$s.png" >/dev/null
	sips -z $((s * 2)) $((s * 2)) apps/macos/icon.png --out "$SET/icon_${s}x$s@2x.png" >/dev/null
done
iconutil -c icns -o "$APP/Contents/Resources/AppIcon.icns" "$SET"

codesign --force --sign - --identifier com.hedioum.client "$APP/Contents/MacOS/hedioum-client"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"

mkdir out/dmg
cp -R "$APP" out/dmg/
cp apps/macos/README-FIRST.txt out/dmg/
ln -s /Applications out/dmg/Applications
DMG="out/Hedioum-$VERSION-arm64.dmg"
hdiutil create -quiet -volname Hedioum -srcfolder out/dmg -fs HFS+ -format UDZO -ov "$DMG"
(cd out && shasum -a 256 "$(basename "$DMG")" >"$(basename "$DMG").sha256")
ls -la out
