#!/bin/sh
# deb: "configure"; rpm: 1 for an installation, 2 for an upgrade.
case "$1" in configure | 1 | 2)
	# The first person to open the app owns the service, whoever runs the installer.
	env -u SUDO_UID /usr/bin/hedioum-client install ||
		echo "The Hedioum service did not start. See: systemctl status hedioum-client" >&2
	;;
esac
exit 0
