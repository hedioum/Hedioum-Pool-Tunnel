#!/usr/bin/env bash
# Builds the Go engine for the app. Needs the Android NDK (ANDROID_NDK_HOME, or the newest
# one below ANDROID_HOME). Usage: build-go.sh [arm64-v8a] [armeabi-v7a] [x86_64]
set -euo pipefail
cd "$(dirname "$0")/../.."
SDK=${ANDROID_HOME:-$HOME/Android/Sdk}
NDK=${ANDROID_NDK_HOME:-$(ls -d "$SDK"/ndk/* | sort -V | tail -1)}
VERSION=$(sed -n 's/^version: \(.*\)+.*/\1/p' apps/mobile/pubspec.yaml)
# The release key the app trusts for updates (docs/UPDATES.md); without it updates are off.
UPDATE_KEY=${HEDIOUM_UPDATE_KEY:-$(sed -n 2p packaging/minisign.pub 2>/dev/null || true)}
BIN=$NDK/toolchains/llvm/prebuilt/$(uname -s | tr 'A-Z' 'a-z')-x86_64/bin
for abi in "${@:-arm64-v8a armeabi-v7a x86_64}"; do for abi in $abi; do
  case $abi in
    arm64-v8a) arch=arm64 cc=aarch64-linux-android28-clang ;;
    armeabi-v7a) arch=arm cc=armv7a-linux-androideabi28-clang ;;
    x86_64) arch=amd64 cc=x86_64-linux-android28-clang ;;
    *) echo "unknown ABI $abi" >&2; exit 2 ;;
  esac
  out=apps/mobile/android/app/src/main/jniLibs/$abi
  mkdir -p "$out"
  CGO_ENABLED=1 GOOS=android GOARCH=$arch GOARM=7 CC=$BIN/$cc CGO_LDFLAGS="-Wl,-z,max-page-size=16384" \
    go build -buildmode=c-shared -trimpath -ldflags="-s -w -buildid= -X github.com/hedioum/Hedioum-Pool-Tunnel/internal/client.Version=$VERSION -X github.com/hedioum/Hedioum-Pool-Tunnel/internal/update.PublicKey=$UPDATE_KEY" -o "$out/libhedioum.so" ./cmd/hedioum-android
  rm -f "$out/libhedioum.h"
done; done
