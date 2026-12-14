#!/bin/bash
# Full-system test of the Linux packages: installation, the service, the window, upgrade
# and removal. The client lives in a container, so its kill switch cannot cut this machine off; the foreign node runs here, at
# an address the container reaches only through its gateway. Everything the container
# sends crosses a bridge of this machine, which is where leaks are looked for.
# Usage: linux-e2e.sh IMAGE PACKAGE_DIR SERVER_BINARY [PICTURE_DIR]
set -uo pipefail
[ "$(uname)" = Linux ] && [ -n "${CI:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ] || { echo "only for a disposable CI machine" >&2; exit 1; }
IMAGE=$1 PACKAGES=$(realpath "$2") SERVER=$(realpath "$3") SHOTS=${4:-}
KEY=0123456789abcdef0123456789abcdef IP=203.0.113.10 IP6=2001:db8:1::10
W=$(mktemp -d); chmod 755 "$W"; FAILED=0
pass() { echo "PASS  $*"; }
fail() { echo "FAIL  $*"; FAILED=1; }
check() { local n=$1; shift; if "$@" >"$W/out" 2>&1; then pass "$n"; else fail "$n"; sed 's/^/      /' "$W/out" | tail -8; fi; }
on() { docker exec -i client bash -c "$1"; }
no() { ! "$@"; }
field() { on 'hedioum-client status --json' 2>/dev/null | python3 -c "import json,sys; print(json.load(sys.stdin)['status'].get('$1',''))" 2>/dev/null; }
wait_state() { for _ in $(seq "${2:-60}"); do [ "$(field state)" = "$1" ] && return 0; sleep 1; done; echo "state: $(field state) $(field error)"; return 1; }
web() { on 'curl -4 -fsS -m 15 -o /dev/null https://www.example.com/'; }
web_soon() { for _ in $(seq 20); do on 'curl -4 -fsS -m 3 -o /dev/null https://www.example.com/' && return 0; sleep 1; done; return 1; }
set_to() { on "hedioum-client settings '$1'" >/dev/null; wait_state "${2:-connected}" 60; }

docker build -q -t client-image - >/dev/null <<D || exit 1
FROM $IMAGE
RUN if command -v apt-get; then export DEBIAN_FRONTEND=noninteractive; apt-get update -q && apt-get install -qy systemd systemd-sysv dbus iproute2 iputils-ping curl ca-certificates dnsutils procps xvfb xdotool imagemagick && (apt-get install -qy systemd-resolved || true); elif command -v dnf; then dnf install -qy systemd systemd-resolved dbus iproute iputils curl bind-utils procps-ng xorg-x11-server-Xvfb xdotool ImageMagick; else pacman -Syu --noconfirm --needed systemd iproute2 iputils curl bind procps-ng nftables gtk3 libepoxy mesa xorg-server-xvfb xdotool imagemagick; fi
# It would give the test's network cards new addresses behind Docker's back.
RUN systemctl mask systemd-udevd.service systemd-networkd.service
CMD ["/sbin/init"]
D
docker rm -f client >/dev/null 2>&1; docker network rm lan1 lan2 >/dev/null 2>&1
docker network create --ipv6 --subnet 10.71.1.0/24 --subnet fd71:1::/64 -o com.docker.network.bridge.name=br-lan1 lan1 >/dev/null || exit 1
docker network create --subnet 10.71.2.0/24 -o com.docker.network.bridge.name=br-lan2 lan2 >/dev/null || exit 1
sudo ip addr add $IP/32 dev lo; sudo ip -6 addr add $IP6/128 dev lo
sudo iptables -I INPUT -i br-lan+ -j ACCEPT; sudo ip6tables -I INPUT -i br-lan+ -j ACCEPT

# The home router's resolver, and a web server for IPv6.
cat >"$W/dns.py" <<'P'
import socket, threading
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1); s.bind(("", 5300))
def one(q, a):
    u = socket.socket(socket.AF_INET, socket.SOCK_DGRAM); u.settimeout(5)
    try: u.sendto(q, ("8.8.8.8", 53)); s.sendto(u.recv(4096), a)
    except OSError: pass
while True:
    q, a = s.recvfrom(4096); threading.Thread(target=one, args=(q, a)).start()
P
python3 "$W/dns.py" & sudo iptables -t nat -I PREROUTING -i br-lan+ -p udp --dport 53 -d 10.71.0.0/16 -j REDIRECT --to-ports 5300
(cd "$W" && python3 -m http.server --bind :: 8080 >/dev/null 2>&1) &

