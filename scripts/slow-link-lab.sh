#!/bin/bash
# Measures the client's pool on an imitated mobile line: server and client in two
# private network namespaces, joined by a slow, lossy link. Needs no root and touches
# nothing outside. Usage: slow-link-lab.sh [RTT_MS LOSS_PERCENT DOWN_MBIT UP_MBIT]
set -euo pipefail
if [ "${1:-}" != inside ]; then
	D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
	cd "$(dirname "$0")/.."
	go build -o "$D/server" ./cmd/hedioum && go test -c -o "$D/lab" ./internal/client
	unshare -rnm --fork --kill-child --pid --mount-proc bash "$0" inside "$D" "${1:-100}" "${2:-1}" "${3:-40}" "${4:-15}"
	exit
fi
D=$2 HALF=$(($3 / 2)) LOSS=$4 DOWN=$5 UP=$6
mount -t tmpfs none /etc/hedioum
ip link set lo up
unshare -n sleep 100000 & S=$!
sleep 0.3
in_server() { nsenter -t "$S" -n "$@"; }
ip link add c type veth peer name s
ip link set s netns "$S"
ip addr add 203.0.113.1/24 dev c; ip link set c up; ip route add default via 203.0.113.2
in_server sh -c 'ip link set lo up; ip addr add 203.0.113.2/24 dev s; ip link set s up; ip addr add 9.9.9.9/32 dev lo; ip route add default dev s'
in_server sysctl -qw net.ipv4.tcp_congestion_control=bbr || echo "(server without BBR)"
tc qdisc add dev c root netem delay "${HALF}ms" loss "$LOSS%" rate "${UP}mbit" limit 400
in_server tc qdisc add dev s root netem delay "${HALF}ms" loss "$LOSS%" rate "${DOWN}mbit" limit 400
KEY=0123456789abcdef0123456789abcdef
echo "{\"role\":\"foreign\",\"auth_token\":\"$KEY\",\"egress_ip_mode\":\"ipv4\",\"http_decoy_port\":-1,\"mimics\":[{\"type\":\"tls\",\"port\":443},{\"type\":\"imaps\",\"port\":993},{\"type\":\"smtps\",\"port\":465}]}" >/etc/hedioum/hedioum.json
in_server "$D/server" --foreground >"$D/server.log" 2>&1 &
in_server env HEDIOUM_LAB=target "$D/lab" -test.run TestLabTarget -test.timeout 0 >"$D/target.log" 2>&1 &
sleep 1.5
echo "link: RTT $3 ms, loss $4 %, $5/$6 Mbit/s"
env HEDIOUM_LAB=client HEDIOUM_LAB_KEY=$KEY "$D/lab" -test.run TestLabClient -test.v -test.timeout 5m 2>"$D/client.log" | grep -v '^=== \|^PASS\|^---' || true
grep -c "dialed new" "$D/client.log" | sed 's/^/pipes dialed: /'
