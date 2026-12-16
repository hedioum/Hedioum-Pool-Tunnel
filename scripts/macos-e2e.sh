#!/bin/bash
# Full-system test of the desktop client on a real macOS (a CI runner, not your own
# machine: it installs the service, reroutes everything and kills things). The foreign
# node runs on the same host; built with "-tags e2e", it pins its outgoing sockets to the
# physical interface so its traffic does not re-enter the TUN.
# Usage: macos-e2e.sh CLIENT_BINARY SERVER_BINARY
set -uo pipefail
[ "$(uname)" = Darwin ] && [ -n "${CI:-}" ] || { echo "only for a disposable CI Mac" >&2; exit 1; }
CLIENT=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
SERVER=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
KEY=0123456789abcdef0123456789abcdef
WORK=$(mktemp -d)
FAILED=0
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; FAILED=1; }
check() { local n=$1; shift; if "$@" >"$WORK/out" 2>&1; then pass "$n"; else fail "$n"; sed 's/^/      /' "$WORK/out" | tail -8; fi; }
field() { "$CLIENT" status --json | python3 -c "import json,sys; print(json.load(sys.stdin)['status'].get('$1',''))"; }
wait_state() { for _ in $(seq "${2:-60}"); do [ "$(field state)" = "$1" ] && return 0; sleep 1; done; echo "state: $(field state) $(field error)"; return 1; }
locked() { test "$(field locked)" = True; }
web() { curl -fsS -m 15 -o /dev/null https://www.apple.com/library/test/success.html; }
snapshot() { netstat -rn -f inet | awk '$3 !~ /W|H/ {print $1,$2,$4}' | sort; netstat -rn -f inet6 | grep -c '^2000'; scutil --dns | grep -c 198.18; networksetup -getsocksfirewallproxy Ethernet; networksetup -getproxybypassdomains Ethernet; }

# Prints the public UDP services that answer: time servers, and DNS on unusual ports
# (port 53 would be answered by the client itself).
udp_targets() { python3 - <<'P'
import os, socket
dns = b"\x12\x34\x01\x00\x00\x01" + bytes(6) + b"\x07example\x03com\x00\x00\x01\x00\x01"
for ip, port in (("162.159.200.1", 123), ("216.239.35.0", 123), ("208.67.222.222", 443), ("208.67.222.222", 5353), ("9.9.9.9", 9953)):
    stamp = os.urandom(8)
    for _ in range(3):
        s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.settimeout(3)
        try:
            s.sendto(b"\x23" + bytes(39) + stamp if port == 123 else dns, (ip, port)); r, _ = s.recvfrom(1500)
        except OSError: continue
        if (r[24:32] == stamp) if port == 123 else (r[:2] == dns[:2] and len(r) > len(dns)):
            print(f"{ip}:{port}"); break
P
}

PHYS=$(route -n get default | awk '/interface:/{print $2}')
PHYSIP=$(ipconfig getifaddr "$PHYS")
TOKEN=$(python3 -c "import base64,json;print(base64.urlsafe_b64encode(json.dumps({'v':2,'ip':'127.0.0.1','auth':'$KEY','eps':{'tls':18443,'imaps':18993,'smtps':18465}}).encode()).decode().rstrip('='))")
sudo mkdir -p /etc/hedioum
echo "{\"role\":\"foreign\",\"auth_token\":\"$KEY\",\"egress_ip_mode\":\"ipv4\",\"http_decoy_port\":-1,\"decoy_style\":\"apache\",\"mimics\":[{\"type\":\"tls\",\"port\":18443},{\"type\":\"imaps\",\"port\":18993}]}" | sudo tee /etc/hedioum/hedioum.json >/dev/null
# If anything wedges the network, undo it so the runner can still report.
( sleep "${E2E_LIMIT:-1000}"; echo "TIME LIMIT"; sudo "$CLIENT" uninstall; sudo pkill -9 -f hedioum ) & GUARD=$!
# The kill switch would also block the server on this same machine. It runs in a group of
# its own, which an extra rule, evaluated before the client's, lets out.
echo "pass out quick on $PHYS proto { tcp udp } all group _www no state" | sudo pfctl -q -a com.apple/a-e2e -f - 2>/dev/null
as_www() { sudo perl -e '$( = 70; $) = "70 70"; exec @ARGV or die' "$@"; } # sudo -g would ask for a password
# netdns=go: through the system's resolver its lookups would leave outside that group, and a
# locked Mac rightly refuses them. A real server does not share the client's machine.
server_up() { as_www env GODEBUG=netdns=go HEDIOUM_E2E_IFACE="$PHYS" "$SERVER" --foreground >>"$WORK/server.log" 2>&1 & sleep 2; }
server_down() { sudo pkill -9 -f "$SERVER"; }
server_up
pgrep -f "$SERVER" >/dev/null || { echo "the test server did not start"; cat "$WORK/server.log"; exit 1; }
snapshot >"$WORK/before"
echo "macOS $(sw_vers -productVersion); IPv6 before connecting: $(route -n get -inet6 2606:4700:4700::1111 2>&1 | awk '/interface:|not in table/' | tr -s ' ')"
udp_targets >"$WORK/udp-before"

echo "== install and connect =="
check "service installs" sudo "$CLIENT" install --uid "$(id -u)"
check "installed program is not writable by the user" test ! -w "/Library/Application Support/Hedioum/hedioum-client"
check "saved state is private" sh -c '! cat "/Library/Application Support/Hedioum/state.json"'
check "bad token refused" sh -c "! echo nonsense | '$CLIENT' add"
check "token saved" sh -c "echo '$TOKEN' | '$CLIENT' add --name ci"
ID=$(field active)
# Share makes a user of the server's own: a token with another key. --own hands on the server's.
key_of() { python3 -c "import base64,json,sys; print(json.loads(base64.urlsafe_b64decode(sys.stdin.read().strip()+'=='))['auth'])"; }
NEW=$("$CLIENT" share --plain "$ID" | key_of)
OWN=$("$CLIENT" share --plain --own "$ID" | key_of)
check "the plain form is a token of a new user" sh -c "echo $NEW; [ ${#NEW} = 32 ] && [ '$NEW' != $KEY ]"
check "--own hands on the server's own token" test "$OWN" = $KEY
"$CLIENT" share --json "$ID" >"$WORK/share.json"
shared() { python3 -c "import json,sys; print(json.load(open('$WORK/share.json'))['$1'])"; }
check "a shared server is locked" sh -c "! echo '$(shared share)' | '$CLIENT' add --code 0000-0000-0000"
check "its code opens it" sh -c "'$CLIENT' remove '$ID' && echo '$(shared share)' | '$CLIENT' add --code '$(shared passcode)' && '$CLIENT' status | grep ' ci\$'"
cp "$CLIENT" /tmp/hc; chmod 755 /tmp/hc # the home folder is closed to others
sudo perl -MPOSIX -e 'setgid(70); setuid(70); die "still root" if $< != 70 || $> != 70; exec @ARGV or die' /tmp/hc share --plain "$(field active)" >"$WORK/other.txt" 2>&1
check "another user gets no token" sh -c "cat '$WORK/other.txt'; grep -q 'not allowed' '$WORK/other.txt'"
T0=$(date +%s)
check "up" "$CLIENT" up
check "connected" wait_state connected 60
echo "      took $(( $(date +%s) - T0 ))s, exit address $( [ -n "$(field exit_ip)" ] && echo known || echo MISSING )"

echo "== full system =="
check "public addresses route into the TUN" sh -c 'route -n get 1.1.1.1 | grep "interface: utun" && route -n get 200.1.1.1 | grep "interface: utun"'
check "the LAN stays direct" sh -c "route -n get $(route -n get default | awk '/gateway:/{print $2}') | grep 'interface: $PHYS'"
RX=$(field rx)
check "web works" web
[ $FAILED = 1 ] && { U=$(route -n get 1.1.1.1 | awk '/interface:/{print $2}'); sudo tcpdump -n -i "$U" -c 12 >"$WORK/tun.txt" 2>&1 & sleep 1; dig +time=2 +tries=1 example.com @198.18.0.2; curl -sv -m 4 https://1.1.1.1 2>&1 | head -5; sleep 1; sudo pkill tcpdump; cat "$WORK/tun.txt"; }
sleep 2
check "the traffic went through the pipes" test "$(field rx)" -gt "$((RX + 3000))"
port() { field ports | python3 -c "import ast,sys; print(next(p['state'] for p in ast.literal_eval(sys.stdin.read()) if p['mimic']=='$1'))"; }
# A network that stays locked also cuts the runner off and takes the log with it: stop early.
give_up() {
	sudo pfctl -s info | head -3; sudo pfctl -a 'com.apple/*' -v -s rules 2>/dev/null; sudo tail -30 /Library/Logs/Hedioum/client.log
	tail -20 "$WORK/server.log"; sudo "$CLIENT" uninstall; fail "stopped: $*"; exit 1
}
web && locked || give_up "the tunnel carries nothing under the lock"
for _ in $(seq 30); do [ -n "$(field place)" ] && break; sleep 1; done
check "the exit's country is known" sh -c "echo \"$(field place)\" | grep -E \"'country': '[A-Z]{2}'\""
"$CLIENT" ping >/dev/null; sleep 4
echo "      ping: $(field ping)"
check "both pings are measured" sh -c "echo \"$(field ping)\" | grep -E \"'server': [1-9][0-9]*, 'real': [1-9]\""
check "a test of all ports starts" "$CLIENT" probe
for _ in $(seq 20); do sleep 1; [ "$(field probing)" = True ] || break; done
field ports
check "the port nobody serves is shown as down" test "$(port smtps)" = down
check "the other ports are shown as working" sh -c "echo $(port tls) $(port imaps) | grep -Ex '(up|ready) (up|ready)'"
check "packets are counted" test "$(field tx_packets)" -gt 10
check "system DNS works" sh -c 'dscacheutil -q host -a name example.com | grep ip_address'
check "no IPv6 answers" sh -c '! dscacheutil -q host -a name www.cloudflare.com | grep ipv6_address'
check "hard-coded resolver is intercepted" sh -c 'dig +time=5 +tries=1 +short A example.com @203.0.113.53 | grep -E "^[0-9]"'
check "DNS over TCP" sh -c 'dig +tcp +time=5 +tries=1 +short A example.com @203.0.113.53 | grep -E "^[0-9]"'
udp_targets >"$WORK/udp-after"; echo "      open without the tunnel: $(tr '\n' ' ' <"$WORK/udp-before")"
if [ -s "$WORK/udp-before" ]; then
	check "UDP reaches everything it reached without the tunnel" diff "$WORK/udp-before" "$WORK/udp-after"
else
	echo "SKIP  UDP: this machine's network blocks every test target even without the tunnel"
fi
check "IPv6 hits our reject route" sh -c 'route -n get -inet6 2606:4700:4700::1111 | grep -q REJECT'
python3 - <<'P' && pass "IPv6 refused at once" || fail "IPv6 refused at once"
import socket, sys, time
t = time.time(); s = socket.socket(socket.AF_INET6); s.settimeout(5)
try: s.connect(("2606:4700:4700::1111", 443)); sys.exit("connected")
except OSError as e: print("     ", e)
sys.exit(time.time() - t > 1)
P
# The co-hosted server reaches 1.1.1.1 and 8.8.8.8 itself; any other DNS packet on the
# physical interface is a leak.
sudo tcpdump -n -l -i "$PHYS" 'port 53 and not host 1.1.1.1 and not host 8.8.8.8' >"$WORK/dns.pcap" 2>/dev/null & TD=$!
sleep 1; for i in 1 2 3; do dscacheutil -q host -a name "leak$i.example.org" >/dev/null; done; web; sleep 2
sudo pkill tcpdump; wait $TD 2>/dev/null
check "no DNS leak to the local network" sh -c "! grep . '$WORK/dns.pcap'"
sudo tcpdump -n -l -i "$PHYS" 'port 53 and not host 1.1.1.1 and not host 8.8.8.8' >"$WORK/dns2.pcap" 2>/dev/null & TD=$!
sleep 1; as_www dig +time=1 +tries=1 -b "$PHYSIP" probe.example.org "@$(route -n get default | awk '/gateway:/{print $2}')" >/dev/null; sleep 1; sudo pkill tcpdump; wait $TD 2>/dev/null
check "(the leak detector does see a deliberate leak)" grep -q probe "$WORK/dns2.pcap"
echo "      download: $(curl -s -m 40 -o /dev/null -w '%{speed_download}' 'https://speed.cloudflare.com/__down?bytes=50000000' | awk '{printf "%.0f Mbit/s", $1*8/1e6}')"

APP=$(dirname "$CLIENT")/Hedioum
if [ -x "$APP" ]; then
	mkdir -p shots
	defaults write com.hedioum.app language en
	"$APP" --window main & A=$!; sleep 4; curl -s -m 10 -o /dev/null 'https://speed.cloudflare.com/__down?bytes=20000000'; screencapture -x shots/7-connected-en.png; kill $A
	defaults write com.hedioum.app language fa; defaults delete com.hedioum.app opened 2>/dev/null
	open "$(dirname "$APP")/../.."; sleep 5; screencapture -x shots/8-menubar-fa.png
	check "the app runs from its bundle" pkill -x Hedioum
	# The app's install command, minus the password dialog, from a path with a space.
	mkdir -p "$WORK/a b"; cp "$CLIENT" "$WORK/a b/"
	check "the app's administrator command is quoted right" sh -c "osascript -e 'on run argv' -e 'do shell script quoted form of (item 1 of argv) & \" \" & (item 2 of argv)' -e 'end run' '$WORK/a b/hedioum-client' 'version' | grep '^[0-9]'"
fi

echo "== direct exceptions =="
check "exception saved" "$CLIENT" settings '{"direct":["9.9.9.9","one.one.one.one"],"bypass_iran":true}'
check "reconnected" wait_state connected 60
[ $FAILED = 0 ] || give_up "no new connection under the lock"
( sleep 6 | nc 9.9.9.9 443 ) & sleep 3
check "an excepted address leaves from the physical interface" sh -c "netstat -an -f inet | grep '$PHYSIP.*9.9.9.9.443.*ESTABLISHED'"
check "only the engine may go direct, not every root program" sh -c "! sudo curl -fsS -m 4 -o /dev/null --interface $PHYS https://1.1.1.1/"
check "web still works" web

echo "== failures =="
sudo pkill -9 -f 'hedioum-client engine'
check "engine killed: back within 20 s" sh -c "sleep 2; for i in \$(seq 18); do curl -fsS -m 3 -o /dev/null https://www.apple.com/library/test/success.html && exit 0; sleep 1; done; exit 1"
check "engine killed: reconnected" wait_state connected 60
check "the drop was counted" test "$(field reconnects)" -ge 1
ENG=$(pgrep -f 'hedioum-client engine')
for n in 1 2 3; do
	sudo kill -STOP $ENG; sleep 24; sudo kill -CONT $ENG; sleep 6
	check "frozen like sleep: noticed, round $n" test "$(sudo grep -c 'woke from sleep' /Library/Logs/Hedioum/client.log)" = $n
done
check "frozen like sleep: reconnected" wait_state connected 60
check "frozen like sleep: web works" web
check "frozen like sleep: same engine, TUN never dropped" test "$(pgrep -f 'hedioum-client engine')" = "$ENG"

echo "== kill switch =="
around() { sudo curl -fsS -m 4 -o /dev/null --interface "$PHYS" https://1.1.1.1/; }
nothing_out() { ! around && ! web && ! dig +time=2 +tries=1 -b "$PHYSIP" example.com "@$(route -n get -ifscope "$PHYS" default | awk '/gateway:/{print $2}')" | grep 'status:'; }
check "lock is on while connected" locked
check "nothing gets around the tunnel" sh -c "! curl -fsS -m 4 -o /dev/null --interface $PHYS https://1.1.1.1/"
server_down; sleep 8
check "server lost: nothing leaves" nothing_out
check "server lost: shown as reconnecting" wait_state reconnecting 5
sudo pkill -9 -f 'hedioum-client engine'; sleep 2
check "engine dead too: nothing leaves" nothing_out
sudo pkill -9 -f 'hedioum-client helper'; sleep 1
check "service dead too: nothing leaves" nothing_out
sleep 6
check "restarted service still holds the lock" locked
server_up
check "server back: reconnects by itself" wait_state connected 60
check "server back: web works" web
check "down" "$CLIENT" down
check "down opens the network" around
check "down leaves no rules" sh -c "! sudo pfctl -a com.apple/hedioum -s rules 2>/dev/null | grep ."

echo "== kill switch off =="
check "switch" "$CLIENT" settings '{"kill_switch":false}'
"$CLIENT" up >/dev/null; check "connected" wait_state connected 60
check "no lock" sh -c "! sudo pfctl -a com.apple/hedioum -s rules 2>/dev/null | grep ."
server_down
check "server lost: direct internet comes back" sh -c "for i in \$(seq 30); do curl -fsS -m 3 -o /dev/null https://www.apple.com/library/test/success.html && route -n get 1.1.1.1 | grep -q 'interface: $PHYS' && exit 0; sleep 1; done; exit 1"
server_up
check "server back: tunnel returns" wait_state connected 60
check "web works" web

sudo pkill -9 -f 'hedioum-client helper'; sleep 10
check "service killed: network restored" sh -c '! scutil --dns | grep 198.18 && ! netstat -rn -f inet | grep "198.18"'
check "service killed: web works" web
check "service killed: launchd restarted it" wait_state disconnected 10

echo "== proxy mode =="
check "switch" "$CLIENT" settings '{"mode":"proxy","direct":[]}'
"$CLIENT" up >/dev/null
check "connected" wait_state connected 60
"$CLIENT" settings '{"kill_switch":true}' >/dev/null; check "connected again" wait_state connected 60
check "system proxy set" sh -c 'scutil --proxy | grep "SOCKSEnable : 1"'
check "routes untouched" sh -c "route -n get 1.1.1.1 | grep 'interface: $PHYS'"
check "web through the proxy" curl -fsS -m 15 -o /dev/null --socks5-hostname 127.0.0.1:10808 https://www.apple.com/
"$CLIENT" diag >"$WORK/diag.txt"
check "support report has no secrets" sh -c "test -s '$WORK/diag.txt' && ! grep -e '$KEY' -e '$TOKEN' '$WORK/diag.txt'"
check "down" "$CLIENT" down
check "system proxy restored" sh -c '! scutil --proxy | grep "SOCKSEnable : 1"'

echo "== without the service =="
echo "$TOKEN" | sudo "$CLIENT" run >"$WORK/run.log" 2>&1 &
check "terminal mode connects" sh -c "for i in \$(seq 40); do grep -q ' connected' '$WORK/run.log' && exit 0; sleep 1; done; cat '$WORK/run.log'; exit 1"
check "terminal mode carries the web" web
sudo pkill -9 -f 'hedioum-client run'; sleep 1
check "repair after a kill" sudo "$CLIENT" repair
check "web works" web

echo "== removal =="
check "uninstall" sudo "$CLIENT" uninstall
check "no firewall rules left" sh -c "! sudo pfctl -a com.apple/hedioum -s rules 2>/dev/null | grep ."
check "nothing left" sh -c '! ls -d "/Library/Application Support/Hedioum" /Library/LaunchDaemons/com.hedioum.client.plist /var/run/com.hedioum.client.sock 2>/dev/null | grep .'
snapshot >"$WORK/after"
check "network settings are exactly as before" diff "$WORK/before" "$WORK/after"

kill $GUARD 2>/dev/null
sudo pkill -f 'hedioum-tunnel' 2>/dev/null
[ $FAILED = 0 ] && echo "ALL PASSED" || { echo "--- support report"; tail -60 "$WORK/diag.txt"; echo "--- server log"; tail -15 "$WORK/server.log"; }
exit $FAILED
