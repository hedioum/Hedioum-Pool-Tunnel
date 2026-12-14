#!/bin/sh
# deb: "remove" or "upgrade"; rpm: 0 for a removal, 1 for an upgrade.
case "$1" in remove | 0)
	[ -d /run/systemd/system ] && systemctl disable --now hedioum-client.service
	/usr/bin/hedioum-client repair || exit 1 # never leave a closed kill switch without its key
	;;
esac
exit 0