sudo dd if=/dev/urandom of="$W/big" bs=1M count=100 status=none; sudo ip addr add 198.51.100.10/32 dev lo; sudo chmod 644 "$W/big"
sudo mkdir -p /etc/hedioum
echo "{\"role\":\"foreign\",\"auth_token\":\"$KEY\",\"egress_ip_mode\":\"ipv4\",\"http_decoy_port\":-1,\"decoy_style\":\"apache\",\"mimics\":[{\"type\":\"tls\",\"port\":18443},{\"type\":\"imaps\",\"port\":18993}]}" | sudo tee /etc/hedioum/hedioum.json >/dev/null
server_up() { sudo "$SERVER" --foreground >>"$W/server.log" 2>&1 & sleep 2; }
server_down() { sudo pkill -9 -f "^$SERVER"; }
server_up; pgrep -f "^$SERVER" >/dev/null || { cat "$W/server.log"; exit 1; }
TOKEN=$(python3 -c "import base64,json;print(base64.urlsafe_b64encode(json.dumps({'v':2,'ip':'$IP','auth':'$KEY','eps':{'tls':18443,'imaps':18993,'smtps':18465}}).encode()).decode().rstrip('='))")

docker run -d --name client --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /tmp --network lan1 -v "$PACKAGES:/packages:ro" client-image >/dev/null || exit 1
sleep 4
on 'systemctl stop firewalld nftables 2>/dev/null; umount /etc/resolv.conf; true'
resolver() { # "stub": systemd-resolved; anything else: the lines of the file
	if [ "$1" = keep ]; then return; fi
	if [ "$1" = stub ]; then
		on 'mkdir -p /etc/systemd/resolved.conf.d; printf "[Resolve]\nDNS=10.71.1.1\nFallbackDNS=\n" >/etc/systemd/resolved.conf.d/t.conf; systemctl restart systemd-resolved && rm -f /etc/resolv.conf && ln -s /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf'
	else
		on "systemctl stop systemd-resolved 2>/dev/null; rm -f /etc/resolv.conf; printf '$1' >/etc/resolv.conf"
	fi
}
if on 'command -v apt-get' >/dev/null; then
	add() { on 'DEBIAN_FRONTEND=noninteractive apt-get install -qy --reinstall --allow-downgrades /packages/*.deb'; }
	remove() { on 'DEBIAN_FRONTEND=noninteractive apt-get remove -qy hedioum-client'; }
	purge() { on 'DEBIAN_FRONTEND=noninteractive apt-get purge -qy hedioum-client'; }
elif on 'command -v dnf' >/dev/null; then
	add() { on 'rpm -q hedioum-client >/dev/null && exec dnf reinstall -qy /packages/*.rpm; dnf install -qy /packages/*.rpm'; }
	remove() { on 'dnf remove -qy hedioum-client'; }
	purge() { true; }
else
	add() { on 'rm -rf /opt/h; mkdir /opt/h && tar -C /opt/h --strip-components=1 -xzf /packages/*.tar.gz && /opt/h/install.sh'; }
	remove() { on '/opt/h/uninstall.sh'; }
	purge() { true; }
fi
wait_up() { for _ in $(seq 30); do on 'systemctl is-active hedioum-client && hedioum-client status' >/dev/null 2>&1 && return; sleep 1; done; on 'systemctl status --no-pager hedioum-client; journalctl -u hedioum-client --no-pager | tail'; return 1; }
picture() { # NAME LANGUAGE: the real window, opened by the service's owner
	on "cat >/tmp/window.sh" <<P
export DISPLAY=:7 HOME=/home/tester LIBGL_ALWAYS_SOFTWARE=1 NO_AT_BRIDGE=1; mkdir -p ~/.config/hedioum; echo $2 >~/.config/hedioum/language
Xvfb :7 -screen 0 440x780x24 +extension GLX >/dev/null 2>&1 & X=\$!; sleep 2
/usr/lib/hedioum-app/hedioum >/tmp/window.log 2>&1 & A=\$!; sleep 12
xdotool search --name '^Hedioum\$' >/tmp/window.id; import -window root /tmp/shot.png; kill \$A; sleep 1; kill \$X; grep -q . /tmp/window.id
P
	check "the window opens ($1)" on 'timeout 60 runuser -u tester -- bash /tmp/window.sh || { cat /tmp/window.log; exit 1; }'
	[ -n "$SHOTS" ] && mkdir -p "$SHOTS" && on "cat /tmp/shot.png" >"$SHOTS/$(echo "$IMAGE" | tr ':/' '--')-$1.png"
}
snapshot() { on 'ip rule; ip -6 rule; ip route show table all | grep -v "cache\|fe80"; nft list tables | grep -v "ip nat"; ls -l /etc/resolv.conf | cut -c1-10; cat /etc/resolv.conf; cat /proc/sys/net/ipv4/conf/eth0/rp_filter'; }

