#!/bin/bash
# Runs the app's "set up a new server" pages on a CI Mac with a stand-in for the command
# line tool. Usage: macos-setup-flow.sh OUTDIR
set -euo pipefail
[ "$(uname)" = Darwin ] && [ -n "${CI:-}" ] || { echo "only for a disposable CI Mac" >&2; exit 1; }
mkdir -p "$1"; OUT=$(cd "$1" && pwd); W=$(mktemp -d); mkdir -p "$W/Contents/MacOS"
swiftc -swift-version 5 -target "$(uname -m)-apple-macos13.0" -o "$W/flow" apps/macos/Sources/{Model,Text,Views}.swift apps/macos/Tests/main.swift
cat >"$W/Contents/MacOS/hedioum-client" <<'T'
#!/bin/bash
case "$1" in
server-check)
	IN=$(cat)
	case "$IN" in
	*'"host_key":""'*) echo '{"done":true,"fingerprint":"SHA256:uNiVztksCsDhcc0u9e8BrJXVGDY0nmWDYUqCNvXr2pU"}' ;;
	*'"password":"right"'*) echo '{"done":true,"system":"Ubuntu 24.04.3 LTS","moves_ssh":2022}' ;;
	*) echo '{"done":true,"code":"login_failed","error":"ssh: unable to authenticate"}'; exit 1 ;;
	esac ;;
server-setup)
	cat >/dev/null
	for s in connect download configure; do echo "{\"step\":\"$s\"}"; sleep 1; done; sleep 3
	echo '{"done":true,"token":"good-token","cert":"pending","closed":["143","587"]}' ;;
add) [ "$(cat)" = good-token ] && echo '{"ok":true,"status":{"state":"disconnected","pipes":0,"rx":0,"tx":0,"version":"","active":"a","servers":[{"id":"a","name":"203.0.113.7","address":"203.0.113.7"}],"settings":{"mode":"system","bypass_iran":false,"direct":[],"block_quic":false,"auto_connect":false,"socks_port":10808,"max_pipes":20,"kill_switch":true}}}' ;;
esac
T
chmod +x "$W/Contents/MacOS/hedioum-client"
"$W/flow" "$OUT"
