#!/bin/bash
# Pictures of the Android app for the documentation, on an emulator of a CI runner: every
# screen from made-up data, as a phone and with 1.3× text (the app's "--shots" mode, see
# apps/mobile/lib/shots.dart and MainActivity: only adb can turn it on, and it asks the
# service nothing), then the quick settings panel with the app's tile.
# Every wait has a limit and says what it waits for; a stuck emulator fails in minutes,
# with its log.
# Usage: android-shots.sh APK OUTDIR API   (API: 34, …)
set -uo pipefail
[ -n "${CI:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ] || { echo "only for a disposable CI machine" >&2; exit 1; }
APK=$(realpath "$1"); mkdir -p "$2"; OUT=$(realpath "$2"); API=$3; NAME=android-api$API
SDK=${ANDROID_HOME:?}
TOOLS=$(ls -d "$SDK"/cmdline-tools/*/bin | sort -V | tail -1)
IMAGE="system-images;android-$API;google_apis;x86_64"
PKG=com.hedioum.app DIR=/sdcard/Android/data/com.hedioum.app/files/shots
LOG=/tmp/emulator.log
# One directory for the AVD, named to avdmanager and the emulator alike: the runner's
# HOME, ANDROID_USER_HOME and ANDROID_AVD_HOME need not agree.
STATE=${RUNNER_TEMP:-/tmp}/hedioum-avd
rm -rf "$STATE"; mkdir -p "$STATE/avd"
export ANDROID_USER_HOME=$STATE ANDROID_EMULATOR_HOME=$STATE ANDROID_AVD_HOME=$STATE/avd
export PATH=$SDK/platform-tools:$SDK/emulator:$PATH
T0=$(date +%s)
say() { echo "[$(($(date +%s) - T0))s] $*"; }
fail() { say "FAIL: $*"; [ -s $LOG ] && { echo "--- emulator log (last 40 lines)"; tail -40 $LOG; }; adb emu kill >/dev/null 2>&1; exit 1; }
sh_() { timeout 20 adb shell "$@" 2>/dev/null | tr -d '\r'; } # adb shell that cannot hang

[ -w /dev/kvm ] || fail "/dev/kvm is missing or not writable: the emulator would run without acceleration"
say "installing the emulator and $IMAGE"
# Answers through a process substitution: under pipefail, "yes | …" fails when yes is cut off.
"$TOOLS/sdkmanager" --install emulator platform-tools "$IMAGE" < <(yes 2>/dev/null) >/tmp/sdkmanager.log 2>&1 || { tail -c 2000 /tmp/sdkmanager.log; fail "sdkmanager"; }
"$TOOLS/avdmanager" create avd -n shots -k "$IMAGE" -d pixel_6 -p "$ANDROID_AVD_HOME/shots.avd" --force \
	< <(echo no) >/tmp/avdmanager.log 2>&1 || { cat /tmp/avdmanager.log; fail "avdmanager create"; }
if [ ! -f "$ANDROID_AVD_HOME/shots.ini" ]; then
	# An avdmanager that ignores ANDROID_AVD_HOME writes the .ini under HOME; it points
	# at the -p folder, so a copy is enough.
	other=$(find "$HOME" -maxdepth 4 -path '*avd/shots.ini' 2>/dev/null | head -1)
	say "avdmanager wrote ${other:-no shots.ini}; copying it to $ANDROID_AVD_HOME"
	[ -n "$other" ] && cp "$other" "$ANDROID_AVD_HOME/" || { cat /tmp/avdmanager.log; fail "no shots.ini"; }
fi
grep -q "^path=$ANDROID_AVD_HOME/shots.avd" "$ANDROID_AVD_HOME/shots.ini" || { cat "$ANDROID_AVD_HOME/shots.ini"; fail "shots.ini points elsewhere"; }
say "AVDs: $(emulator -list-avds 2>/dev/null | tr '\n' ' ')"
emulator -list-avds 2>/dev/null | grep -qx shots || fail "the emulator does not see the AVD in $ANDROID_AVD_HOME"
emulator -accel-check | tail -2

say "starting the emulator"
emulator -avd shots -no-window -no-audio -no-boot-anim -no-snapshot -no-metrics -accel on \
	-gpu swiftshader_indirect -camera-back none -camera-front none >$LOG 2>&1 &
EMU=$!
booted=
for i in $(seq 120); do # 6 minutes
	kill -0 $EMU 2>/dev/null || fail "the emulator exited"
	[ "$(sh_ getprop sys.boot_completed)" = 1 ] && { booted=1; break; }
	[ $((i % 10)) = 0 ] && say "waiting for boot ($(adb get-state 2>/dev/null || echo no device))"
	sleep 3
done
[ -n "$booted" ] || fail "the emulator did not boot in 6 minutes"
say "booted"
for a in window_animation_scale transition_animation_scale animator_duration_scale; do sh_ settings put global $a 0; done
sh_ settings put system screen_off_timeout 1800000
sh_ svc power stayon true
sh_ wm dismiss-keyguard
timeout 180 adb install -r "$APK" >/dev/null || fail "adb install"
say "installed"

sh_ setprop debug.hedioum.shots 1
sh_ am start -W -n $PKG/.MainActivity >/dev/null
done_=
for i in $(seq 600); do # 30 minutes
	sh_ ls "$DIR/$NAME-index.txt" | grep -q index && { done_=1; break; }
	if [ -z "$(sh_ pidof $PKG)" ]; then
		sleep 3 # the activity closes itself right after the index is written
		sh_ ls "$DIR/$NAME-index.txt" | grep -q index && { done_=1; break; }
		timeout 20 adb logcat -d -t 60 >/tmp/logcat.txt 2>&1; tail -40 /tmp/logcat.txt
		fail "the app is not running and wrote no index"
	fi
	[ $((i % 10)) = 0 ] && say "pictures so far: $(sh_ ls "$DIR" | grep -c '\.png$')"
	sleep 3
done
sh_ setprop debug.hedioum.shots 0
[ -n "$done_" ] || fail "the app did not finish its pictures in 30 minutes"
timeout 300 adb pull "$DIR/." "$OUT" >/dev/null || fail "adb pull"
made=$(cat "$OUT/$NAME-index.txt" 2>/dev/null | grep -c .)
say "$made pictures from the app"
[ -s "$OUT/$NAME-failed.txt" ] && cat "$OUT/$NAME-failed.txt"

# The quick settings panel with the tile, off (nothing connects here).
sh_ cmd statusbar add-tile $PKG/.TunnelTile >/dev/null
sh_ cmd statusbar expand-settings; sleep 3
timeout 30 adb exec-out screencap -p >"$OUT/$NAME-en-light-90-quick-tile.png"
sh_ cmd statusbar collapse
adb emu kill >/dev/null 2>&1
[ "$made" -ge 200 ] || fail "only $made pictures"
say "done"
