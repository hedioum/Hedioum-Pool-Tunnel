#!/bin/sh
# Regenerates internal/client/data/iran-ipv4.txt: the IPv4 space RIPE NCC lists as
# registered to Iran, aggregated to the fewest CIDR blocks. Usage: gen-iran-ranges.sh [file]
set -eu
out="$(dirname "$0")/../internal/client/data/iran-ipv4.txt"
src="${1:-}"
if [ -z "$src" ]; then
	src="$(mktemp)"
	trap 'rm -f "$src"' EXIT
	curl -fsS -o "$src" https://ftp.ripe.net/pub/stats/ripencc/delegated-ripencc-extended-latest
fi
python3 -I - "$src" "$out" <<'PY'
import ipaddress, sys
nets, date = [], ""
for line in open(sys.argv[1]):
    f = line.strip().split("|")
    if len(f) > 5 and f[0] == "2":
        date = f[5]
    if len(f) < 7 or f[1] != "IR" or f[2] != "ipv4" or f[6] not in ("allocated", "assigned"):
        continue
    a = ipaddress.IPv4Address(f[3])
    nets += ipaddress.summarize_address_range(a, a + int(f[4]) - 1)
nets = list(ipaddress.collapse_addresses(nets))
if len(nets) < 1000:
    sys.exit("refusing to write: only %d ranges" % len(nets))
with open(sys.argv[2], "w") as o:
    o.write("# IPv4 registered to IR. Source: RIPE NCC delegated-ripencc-extended, %s\n" % date)
    o.writelines("%s\n" % n for n in nets)
print(len(nets), "ranges", sum(n.num_addresses for n in nets), "addresses")
PY