# What may cross the bridge: the server, the local network without DNS, and DHCP.
ALLOWED="(host $IP and tcp) or arp or icmp6 or (ip6 and (dst net fe80::/10 or dst net ff00::/8)) or (dst net 10.71.0.0/16 and not port 53) or dst net 224.0.0.0/4"
leaks() { # NAME SECONDS COMMAND...: no packet may leave around the tunnel meanwhile
	local n=$1 s=$2; shift 2
	sudo timeout "$s" tcpdump -n -l -i "${BR:-br-lan1}" "src net ${NET:-10.71.1.0/24} and not src host ${GW:-10.71.1.1} and not ($ALLOWED)" >"$W/leaks" 2>/dev/null & local t=$!
	sleep 1; "$@" >/dev/null 2>&1; wait $t
	check "$n" no grep . "$W/leaks"
}
on 'useradd -m tester; useradd -m other'
try_out() { on 'for i in 1 2; do curl -4 -m 2 -s -o /dev/null https://1.1.1.1/; dig +time=1 +tries=1 leak$RANDOM.example.org @10.71.1.1; dig +time=1 +tries=1 leak$RANDOM.example.org @8.8.8.8; getent ahostsv4 leak$RANDOM.example.org; curl -m 2 -s -o /dev/null --interface eth0 https://1.1.1.1/; ping -c 1 -W 1 1.1.1.1; done'; }

speed() { # one download, then four at once
	echo "      speed $1 the tunnel: $(on 'G() { curl -4 -s -m 60 -o /dev/null -w "%{size_download}\n" http://198.51.100.10:8080/big; }; T() { s=$(date +%s%N); "$@" | awk -v s=$s "{b+=\$1} END {\"date +%s%N\" | getline e; printf \"%d MB %.0f Mbit/s  \", b/1048576, b*8000/(e-s)}"; }; four() { G & G & G & G & wait; }; T G; T four')"
}
echo "== $(on '. /etc/os-release; echo $PRETTY_NAME') =="
resolver "nameserver 10.71.1.1\n"
check "before: web works" web
check "before: IPv6 works" on "curl -6 -fsS -m 5 -o /dev/null http://[$IP6]:8080/"
sudo timeout 6 tcpdump -n -l -i br-lan1 "src net 10.71.1.0/24 and not src host 10.71.1.1 and not ($ALLOWED)" >"$W/leaks" 2>/dev/null & T=$!; sleep 1; try_out >/dev/null 2>&1; wait $T
check "(the leak detector sees what leaves without a tunnel)" grep -q 'leak.*example.org' "$W/leaks"
speed without
add >"$W/add" 2>&1 || { tail -20 "$W/add"; fail "installation"; exit 1; }
grep -i 'did not start\|error\|warn' "$W/add" | head
check "the service runs after the installation" wait_up || exit 1
[ $FAILED = 0 ] || { tail "$W/add"; exit 1; }
check "and starts with the system" on 'systemctl is-enabled hedioum-client'
check "the window finds its libraries" on '! ldd /usr/lib/hedioum-app/hedioum /usr/lib/hedioum-app/lib/*.so | grep "not found"'
check "the first user owns the service" on 'runuser -u tester -- hedioum-client settings "{}"'
check "another one gets nothing" on '! runuser -u other -- hedioum-client settings "{}"'
picture welcome en
snapshot >"$W/before"
check "bad token refused" no on 'echo nonsense | hedioum-client add'
check "token saved" on "echo '$TOKEN' | hedioum-client add --name ci"
check "the state is private" on '[ "$(stat -c %a /var/lib/hedioum-client/state.json)" = 600 ]'

