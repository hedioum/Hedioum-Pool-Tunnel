#!/bin/bash
# Builds Hedioum.app and Hedioum-<version>.dmg into out/. Needs macOS with the
# Xcode command line tools and Go; one app for Apple Silicon
# and Intel; no Apple developer account: the signature is ad-hoc.
set -euo pipefail
cd "$(dirname "$0")/../.."
VERSION=$(tr -d '[:space:]' <VERSION) # scripts/set-version.sh
APP=out/Hedioum.app
# The release key the app trusts for updates (docs/UPDATES.md); without it updates are off.
UPDATE_KEY=${HEDIOUM_UPDATE_KEY:-$(sed -n 2p packaging/minisign.pub 2>/dev/null || true)}
rm -rf "$APP" out/dmg && mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"

PARTS=$(mktemp -d)
for arch in arm64 x86_64; do
	CGO_ENABLED=0 GOOS=darwin GOARCH=${arch/x86_64/amd64} go build -trimpath -ldflags="-s -w -X github.com/hedioum/Hedioum-Pool-Tunnel/internal/update.PublicKey=$UPDATE_KEY" -o "$PARTS/client-$arch" ./cmd/hedioum-client
	swiftc -O -swift-version 5 -target $arch-apple-macos13.0 -o "$PARTS/app-$arch" apps/macos/Sources/*.swift
done
lipo -create -output "$APP/Contents/MacOS/hedioum-client" "$PARTS"/client-*
lipo -create -output "$APP/Contents/MacOS/Hedioum" "$PARTS"/app-*
for f in "$APP"/Contents/MacOS/*; do lipo "$f" -verify_arch arm64 x86_64; done
sed -e "s/@VERSION@/$VERSION/" -e "s/@SHORT@/${VERSION%%-*}/" apps/macos/Info.plist >"$APP/Contents/Info.plist"
# Vazirmatn for Persian text; Info.plist's ATSApplicationFontsPath points at it.
mkdir -p "$APP/Contents/Resources/Fonts"
cp apps/mobile/fonts/Vazirmatn.ttf apps/mobile/fonts/Vazirmatn-OFL.txt "$APP/Contents/Resources/Fonts/"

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
DMG="out/Hedioum-$VERSION.dmg"
# hdiutil fails now and then with "Resource busy" on CI machines; a later try works.
for try in 1 2 3 4; do
	hdiutil create -volname Hedioum -srcfolder out/dmg -fs HFS+ -format UDZO -ov "$DMG" && break
	[ "$try" -lt 4 ] || exit 1
	sleep $((try * 5))
done
(cd out && shasum -a 256 "$(basename "$DMG")" >"$(basename "$DMG").sha256")
ls -la out
