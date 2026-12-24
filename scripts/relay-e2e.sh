#!/bin/bash
# Tests the splice relay (v0.14) in three containers under systemd: a foreign, a relay
# and a client. The client and the relay sit on an internal network with no way out;
# the foreign is on that network and on one with internet access, so anything the
# client reaches on the internet came out of the foreign. The relay's resolver is
# poisoned (blocked names point to 10.10.34.36, as Iran's do): names must still work.
# It installs services and moves sshd, so only for a disposable CI machine.
# Usage: relay-e2e.sh SERVER_BINARY CLIENT_BINARY
set -uo pipefail
[ "$(uname)" = Linux ] && [ -n "${CI:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ] || { echo "only for a disposable CI machine" >&2; exit 1; }
SERVER=$(realpath "$1") CLIENT=$(realpath "$2")
W=$(mktemp -d); FAILED=0
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; FAILED=1; }
check() { local n=$1; shift; if "$@" >"$W/out" 2>&1; then pass "$n"; else fail "$n"; sed 's/^/      /' "$W/out" | tail -15; fi; }
on() { local c=$1; shift; docker exec -i "$c" bash -c "$1"; }
same() { [ -n "$1" ] && [ "$1" = "$2" ]; }
differ() { [ -n "$1" ] && [ -n "$2" ] && [ "$1" != "$2" ]; }
eventually() { local secs=$1; shift; for _ in $(seq "$secs"); do "$@" && return 0; sleep 1; done; "$@"; }

# The relay's data path needs part A on the foreign (relay keys, StreamAs and
# StreamRelaySync). Without it only the relay box itself is tested.
PARTIAL=
HELP=$("$SERVER" relays --help 2>&1)
if grep -q 'Unknown command' <<<"$HELP"; then
	PARTIAL=1
	echo "::notice title=relay e2e partial::this build's foreign has no 'relays' command yet (part A): only the relay box is tested, not the path through it"
fi
full() { [ -z "$PARTIAL" ]; }

docker build -q -t relay-e2e - >/dev/null <<'D' || exit 1
FROM debian:12
RUN apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -qy systemd systemd-sysv openssh-server openssh-client iproute2 curl ca-certificates python3 procps dnsutils
RUN systemctl enable ssh
CMD ["/sbin/init"]
D
for c in foreign relay client; do docker rm -f $c >/dev/null 2>&1; done
docker network rm relay-inet relay-lan >/dev/null 2>&1
docker network create relay-inet >/dev/null || exit 1
docker network create --internal --subnet 10.72.0.0/24 relay-lan >/dev/null || exit 1
box() { docker run -d --name "$1" --hostname "$1" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /tmp --network "$2" relay-e2e >/dev/null || exit 1; }
box foreign relay-inet; docker network connect relay-lan foreign
box relay relay-lan
box client relay-lan
sleep 4
for c in foreign relay client; do
	# One image: every container would share its SSH host keys.
	on $c 'rm -f /etc/ssh/ssh_host_*; ssh-keygen -A >/dev/null; systemctl restart ssh'
	docker cp "$SERVER" $c:/root/hedioum-tunnel
done
docker cp "$CLIENT" client:/usr/local/bin/hedioum-client
ip_of() { docker inspect -f '{{(index .NetworkSettings.Networks "relay-lan").IPAddress}}' "$1"; }
FIP=$(ip_of foreign) RIP=$(ip_of relay)
echo "foreign $FIP, relay $RIP, client $(ip_of client)"
# The client wants a default route (it asks the way to 1.1.1.1). It gets one to an
# address nobody holds, so nothing reaches the internet except through the tunnel.
on client 'ip route add default via 10.72.0.254' || exit 1
logs() {
	for c in foreign relay; do echo "--- $c journal"; on $c 'journalctl -u hedioum --no-pager -n 60' 2>/dev/null | cut -c1-300; done
	echo "--- client"; on client 'tail -40 /tmp/client.log' 2>/dev/null
}
token_line() { grep -oE '[A-Za-z0-9_-]{60,}' | grep '^eyJ' | tail -1; }

echo "== the foreign, a user and the relay's key =="
on foreign "/root/hedioum-tunnel install >/dev/null && hedioum-tunnel setup-foreign --move-ssh --http-decoy-port 0 --public-ip $FIP" >"$W/f.log" 2>&1
check "the foreign runs" eventually 20 on foreign 'systemctl is-active -q hedioum'
# The relay picks its own mimics (--mimics below); the foreign learns its ports after
# setup, from the 'relays set' line setup-relay prints.
RELAY_MIMICS=ssh,tls,postgres
if full; then
	on foreign "hedioum-tunnel relays add r1 --host $RIP --public-ip $FIP --no-qr" >"$W/r.log" 2>&1
	RTOKEN=$(token_line <"$W/r.log")
	check "a relay token" [ -n "$RTOKEN" ]
	[ -n "$RTOKEN" ] || { cat "$W/f.log" "$W/r.log"; logs; exit 1; }
