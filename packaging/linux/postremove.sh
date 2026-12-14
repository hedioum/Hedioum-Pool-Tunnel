#!/bin/sh
# deb keeps the saved servers until "purge"; rpm has no such step and removes them.
case "$1" in purge | 0) rm -rf /var/lib/hedioum-client /var/log/hedioum-client /run/hedioum-client.sock ;; esac
[ -d /run/systemd/system ] && systemctl daemon-reload
exit 0
