#!/bin/bash
# Opens the app in its main states on a CI Mac and captures each, in both languages.
# Usage: macos-screenshots.sh APP OUTDIR
set -uo pipefail
[ "$(uname)" = Darwin ] && [ -n "${CI:-}" ] || { echo "only for a disposable CI Mac" >&2; exit 1; }
APP=$1; OUT=$2; mkdir -p "$OUT"
CLI="$APP/Contents/MacOS/hedioum-client"
shot() { # name page language
	defaults write com.hedioum.app language "$3"
	"$APP/Contents/MacOS/Hedioum" --window "$2" & local p=$!
	sleep 4
	kill -0 $p 2>/dev/null || { echo "the app crashed in $1"; FAILED=1; }
	screencapture -x "$OUT/$1-$3.png"
	kill $p; wait $p 2>/dev/null
}
FAILED=0
for l in en fa; do shot 1-setup main $l; done
sudo "$CLI" install --uid "$(id -u)"
for l in en fa; do shot 2-welcome main $l; shot 3-add add $l; shot 3-server server $l; done
# An address from the documentation range: never answers, so this shows "connecting".
python3 -c "import base64,json;print(base64.urlsafe_b64encode(json.dumps({'v':2,'ip':'192.0.2.1','auth':'0'*32,'eps':{'tls':443}}).encode()).decode().rstrip('='))" | "$CLI" add --name "My server"
for l in en fa; do shot 4-idle main $l; shot 5-settings settings $l; done
"$CLI" up
shot 6-connecting main en
sudo "$CLI" uninstall
exit $FAILED
