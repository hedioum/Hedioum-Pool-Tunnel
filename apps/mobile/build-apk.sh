#!/usr/bin/env bash
# Builds the APKs into out/: arm64 for phones since about 2016, armv7 for older ones.
set -euo pipefail
cd "$(dirname "$0")"
VERSION=$(tr -d '[:space:]' <../../VERSION) # scripts/set-version.sh
./build-go.sh arm64-v8a armeabi-v7a
rm -rf android/app/src/main/jniLibs/x86_64
flutter build apk --release --split-per-abi --target-platform android-arm64,android-arm
mkdir -p ../../out
cd ../../out
for abi in arm64-v8a:arm64 armeabi-v7a:armv7; do
  apk=hedioum-$VERSION-android-${abi#*:}.apk
  cp "../apps/mobile/build/app/outputs/flutter-apk/app-${abi%:*}-release.apk" "$apk"
  sha256sum "$apk" | tee "$apk.sha256"
done
