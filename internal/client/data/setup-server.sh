# Runs on the user's server, as root, over SSH. URL, SUM and FLAGS are set above.
set -u
BIN=/root/.hedioum-setup
UNDO=/run/hedioum-undo

download() {
	trap 'rm -f "$BIN.part"' EXIT
	if command -v curl >/dev/null; then
		curl -fsSL --retry 2 --connect-timeout 15 -o "$BIN.part" "$URL" </dev/null || exit 1
	else
		wget -q -T 30 -O "$BIN.part" "$URL" </dev/null || exit 1
	fi
	echo "$SUM  $BIN.part" | sha256sum -c - >/dev/null || { echo "the downloaded file is damaged"; exit 1; }
	chmod 700 "$BIN.part" && mv "$BIN.part" "$BIN"
}

# Makes the undo folder. A change still waiting for its confirmation, over SSH or
# through the tunnel (whose kept program outlives a reboot), is never thrown away.
fresh_undo() {
	[ ! -e /var/lib/hedioum-undo/pending ] && mkdir -m 700 "$UNDO" 2>/dev/null || { echo "an earlier change waits for its confirmation or is being undone; try again in 3 minutes"; exit 1; }
}

# Arms the way back first, then changes the server.
configure() {
	[ ! -e /etc/hedioum/hedioum.json ] || { echo "already configured"; exit 1; }
	fresh_undo
	cp -p /etc/ssh/sshd_config "$UNDO/sshd_config" || exit 1
	[ ! -d /etc/hedioum ] || touch "$UNDO/had-dir"
	systemctl is-active -q ssh.socket && touch "$UNDO/socket"
	cat >"$UNDO/undo.sh" <<'UNDO_END'
cd /run/hedioum-undo || exit 1
systemctl disable --now hedioum.service
systemctl disable --now hedioum-admin.path 2>/dev/null
[ -e had-dir ] || rm -rf /etc/hedioum
rm -rf /etc/hedioum/hedioum.json /etc/systemd/system/hedioum.service /etc/systemd/system/hedioum-admin.path /etc/systemd/system/hedioum-admin.service /usr/local/bin/hedioum-tunnel /etc/sysctl.d/99-hedioum-bbr.conf /etc/sysctl.d/99-hedioum-tcp.conf
cp -p sshd_config /etc/ssh/sshd_config
systemctl daemon-reload
if [ -e socket ]; then
	systemctl stop ssh.service
	systemctl enable --now ssh.socket
else
	systemctl restart ssh.service || systemctl restart sshd.service
fi
cd / && rm -rf /run/hedioum-undo
UNDO_END
	systemctl stop hedioum-undo.timer hedioum-undo.service 2>/dev/null
	systemctl reset-failed hedioum-undo.service 2>/dev/null
	systemd-run --unit=hedioum-undo --on-active=180 --timer-property=AccuracySec=1s /bin/sh "$UNDO/undo.sh" </dev/null || exit 1
	"$BIN" install </dev/null || exit 1
	/usr/local/bin/hedioum-tunnel setup-foreign $FLAGS </dev/null || exit 1
	rm -f "$BIN"
	systemctl is-active hedioum.service || { journalctl -u hedioum.service -n 15 --no-pager; exit 1; }
}

