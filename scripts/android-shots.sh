#!/bin/bash
# Pictures of the Android app for the documentation, on an emulator of a CI runner: every
# screen from made-up data, as a phone and with 1.3× text (the app's "--shots" mode, see
# apps/mobile/lib/shots.dart and MainActivity: only adb can turn it on, and it asks the
# service nothing), then the quick settings panel with the app's tile.
# Usage: android-shots.sh APK OUTDIR API   (API: 34, …)
set -uo pipefail
[ -n "${CI:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ] || { echo "only for a disposable CI machine" >&2; exit 1; }
APK=$(realpath "$1"); mkdir -p "$2"; OUT=$(realpath "$2"); API=$3; NAME=android-api$API
SDK=${ANDROID_HOME:?}
TOOLS=$(ls -d "$SDK"/cmdline-tools/*/bin | sort -V | tail -1)
IMAGE="system-images;android-$API;google_apis;x86_64"
PKG=com.hedioum.app DIR=/sdcard/Android/data/com.hedioum.app/files/shots
export PATH=$SDK/platform-tools:$SDK/emulator:$PATH

yes | "$TOOLS/sdkmanager" --install emulator platform-tools "$IMAGE" >/dev/null
echo no | "$TOOLS/avdmanager" create avd -n shots -k "$IMAGE" -d pixel_6 --force >/dev/null
emulator -avd shots -no-window -no-audio -no-boot-anim -no-snapshot -gpu swiftshader_indirect -camera-back none >/tmp/emulator.log 2>&1 &
adb wait-for-device
for _ in $(seq 150); do [ "$(adb shell getprop sys.boot_completed 2>/dev/null | tr -d '\r')" = 1 ] && break; sleep 2; done
[ "$(adb shell getprop sys.boot_completed | tr -d '\r')" = 1 ] || { tail -20 /tmp/emulator.log; exit 1; }
for a in window_animation_scale transition_animation_scale animator_duration_scale; do adb shell settings put global $a 0; done
adb shell settings put system screen_off_timeout 1800000
adb shell svc power stayon true
adb install -r "$APK" >/dev/null || exit 1

adb shell setprop debug.hedioum.shots 1
adb shell am start -W -n $PKG/.MainActivity >/dev/null
for _ in $(seq 900); do adb shell "ls $DIR/$NAME-index.txt" >/dev/null 2>&1 && break; sleep 2; done
adb shell setprop debug.hedioum.shots 0
adb pull "$DIR/." "$OUT" >/dev/null
made=$(grep -c . "$OUT/$NAME-index.txt" 2>/dev/null || echo 0)
echo "$made pictures from the app"
adb logcat -d -s flutter | grep "^.*shot " | head -20

# The quick settings panel with the tile, off (nothing connects here).
adb shell cmd statusbar add-tile $PKG/.TunnelTile >/dev/null
adb shell cmd statusbar expand-settings; sleep 3
adb exec-out screencap -p >"$OUT/$NAME-en-light-90-quick-tile.png"
adb shell cmd statusbar collapse
adb emu kill >/dev/null 2>&1
[ "$made" -ge 200 ]