else
	# A relay token as part A will print it: the foreign's ports, a key of the relay's own.
	FTOKEN=$(token_line <"$W/f.log")
	[ -n "$FTOKEN" ] || { cat "$W/f.log"; logs; exit 1; }
	RTOKEN=$(python3 - "$FTOKEN" <<'P'
import base64, json, secrets, sys
t = json.loads(base64.urlsafe_b64decode(sys.argv[1] + "=" * (-len(sys.argv[1]) % 4)))
t["auth"] = secrets.token_hex(16)
print(base64.urlsafe_b64encode(json.dumps(t).encode()).decode().rstrip("="))
P
)
fi

echo "== the relay =="
on relay "/root/hedioum-tunnel install >/dev/null && hedioum-tunnel setup-relay --token $RTOKEN --name nl --mimics $RELAY_MIMICS --move-ssh --http-decoy-port 0 --public-ip $RIP" >"$W/s.log" 2>&1
sed 's/^/      /' "$W/s.log" | grep -v eyJ | tail -8
if full; then
	# The exact line to run on the foreign, with the relay's name from its token.
	SETLINE=$(grep -oE 'hedioum-tunnel relays set r1 .*' "$W/s.log" | tail -1)
	check "setup-relay prints the 'relays set' line for r1" [ -n "$SETLINE" ]
	on foreign "$SETLINE" >"$W/set.log" 2>&1
	check "the foreign takes the relay's own ports" on foreign 'hedioum-tunnel relays list | grep -E "^r1 .*postgres=5432,ssh=22,tls=443"'
fi
check "the relay runs under its sandboxed unit" eventually 20 on relay 'systemctl is-active -q hedioum && grep -q ProtectSystem=strict /etc/systemd/system/hedioum.service && ! grep -q "^CapabilityBoundingSet=.*CAP_NET_ADMIN" /etc/systemd/system/hedioum.service'
# A censor's resolver: blocked names point to its block page. The relay must never ask.
on relay 'printf "10.10.34.36 www.example.com example.com api.ipify.org\n" >>/etc/hosts; printf "nameserver 10.10.34.36\n" >/etc/resolv.conf'
check "the relay cannot reach the internet itself" on relay '! curl -m 5 -fsS -o /dev/null https://1.1.1.1/'

# The SSH host key a client sees on HOST:PORT (a few tries: keyscan gives up fast).
fp() { local f; for _ in 1 2 3 4 5; do
	f=$(on client "ssh-keyscan -T 5 -t ed25519 -p ${2:-22} $1 2>/dev/null | ssh-keygen -lf -" | awk '{print $2}')
	[ -n "$f" ] && { echo "$f"; return; }; sleep 2; done; }
RFP=$(fp "$RIP") FFP=$(fp "$FIP")
check "the relay shows its own SSH host key" differ "$RFP" "$FFP"
check "a stranger on the relay's SSH port meets the relay's own sshd" same "$RFP" "$(fp "$RIP" 2022)"
check "status names the upstream" eventually 20 on relay 'hedioum-tunnel status --users | grep -E "^nl "'
check "the relay logged no panic" on relay '! journalctl -u hedioum --no-pager | grep -i "panic"'

if ! full; then
	on foreign 'systemctl stop hedioum'
	on relay 'systemctl restart hedioum'; sleep 5
	check "the relay starts without its foreign" on relay 'systemctl is-active -q hedioum'
	[ $FAILED = 0 ] || logs
	for c in foreign relay client; do docker rm -f $c >/dev/null 2>&1; done
	[ $FAILED = 0 ] && echo "ALL PASSED (the relay box only; the path through it needs part A)"
	exit $FAILED
fi

