#!/bin/bash
# Opens the real window against the real service on a virtual screen and takes pictures.
# It never connects, so nothing on this machine is rerouted.
# Usage: linux-window.sh BUNDLE_DIR CLIENT_BINARY PICTURE_DIR
set -uo pipefail
[ -n "${CI:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ] || { echo "only for a disposable CI machine" >&2; exit 1; }
APP=$(realpath "$1")/hedioum; mkdir -p "$3"; OUT=$(realpath "$3"); FAILED=0
check() { local n=$1; shift; if "$@" >/tmp/out 2>&1; then echo "PASS  $n"; else echo "FAIL  $n"; FAILED=1; tail -5 /tmp/out; fi; }
sudo install -m 755 "$2" /usr/bin/hedioum-client
sudo install -d -m 700 /var/lib/hedioum-client /var/log/hedioum-client
export DISPLAY=:7 LIBGL_ALWAYS_SOFTWARE=1 GTK_A11Y=none
Xvfb :7 -screen 0 900x900x24 +extension GLX >/dev/null 2>&1 & sleep 2
metacity --sm-disable >/dev/null 2>&1 & sleep 1
language() { mkdir -p ~/.config/hedioum; echo "$1" >~/.config/hedioum/language; }
open_app() { "$APP" >>/tmp/app.log 2>&1 & sleep "${1:-7}"; }
close_app() { pkill -f "^$APP"; sleep 1; }
shot() { import -window root "$OUT/$1.png"; }
at() { xdotool mousemove --window "$(xdotool search --onlyvisible --name '^Hedioum$' | tail -1)" "$1" "$2" click 1; sleep "${3:-2}"; }
state() { hedioum-client status --json | python3 -c "import json,sys; print(json.load(sys.stdin)['status']['state'])"; }

finish() { sort /tmp/app.log /tmp/helper.log | uniq -c | head -40; ps aux | grep -i "[h]edioum\|[X]vfb\|[m]etacity"; }; trap finish EXIT
language en; open_app 12; xdotool search --name . getwindowname %@; shot 1-no-service; close_app
sudo bash -c 'hedioum-client helper >/tmp/helper.log 2>&1 &'; sleep 2
open_app; shot 2-welcome-en
check "this user owns the service now" sudo grep -q "\"owner_uid\": *$(id -u)" /var/lib/hedioum-client/state.json
"$APP" >/dev/null 2>&1; sleep 1
check "a second start only shows the first window" [ "$(pgrep -fc "^$APP")" = 1 ]
close_app
TOKEN=$(python3 -c "import base64,json;print(base64.urlsafe_b64encode(json.dumps({'v':2,'ip':'203.0.113.10','auth':'0123456789abcdef0123456789abcdef','eps':{'tls':18443}}).encode()).decode().rstrip('='))")
check "server added" sh -c "echo $TOKEN | hedioum-client add --name 'My server'"
for l in en fa; do
	language $l; open_app; shot 3-home-$l
	W=$(xdotool search --onlyvisible --name '^Hedioum$' | tail -1); eval "$(xdotool getwindowgeometry --shell "$W")"; echo "window ${WIDTH}x$HEIGHT"
	[ $l = en ] && x=$((WIDTH - 28)) || x=28
	at $x 28; shot 4-settings-$l; close_app
done
check "the window closed without changing the state" [ "$(state)" = disconnected ]
sudo pkill -f '^hedioum-client helper'
exit $FAILED
