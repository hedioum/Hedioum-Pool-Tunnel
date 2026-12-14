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

# Arms the way back first, then changes the server.
configure() {
	[ ! -e /etc/hedioum/hedioum.json ] || { echo "already configured"; exit 1; }
	rm -rf "$UNDO"
	mkdir -m 700 "$UNDO" || exit 1
	cp -p /etc/ssh/sshd_config "$UNDO/sshd_config" || exit 1
	[ ! -d /etc/hedioum ] || touch "$UNDO/had-dir"
	systemctl is-active -q ssh.socket && touch "$UNDO/socket"
	cat >"$UNDO/undo.sh" <<'UNDO_END'
cd /run/hedioum-undo || exit 1
systemctl disable --now hedioum.service
[ -e had-dir ] || rm -rf /etc/hedioum
rm -rf /etc/hedioum/hedioum.json /etc/systemd/system/hedioum.service /usr/local/bin/hedioum-tunnel /etc/sysctl.d/99-hedioum-bbr.conf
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

# Keeps the change. Fails when the timer was faster.
confirm() {
	systemctl stop hedioum-undo.timer
	[ -e "$UNDO/undo.sh" ] && ! systemctl is-active -q hedioum-undo.service || { echo "already undone"; exit 1; }
	rm -rf "$UNDO"
}

revert() {
	systemctl stop hedioum-undo.timer 2>/dev/null
	rm -f "$BIN"
	[ ! -e "$UNDO/undo.sh" ] || sh "$UNDO/undo.sh"
}
