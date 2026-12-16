#!/bin/bash
# Pictures of the Mac app's screens for the documentation, on a CI Mac: the panel as a
# window and as the menu bar popover, in both languages and both looks. Every screen but
# the first shows made-up data ("--demo"): addresses from the documentation ranges and a
# token that opens nothing, so the service is never asked and nothing changes.
# Usage: macos-screenshots.sh APP OUTDIR NAME   (NAME: macos-15, macos-26-intel, …)
# Files: NAME-LANG-THEME-NN-SCREEN.png
set -uo pipefail
[ "$(uname)" = Darwin ] && [ -n "${CI:-}" ] || { echo "only for a disposable CI Mac" >&2; exit 1; }
APP=$1; mkdir -p "$2"; OUT=$(cd "$2" && pwd); NAME=macos-${3#macos-}
BIN="$APP/Contents/MacOS/Hedioum"
DEMO=$(mktemp -d)
FAILED=0

# The service's answers, one file per screen.
python3 - "$DEMO" <<'PY'
import json, sys, time
out, now = sys.argv[1], int(time.time())
def status(state, servers=True, code=None, compat=None, update=None, speed=None, pipes=20, mbps=0):
    s = {"state": state, "version": "demo", "pipes": 0, "rx": 0, "tx": 0, "locked": state not in ("disconnected", "error"),
         "active": "fra" if servers else "",
         "servers": [{"id": "fra", "name": "Frankfurt", "domain": "panel.example.com", "address": "198.51.100.24", "setup": True},
                     {"id": "hel", "name": "Helsinki", "address": "203.0.113.40"},
                     {"id": "ams", "name": "Amsterdam", "address": "192.0.2.77"}] if servers else [],
         "settings": {"mode": "system", "bypass_iran": True, "direct": ["example.ir"], "block_quic": False, "auto_connect": False,
                      "socks_port": 10808, "max_pipes": pipes, "kill_switch": True, "pipe_mbps": mbps}}
    if code: s.update(code=code, error="no port of the server answers")
    if compat: s["server_version"] = {"protocol": 2, "release": "0.10.4" if compat == "update_server" else "0.13.0", "compat": compat}
    if update:
        s["update"] = {"enabled": True, "state": "available" if update == "available" else "current",
                       "version": "0.12.1" if update == "available" else "", "checked": now - 600}
        if update == "rollback": s["update"].update(rollback={"from": "0.12.0", "to": "0.11.9"}, offer_rollback=True)
    if state == "connected":
        s.update(exit_ip="203.0.113.7", cert="valid", pipes=8, rx=734003200, tx=81264640, rx_packets=612345, tx_packets=301222,
                 since=now - 4011, reconnects=1, last_drop=now - 3000,
                 place={"country": "DE", "city": "Frankfurt am Main", "network": "Example Hosting GmbH"},
                 ping={"server": 86, "real": 142},
                 ports=[{"mimic": m, "port": p, "state": st, "pipes": 2 if st == "up" else 0, "ping": None if st == "down" else 86, "reason": r}
                        for m, p, st, r in [("tls", 443, "up", ""), ("ssh", 22, "up", ""), ("smtp", 587, "up", ""),
                                            ("https-alt", 8443, "unstable", "handshake"), ("imaps", 993, "down", "silent")]])
        if speed == "running": s["speed"] = {"running": True, "phase": "tunnel_down", "line_down": 48.6, "line_up": 11.2}
        if speed == "done": s["speed"] = {"done": now - 30, "line_down": 48.6, "line_up": 11.2, "tunnel_down": 41.3, "tunnel_up": 9.8}
    return {"ok": True, "status": s}
scenes = {
    "welcome": status("disconnected", servers=False),
    "disconnected": status("disconnected"),
    "connecting": status("connecting"),
    "connected": status("connected"),
    "speed-running": status("connected", speed="running"),
    "speed-done": status("connected", speed="done"),
    "reconnecting": status("reconnecting"),
    "unreachable": status("error", code="unreachable"),
    "server-old": status("connected", compat="update_server"),
    "app-old": status("connected", compat="update_app"),
    "update": status("disconnected", update="available"),
    "rollback": status("connected", update="rollback"),
    "careful": status("connected", update="current", pipes=8, mbps=40),
    "balanced": status("connected", update="current"),
    "fast": status("connected", pipes=30, mbps=150),
    "no-limit": status("connected", pipes=40, mbps=-1),
}
for k, v in scenes.items():
    json.dump(v, open(f"{out}/{k}.json", "w"))
PY

# shot NN SCREEN LANG THEME PAGE [SCENE]: the panel as a window; PAGE "popover" opens the
# menu bar popover instead, as on a first start.
shot() {
	defaults write com.hedioum.app language "$3"
	local args=(--appearance "$4")
	[ -n "${6:-}" ] && args+=(--demo "$DEMO/$6.json")
	if [ "$5" = popover ]; then defaults delete com.hedioum.app opened 2>/dev/null; else args+=(--window "$5"); fi
	"$BIN" "${args[@]}" & local p=$!
	sleep 3
	kill -0 $p 2>/dev/null || { echo "the app crashed in $2 ($3, $4)"; FAILED=1; }
	screencapture -x "$OUT/$NAME-$3-$4-$1-$2.png"
	kill $p; wait $p 2>/dev/null
}

for l in fa en; do for t in light dark; do
	shot 01 no-service $l $t main # the real first start: no service yet
	shot 02 welcome $l $t main welcome
	shot 03 add-server $l $t add welcome
	shot 04 server-setup-form $l $t server disconnected
	shot 05 share-qr $l $t share connected
	shot 06 home-disconnected $l $t main disconnected
	shot 07 home-connecting $l $t main connecting
	shot 08 home-connected $l $t main connected
	shot 09 menubar-popover $l $t popover connected
	shot 10 speed-test-running $l $t main speed-running
	shot 11 speed-test-result $l $t main speed-done
	shot 12 reconnecting-locked $l $t main reconnecting
	shot 13 error-unreachable $l $t main unreachable
	shot 14 error-server-outdated $l $t main server-old
	shot 15 error-app-outdated $l $t main app-old
	shot 16 update-available $l $t main update
	shot 17 update-rollback $l $t main rollback
	shot 18 settings $l $t settings balanced
	shot 19 speed-careful $l $t settings careful
	shot 20 speed-fast-warning $l $t settings fast
	shot 21 speed-no-limit $l $t settings no-limit
done; done
defaults delete com.hedioum.app language 2>/dev/null
rm -rf "$DEMO"
echo "$(ls "$OUT" | grep -c "^$NAME-") pictures in $OUT"
exit $FAILED
