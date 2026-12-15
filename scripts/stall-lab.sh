#!/bin/bash
# Plays an Instagram-like session through a phone's pool and counts frozen videos (see
# TestStallLab in internal/pool). Server and client run in two private network
# namespaces joined by a line the kernel imitates, so both ends speak real TCP: BBR on
# the server, as hedioum installs it, CUBIC on the phone. Needs no root and touches
# nothing outside.
# Usage: stall-lab.sh [RTT_MS LOSS_PERCENT DOWN_MBIT UP_MBIT SECONDS]
# HEDIOUM_STALL_LAB_BIN runs a test binary built before (go test -c ./internal/pool).
set -euo pipefail
if [ "${1:-}" != inside ]; then
	D=$(mktemp -d); trap 'rm -rf "$D"' EXIT
	cd "$(dirname "$0")/.."
	if [ -n "${HEDIOUM_STALL_LAB_BIN:-}" ]; then cp "$HEDIOUM_STALL_LAB_BIN" "$D/lab"; else go test -c -o "$D/lab" ./internal/pool; fi
	unshare -rn --fork --kill-child --pid --mount-proc bash "$0" inside "$D" "${1:-120}" "${2:-1}" "${3:-40}" "${4:-10}" "${5:-300}"
	exit
fi
D=$2 HALF=$(($3 / 2)) LOSS=$4 DOWN=$5 UP=$6 SECS=$7
ip link set lo up
unshare -n sleep 100000 & S=$!
sleep 0.3
in_server() { nsenter -t "$S" -n "$@"; }
ip link add c type veth peer name s
ip link set s netns "$S"
ip addr add 10.77.0.1/24 dev c; ip link set c up
in_server sh -c 'ip link set lo up; ip addr add 10.77.0.2/24 dev s; ip link set s up'
in_server sysctl -qw net.ipv4.tcp_congestion_control=bbr || echo "(server without BBR)"
# The queue holds what is under way plus about 200 ms at the line's speed.
limit() { echo $(($1 * 1000 * (HALF + 200) / 8 / 1500 + 50)); }
tc qdisc add dev c root netem delay "${HALF}ms" loss "$LOSS%" rate "${UP}mbit" limit "$(limit "$UP")"
in_server tc qdisc add dev s root netem delay "${HALF}ms" loss "$LOSS%" rate "${DOWN}mbit" limit "$(limit "$DOWN")"
in_server env HEDIOUM_STALL_LAB_SERVE=10.77.0.2:443 "$D/lab" -test.run TestStallLabServer -test.timeout 0 >"$D/server.log" 2>&1 &
sleep 1
env HEDIOUM_STALL_LAB=1 HEDIOUM_STALL_LAB_REMOTE=10.77.0.2:443 HEDIOUM_STALL_LAB_SECONDS="$SECS" \
	HEDIOUM_STALL_LAB_LINE="kernel: RTT $3 ms, loss $4 %, $5/$6 Mbit/s" \
	"$D/lab" -test.run 'TestStallLab$' -test.v -test.timeout 0 | grep -v '^=== \|^PASS\|^---\|^ok' || true