session() { # the same checks for every way a system resolves names
	echo "== DNS: $1 =="
	resolver "$2"
	on 'hedioum-client up' >/dev/null
	check "connected" wait_state connected 60
	check "web works" web
	check "names resolve" on 'getent ahostsv4 example.com'
	check "the router's resolver is intercepted" on 'dig +time=5 +tries=2 +short A example.com @10.71.1.1 | grep -E "^[0-9]"'
	check "so is any other, and over TCP" on 'dig +tcp +time=5 +tries=2 +short A example.com @203.0.113.53 | grep -E "^[0-9]"'
	leaks "nothing leaves around the tunnel" 14 try_out
}
session "the home router" "nameserver 10.71.1.1\n"
if ! web; then # everything below would fail too, slowly
	on 'ip route show table all; ip -6 rule; ip -s link show hdmclient0; ip route get 10.71.1.1; ip route get 1.1.1.1; ip route get 1.1.1.1 mark 0x6843; ip route get 203.0.113.10 mark 0x6843; grep . /proc/sys/net/ipv4/conf/*/rp_filter; nft list ruleset; ss -tnp | head -20; cat /var/log/hedioum-client/client.log | head -60'
	exit 1
fi
on 'ip rule; ip route show table 26691; resolvectl status 2>/dev/null | head -20' | sed 's/^/      /'
check "public addresses route into the tunnel" on 'ip route get 1.1.1.1 | grep "dev hdmclient0"'
check "the local network stays direct" on 'ip route get 10.71.1.1 | grep "dev eth0" && ping -c 1 -W 2 10.71.1.1'
check "UDP works" on 'dig +time=5 +tries=2 -p 443 +short A example.com @208.67.222.222 | grep -E "^[0-9]"'
check "IPv6 is refused at once" on "! timeout 2 curl -6 -sS -m 5 -o /dev/null http://[$IP6]:8080/ && ! ip -6 route get 2606:4700:4700::1111"
check "the lock is on" [ "$(field locked)" = True ]
on 'hedioum-client ping' >/dev/null; sleep 4; echo "      exit known: $([ -n "$(field exit_ip)" ] && echo yes || echo no), ping $(field ping)"
speed with
picture connected en; picture connected-fa fa

echo "== failures under the lock =="
on 'ip rule del prio 9001; ip rule del prio 9001; ip rule del prio 9003'
leaks "rules removed by another program: nothing leaves" 8 try_out
check "and they are back" on '[ $(ip rule | grep -c "^900[0-3]:") = 5 ]'
on 'pkill -9 -f "^[^ ]*hedioum-client engine"'
leaks "engine killed: nothing leaves" 8 try_out
check "engine killed: back" web_soon
server_down; sleep 6
leaks "server lost: nothing leaves" 14 try_out
on 'systemctl kill -s KILL hedioum-client'
leaks "service killed too: nothing leaves" 14 try_out
check "the service was restarted" wait_up
check "and still holds the lock" [ "$(field locked)" = True ]
server_up
check "server back: reconnects by itself" wait_state connected 60
check "server back: web works" web_soon

echo "== upgrade while connected =="
leaks "nothing leaves meanwhile" 25 add
check "connected again" wait_state connected 60
check "web works" web_soon
check "the server is still there" on 'hedioum-client status | grep ci'

echo "== a restart of the computer =="
docker restart -t 3 client >/dev/null; sleep 1
on 'umount /etc/resolv.conf'; leaks "nothing leaves while it starts" 14 try_out
resolver "nameserver 10.71.1.1\n"
check "connected again by itself" wait_state connected 60
check "web works" web_soon

echo "== another network =="
docker network connect lan2 client; docker network disconnect lan1 client; sleep 3
on 'ip -br a; ip route'
check "reconnected" wait_state connected 60
check "web works" web_soon
BR=br-lan2 NET=10.71.2.0/24 GW=10.71.2.1 leaks "nothing leaves there either" 14 try_out
docker network connect lan1 client; docker network disconnect lan2 client; sleep 3
check "and back" wait_state connected 60
check "web works" web_soon

echo "== a machine behind this computer =="
on 'ip netns add guest; ip link add v0 type veth peer name v1 netns guest; ip addr add 10.99.0.1/24 dev v0; ip link set v0 up; ip -n guest addr add 10.99.0.2/24 dev v1; ip -n guest link set v1 up; ip -n guest route add default via 10.99.0.1; echo 1 >/proc/sys/net/ipv4/ip_forward; nft "table ip guest { chain p { type nat hook postrouting priority 100; ip saddr 10.99.0.0/24 masquerade; }; }"'
guest_out() { on 'ip netns exec guest curl -4 -m 4 -s -o /dev/null https://1.1.1.1/'; }
check "goes through the tunnel" guest_out
leaks "and not around it" 7 guest_out
on 'ip netns del guest; nft delete table ip guest; echo 0 >/proc/sys/net/ipv4/ip_forward'