# The app's token, as the foreign gives it to a relay-only user: the relay first.
on foreign "hedioum-tunnel users add alice --routes relay --public-ip $FIP --no-qr" >"$W/u.log" 2>&1
CTOKEN=$(token_line <"$W/u.log")
TOKIP=$(python3 -c 'import base64,json,sys; t=sys.argv[1]; print(json.loads(base64.urlsafe_b64decode(t+"="*(-len(t)%4)))["ip"])' "$CTOKEN" 2>/dev/null)
check "a relay-only user's token names the relay ($TOKIP)" same "$TOKIP" "$RIP"
[ -n "$CTOKEN" ] || { cat "$W/u.log"; logs; exit 1; }
start_client() {
	on client "pkill -f 'hedioum-client run'; sleep 1" || true
	docker exec -d client sh -c "echo '$CTOKEN' | hedioum-client run --mode proxy >>/tmp/client.log 2>&1"
}
start_client
gone_now() { ! on client 'curl -fsS -m 8 -o /dev/null --socks5-hostname 127.0.0.1:10808 https://www.example.com/'; }
web() { on client 'curl -fsS -m 15 -o /dev/null --socks5-hostname 127.0.0.1:10808 https://www.example.com/'; }

echo "== through the relay =="
check "a blocked name works through the relay" eventually 60 web
# The foreign's long poll brought the new user to the relay at once (not in 2 minutes).
check "the relay keeps its user list, private" on relay 'grep -q alice /var/lib/hedioum/relay-users-nl.json && [ $(stat -c %a /var/lib/hedioum/relay-users-nl.json) = 600 ]'
FEXIT=$(on foreign 'curl -fsS -m 10 https://api.ipify.org')
CEXIT=$(on client 'curl -fsS -m 15 --socks5-hostname 127.0.0.1:10808 https://api.ipify.org')
check "the exit is the foreign ($FEXIT)" same "$FEXIT" "$CEXIT"
cat >"$W/udp.py" <<'P'
import socket, struct, sys
s = socket.create_connection(("127.0.0.1", 10808), timeout=10)
s.sendall(b"\x05\x01\x00"); assert s.recv(2) == b"\x05\x00"
s.sendall(b"\x05\x03\x00\x01" + socket.inet_aton("0.0.0.0") + struct.pack(">H", 0))
r = s.recv(10); assert r[1] == 0, r
host, port = socket.inet_ntoa(r[4:8]), struct.unpack(">H", r[8:10])[0]
host = "127.0.0.1" if host == "0.0.0.0" else host
u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.settimeout(5)
q = b"\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00" + b"".join(bytes([len(p)]) + p.encode() for p in "example.com".split(".")) + b"\x00\x00\x01\x00\x01"
head = b"\x00\x00\x00\x01" + socket.inet_aton("8.8.8.8") + struct.pack(">H", 53)
ok = 0
for _ in range(5):
    u.sendto(head + q, (host, port))
    try:
        d, _ = u.recvfrom(4096)
        ok += d[10:12] == b"\x12\x34"
    except socket.timeout:
        pass
print(ok, "of 5 answered"); sys.exit(0 if ok >= 3 else 1)
P
docker cp "$W/udp.py" client:/root/udp.py
check "DNS over UDP through the relay" on client 'python3 /root/udp.py'
check "status says the upstream is healthy" eventually 20 on relay 'hedioum-tunnel status --users | grep -E "^nl +ok"'

echo "== the relay restarts while the foreign is down =="
on foreign 'systemctl stop hedioum'
on relay 'systemctl restart hedioum'; sleep 5
check "the relay starts without its foreign" on relay 'systemctl is-active -q hedioum && journalctl -u hedioum --no-pager | grep -q "users from the cache"'
on foreign 'systemctl start hedioum'
start_client
check "and works again once the foreign is back" eventually 90 web

echo "== the relays a user may come through =="
on foreign 'hedioum-tunnel users set alice --relays none' >/dev/null
check "a user taken off the relay is refused through it" eventually 30 gone_now
on foreign 'hedioum-tunnel users set alice --relays r1' >/dev/null
check "and given it again, comes through" eventually 60 web
check "the users list names the relay" on foreign 'hedioum-tunnel users list | grep -E "^alice .* r1 "'

echo "== a user removed on the foreign =="
on foreign 'hedioum-tunnel users remove alice' >/dev/null
relay_users() { on relay "python3 -c \"import json; print(json.load(open('/var/lib/hedioum/relay-status.json'))['upstreams'][0]['users'])\""; }
no_users() { [ "$(relay_users)" = 0 ]; }
check "is dropped by the relay within one sync" eventually 170 no_users
gone() { ! on client 'curl -fsS -m 8 -o /dev/null --socks5-hostname 127.0.0.1:10808 https://www.example.com/'; }
check "and the app is out" eventually 30 gone

[ $FAILED = 0 ] || logs
for c in foreign relay client; do docker rm -f $c >/dev/null 2>&1; done
[ $FAILED = 0 ] && echo "ALL PASSED"
exit $FAILED
