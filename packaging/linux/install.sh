#!/bin/sh
# Installs Hedioum from this folder, or upgrades it. For systems without deb or rpm.
set -eu
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] || { echo "Run: sudo ./install.sh" >&2; exit 1; }
[ -d /run/systemd/system ] || { echo "Hedioum needs a system with systemd." >&2; exit 1; }
command -v nft >/dev/null || { echo "Install nftables first (the kill switch needs it)." >&2; exit 1; }
[ -x /usr/bin/hedioum-client ] && { dpkg -S /usr/bin/hedioum-client || rpm -qf /usr/bin/hedioum-client; } >/dev/null 2>&1 &&
	{ echo "Hedioum is installed as a package here; upgrade that instead." >&2; exit 1; }
# A running program cannot be overwritten, only replaced.
install -m 755 usr/bin/hedioum-client /usr/bin/hedioum-client.new && mv -f /usr/bin/hedioum-client.new /usr/bin/hedioum-client
rm -rf /usr/lib/hedioum-app && cp -R --no-preserve=ownership usr/lib/hedioum-app /usr/lib/
mkdir -p /etc/systemd/system && cp usr/lib/systemd/system/hedioum-client.service /etc/systemd/system/
cp -R --no-preserve=ownership usr/share/. /usr/share/
chmod -R u=rwX,go=rX /usr/lib/hedioum-app
/usr/bin/hedioum-client install
[ -e /usr/lib/hedioum-app/hedioum ] && ldd /usr/lib/hedioum-app/hedioum 2>/dev/null | grep "not found" &&
	echo "Install GTK 3 for the window. The command line works without it: hedioum-client" >&2
echo "Installed. Open Hedioum from the list of applications."