check "down" on 'hedioum-client down'
check "down opens the network" web
check "down leaves nothing" on '! nft list tables | grep hedioum && ! ip rule | grep "^900" && ! ip link show hdmclient0'

session "only IPv6" "nameserver fd71:1::1\n"
on 'hedioum-client down' >/dev/null
check "the file is as before" on 'grep -x "nameserver fd71:1::1" /etc/resolv.conf'
if on 'command -v resolvectl && systemctl cat systemd-resolved' >/dev/null 2>&1; then
	session "systemd-resolved" stub
	on 'resolvectl status --no-pager' | sed 's/^/      /' | head -30
	on 'hedioum-client down' >/dev/null
	check "names resolve again without the tunnel" on 'getent ahostsv4 example.com'
	# What NetworkManager does: the server belongs to the network card.
	on 'printf "[Resolve]\nFallbackDNS=\n" >/etc/systemd/resolved.conf.d/t.conf; systemctl restart systemd-resolved; resolvectl dns eth0 10.71.1.1; resolvectl default-route eth0 true'
	check "the card's own DNS works before" on 'getent ahostsv4 example.com'
	session "systemd-resolved, per network card" keep
	on 'hedioum-client down' >/dev/null
	check "the card's own DNS works again" on 'getent ahostsv4 example.org'
fi
resolver "nameserver 10.71.1.1\n"

echo "== kill switch off, exceptions, proxy mode =="
on 'hedioum-client up' >/dev/null
check "exception" set_to '{"kill_switch":false,"direct":["9.9.9.9"]}'
check "no lock" on '! nft list tables | grep hedioum'
sudo timeout 5 tcpdump -n -l -i br-lan1 'dst host 9.9.9.9' >"$W/direct" 2>/dev/null & T=$!; sleep 1; on 'curl -m 3 -sk -o /dev/null https://9.9.9.9/'; wait $T
check "an exception goes direct" grep -q 9.9.9.9 "$W/direct"
server_down
check "server lost: direct internet comes back" web_soon
server_up; check "server back" wait_state connected 60
check "proxy mode" set_to '{"mode":"proxy","direct":[]}'
check "routes untouched" on 'ip route get 1.1.1.1 | grep "dev eth0"'
check "web through the proxy" on 'curl -fsS -m 15 -o /dev/null --socks5-hostname 127.0.0.1:10808 https://www.example.com/'
on 'hedioum-client diag' >"$W/diag"
check "the report has no secrets" sh -c "test -s $W/diag && ! grep -e '$KEY' -e '$TOKEN' $W/diag"
on 'hedioum-client down' >/dev/null

echo "== repair =="
check "connected" set_to '{"mode":"system","kill_switch":true}' disconnected
on 'hedioum-client up' >/dev/null; wait_state connected 60
on 'systemctl kill -s KILL hedioum-client; systemctl stop hedioum-client; systemctl mask --runtime hedioum-client' 2>/dev/null; sleep 1
check "everything killed: still closed" no web
check "repair" on 'hedioum-client repair'
check "repair opens the network" web
snapshot >"$W/after"
check "the network is exactly as before" diff "$W/before" "$W/after"

echo "== removal while connected =="
on 'systemctl unmask --runtime hedioum-client; systemctl start hedioum-client' 2>/dev/null; wait_up
on 'hedioum-client up' >/dev/null; check "connected" wait_state connected 60
check "removal" remove
check "web works" web
check "no service, no rules" on '! systemctl is-active hedioum-client && ! pgrep -f "hedioum-client (helper|engine)" && ! ip rule | grep "^900" && ! { command -v nft >/dev/null && nft list tables | grep hedioum; }'
check "purge" purge
check "nothing left" on '! ls -d /var/lib/hedioum-client /var/log/hedioum-client /usr/lib/hedioum-app /usr/bin/hedioum-client /run/hedioum-client.sock /usr/share/applications/com.hedioum.app.desktop 2>/dev/null | grep .'

if [ $FAILED != 0 ]; then echo "--- client"; on 'tail -60 /var/log/hedioum-client/client.log; journalctl -u hedioum-client --no-pager | tail -20'; echo "--- server"; tail -15 "$W/server.log"; fi
[ $FAILED = 0 ] && echo "ALL PASSED"
exit $FAILED