# Replaces the configuration of a running server by CONFIG, with the same way back. The
# restart waits until this session is over: it may run through the program itself.
domain() {
	F=/etc/hedioum/hedioum.json
	fresh_undo
	cp -p "$F" "$UNDO/hedioum.json" || exit 1
	cat >"$UNDO/undo.sh" <<'UNDO_END'
cp -p /run/hedioum-undo/hedioum.json /etc/hedioum/hedioum.json || exit 1
systemctl restart hedioum.service
rm -rf /run/hedioum-undo
UNDO_END
	systemctl stop hedioum-undo.timer hedioum-undo.service 2>/dev/null
	systemctl reset-failed hedioum-undo.service 2>/dev/null
	systemd-run --unit=hedioum-undo --on-active=180 --timer-property=AccuracySec=1s /bin/sh "$UNDO/undo.sh" </dev/null || exit 1
	(umask 077; echo "$CONFIG" | base64 -d >"$F.new") && chown --reference="$F" "$F.new" && mv "$F.new" "$F" || exit 1
	systemctl reset-failed hedioum-restart.service 2>/dev/null
	systemd-run --unit=hedioum-restart --on-active=2 --timer-property=AccuracySec=1s /bin/sh -c "systemctl restart hedioum.service && touch $UNDO/restarted" </dev/null || exit 1
}

# Replaces the program of a running server by the downloaded one, with the same way back
# and a restart after this session, as in domain.
upgrade() {
	P=/usr/local/bin/hedioum-tunnel
	[ -x "$BIN" ] && [ -x "$P" ] && [ -e /etc/hedioum/hedioum.json ] || { echo "nothing to upgrade"; exit 1; }
	fresh_undo
	cp -p "$P" "$UNDO/hedioum-tunnel" || exit 1
	cat >"$UNDO/undo.sh" <<'UNDO_END'
cp -p /run/hedioum-undo/hedioum-tunnel /usr/local/bin/hedioum-tunnel.undo && mv -f /usr/local/bin/hedioum-tunnel.undo /usr/local/bin/hedioum-tunnel || exit 1
systemctl restart hedioum.service
rm -rf /run/hedioum-undo
UNDO_END
	systemctl stop hedioum-undo.timer hedioum-undo.service 2>/dev/null
	systemctl reset-failed hedioum-undo.service 2>/dev/null
	systemd-run --unit=hedioum-undo --on-active=180 --timer-property=AccuracySec=1s /bin/sh "$UNDO/undo.sh" </dev/null || exit 1
	cp "$BIN" "$P.new" && chmod 755 "$P.new" && mv -f "$P.new" "$P" || exit 1
	rm -f "$BIN"
	systemctl stop hedioum-restart.timer 2>/dev/null
	systemctl reset-failed hedioum-restart.service 2>/dev/null
	systemd-run --unit=hedioum-restart --on-active=2 --timer-property=AccuracySec=1s /bin/sh -c "systemctl restart hedioum.service && touch $UNDO/restarted" </dev/null || exit 1
}

# Restarts the running server after this session, as in domain; nothing changes, so
# there is nothing to undo. restarted tells afterwards whether it happened.
restart() {
	[ -e /etc/hedioum/hedioum.json ] || { echo "nothing to restart"; exit 1; }
	rm -f /run/hedioum-restarted
	systemctl stop hedioum-restart.timer 2>/dev/null
	systemctl reset-failed hedioum-restart.service 2>/dev/null
	systemd-run --unit=hedioum-restart --on-active=2 --timer-property=AccuracySec=1s /bin/sh -c "systemctl restart hedioum.service && touch /run/hedioum-restarted" </dev/null || exit 1
}

restarted() {
	[ -e /run/hedioum-restarted ] || { echo "the service did not restart"; exit 1; }
	rm -f /run/hedioum-restarted
}

# Keeps the change. Fails when the timer was faster.
confirm() {
	{ [ ! -e "$UNDO/hedioum.json" ] && [ ! -e "$UNDO/hedioum-tunnel" ]; } || [ -e "$UNDO/restarted" ] || { echo "the service did not restart"; exit 1; }
	systemctl stop hedioum-undo.timer
	[ -e "$UNDO/undo.sh" ] && ! systemctl is-active -q hedioum-undo.service || { echo "already undone"; exit 1; }
	rm -rf "$UNDO"
}

revert() {
	systemctl stop hedioum-undo.timer 2>/dev/null
	rm -f "$BIN"
	[ ! -e "$UNDO/undo.sh" ] || sh "$UNDO/undo.sh"
}
