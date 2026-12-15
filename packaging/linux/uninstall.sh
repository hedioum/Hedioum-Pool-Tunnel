#!/bin/sh
# Removes what install.sh installed, with the saved servers.
set -eu
[ "$(id -u)" = 0 ] || { echo "Run: sudo ./uninstall.sh" >&2; exit 1; }
/usr/bin/hedioum-client uninstall
rm -rf /usr/bin/hedioum-client /usr/lib/hedioum-app /etc/systemd/system/hedioum-client.service \
	/usr/share/applications/com.hedioum.app.desktop /usr/share/icons/hicolor/256x256/apps/com.hedioum.app.png \
	/usr/share/icons/hicolor/512x512/apps/com.hedioum.app.png /usr/share/icons/hicolor/scalable/apps/com.hedioum.app.svg \
	/usr/share/doc/hedioum-client
systemctl daemon-reload
echo "Removed."
