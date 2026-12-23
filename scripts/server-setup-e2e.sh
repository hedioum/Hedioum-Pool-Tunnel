#!/bin/bash
# Tests "server-setup" against a real sshd and systemd: this machine ("host") or a
# container of the given image. It moves sshd and installs a service, so only for a
# disposable CI machine. Usage: server-setup-e2e.sh host|IMAGE
set -uo pipefail
[ "$(uname)" = Linux ] && [ -n "${CI:-}" ] && [ -n "${GITHUB_RUN_ID:-}" ] || { echo "only for a disposable CI machine" >&2; exit 1; }
C=/tmp/hedioum-client; W=$(mktemp -d); FAILED=0
pass() { echo "PASS  $*"; }
check() { local n=$1; shift; if "$@" >"$W/out" 2>&1; then pass "$n"; else echo "FAIL  $n"; FAILED=1; sed 's/^/      /' "$W/out" | tail -15; fi; }

ssh-keygen -q -t ed25519 -N '' -f "$W/key"
if [ "$1" = host ]; then
	on() { sudo bash -c "$1"; }
	HOST=127.0.0.1
	sudo systemctl start ssh.socket 2>/dev/null || sudo systemctl start ssh
else
	on() { docker exec -i vps bash -c "$1"; }
	docker build -q -t vps-image - >/dev/null <<D || exit 1
FROM $1
RUN apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -qy systemd systemd-sysv openssh-server iproute2 curl ca-certificates sudo procps
RUN systemctl enable ssh
CMD ["/sbin/init"]
D
	docker rm -f vps >/dev/null 2>&1
	docker run -d --name vps --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /tmp vps-image >/dev/null || exit 1
	HOST=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' vps)
fi
for _ in $(seq 30); do ssh-keyscan -t ed25519 "$HOST" 2>/dev/null | grep -q . && break; sleep 1; done
PUB=$(cat "$W/key.pub")
on "mkdir -p -m 700 /root/.ssh; echo '$PUB' >>/root/.ssh/authorized_keys; chmod 600 /root/.ssh/authorized_keys
useradd -m -s /bin/bash tester; echo 'tester:Test-pass-1' | chpasswd
printf 'PasswordAuthentication yes\nKbdInteractiveAuthentication yes\n' >/etc/ssh/sshd_config.d/00-test.conf; systemctl restart ssh"
sleep 2

root() { python3 -c "import json,sys; print(json.dumps({'host':'$HOST','user':'root','use_key':True,'key_file':'$W/key','host_key':sys.argv[1],'domain':'${DOM:-}'}))" "${FP:-}"; }
tester() { echo "{\"host\":\"$HOST\",\"user\":\"tester\",\"password\":\"$1\",\"host_key\":\"$FP\",\"domain\":\"${DOM:-}\"}"; }
field() { tail -1 | python3 -c "import json,sys; print(json.load(sys.stdin).get('$1',''))"; }
ssh_in() { ssh -p "$1" -i "$W/key" -o BatchMode=yes -o ConnectTimeout=8 -o StrictHostKeyChecking=no -o UserKnownHostsFile="$W/known" -o LogLevel=ERROR "root@$HOST" 'echo in'; }
state() { on 'sha256sum </etc/ssh/sshd_config; systemctl is-active ssh.socket; systemctl is-enabled ssh.socket; ss -Hltn | awk "{print \$4}" | grep -E ":(22|2022)$" | sort; ls -d /etc/hedioum /usr/local/bin/hedioum-tunnel /etc/systemd/system/hedioum.service /root/.hedioum-setup /run/hedioum-undo 2>&1'; }
restored() { state >"$W/now"; diff "$W/before" "$W/now" && ssh_in 22; }

echo "== $1: $(on '. /etc/os-release; echo $PRETTY_NAME') =="
FP=$(root | $C server-check | field fingerprint)
check "shows the server's key first" grep -qF "$FP" <(ssh-keyscan "$HOST" 2>/dev/null | ssh-keygen -lf -)
check "wrong password" [ "$(tester nope | $C server-check | field code)" = login_failed ]
check "a user without root" [ "$(tester Test-pass-1 | $C server-check | field code)" = not_root ]
root | $C server-check >"$W/plan"; cat "$W/plan"
check "the plan moves SSH" [ "$(field moves_ssh <"$W/plan")" = 2022 ]
state >"$W/before"
check "the check changed nothing" restored

echo "== a setup that cannot work is undone =="
on "echo 'Port 22' >/etc/ssh/sshd_config.d/99-test.conf"
root | $C server-setup >"$W/bad"; tail -1 "$W/bad" | cut -c1-900
check "the error shows no token" sh -c "! grep -q eyJ '$W/bad'"
check "reported as undone" [ "$(field code <"$W/bad")" = setup_reverted ]
on "rm /etc/ssh/sshd_config.d/99-test.conf; systemctl restart ssh"; sleep 1
check "the server is as before" restored

echo "== this computer disappears in the middle =="
root | $C server-setup >"$W/cut" & for _ in $(seq 120); do grep -q verify "$W/cut" && break; sleep 0.2; done
pkill -9 -f "$C server-setup"; wait 2>/dev/null
check "the change was really under way" grep -q verify "$W/cut"
sleep 5
check "a second try waits for the undo" [ "$(root | $C server-check | field code)" = setup_reverted ]
sleep 190
check "the server undid it alone" restored

echo "== a domain that cannot work is refused first =="
on "printf '$HOST vpn.example.com vpn2.example.com vpn3.example.com\n198.51.100.7 other.example.com\n' >>/etc/hosts"
check "not a domain" [ "$(DOM=1.2.3.4 root | $C server-check | field code)" = bad_domain ]
check "no address yet" [ "$(DOM=nowhere.invalid root | $C server-check | field code)" = domain_unset ]
check "another machine" [ "$(DOM=other.example.com root | $C server-setup | field code)" = domain_elsewhere ]
check "nothing was changed" restored
sni() { python3 -c "import base64,json,sys; print(json.loads(base64.urlsafe_b64decode(sys.argv[1]+'==')).get('sni',''))" "$1"; }

echo "== the real setup, as a sudo user with a password =="
on "echo 'tester ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/tester"
DOM=vpn.example.com tester Test-pass-1 | $C server-setup >"$W/good"; sed 's/"token":"[^"]*"/"token":"…"/' "$W/good"
TOKEN=$(field token <"$W/good")
check "a token came back" [ -n "$TOKEN" ]
[ -n "$TOKEN" ] || { echo "stopping: no token"; exit 1; }
check "the token names the domain" [ "$(sni "$TOKEN")" = vpn.example.com ]
# Nobody gets a certificate for example.com, so this is the case where it stays away.
check "the missing certificate is reported" [ "$(field cert <"$W/good")" = pending ]
check "every port answers" [ "$(field closed <"$W/good")" = "" ]
check "a normal SSH client still gets in on 22" ssh_in 22
check "and on 2022" ssh_in 2022
check "the service survives a restart" on "systemctl restart hedioum && sleep 3 && systemctl is-active hedioum && systemctl is-enabled hedioum"
check "no leftovers" on "! ls -d /root/.hedioum-setup* /run/hedioum-undo 2>/dev/null && ! systemctl is-active -q hedioum-undo.timer"
KEY=$(on "sed -n 's/.*\"auth_token\": *\"\([^\"]*\)\".*/\1/p' /etc/hedioum/hedioum.json")
# Searched outside "on": its sudo would log the search, key included.
on "journalctl --no-pager" >"$W/journal"
check "the log was read" grep -q hedioum "$W/journal"
check "the key is in no log" sh -c "[ -n '$KEY' ] && ! grep -F '$KEY' '$W/journal'"
check "an existing server gives the same token" [ "$(root | $C server-check | field token)" = "$TOKEN" ]
check "the old-style key finds the same ports" env HEDIOUM_LIVE_TOKEN="$TOKEN" /tmp/client.test -test.run TestUpgradeTokenLive -test.v

echo "== the server's program is updated =="
PINNED=$(sed -n 's/^\tserverVersion = "\(.*\)"/\1/p' internal/client/provision.go)
check "the check names the installed version" [ "$(root | $C server-check | field installed)" = "$PINNED" ]
check "an up-to-date server is left alone" [ "$(root | $C server-update | field installed)" = "$PINNED" ]
# The same program, claiming to be an old one.
on "mv /usr/local/bin/hedioum-tunnel /usr/local/bin/hedioum-tunnel.real && cat >/usr/local/bin/hedioum-tunnel <<'S' && chmod 755 /usr/local/bin/hedioum-tunnel && systemctl restart hedioum && sleep 3
#!/bin/sh
[ \"\$1\" = version ] && { echo 'hedioum-tunnel v0.0.1 (an old one)'; exit 0; }
exec /usr/local/bin/hedioum-tunnel.real \"\$@\"
S"
check "an older program is noticed" [ "$(root | $C server-check | field outdated)" = True ]
root | $C server-update >"$W/upd"; sed 's/"token":"[^"]*"/"token":"…"/' "$W/upd"
check "it is replaced by the pinned one" [ "$(field installed <"$W/upd")" = "$PINNED" ]
check "the server runs it, for good" on "/usr/local/bin/hedioum-tunnel version | grep -q 'v$PINNED' && systemctl is-active hedioum && ! ls -d /run/hedioum-undo 2>/dev/null"
on "rm -f /usr/local/bin/hedioum-tunnel.real"
check "SSH still works after the update" ssh_in 22

echo "== the server is restarted, changing nothing =="
PID=$(on "systemctl show -p MainPID --value hedioum")
root | $C server-restart >"$W/rst"; sed 's/"token":"[^"]*"/"token":"…"/' "$W/rst"
check "the restart reports the same token" [ "$(field token <"$W/rst")" = "$TOKEN" ]
check "the service really restarted" [ "$(on "systemctl show -p MainPID --value hedioum")" != "$PID" ]
check "it runs, and nothing is left behind" on "systemctl is-active hedioum && ! ls /run/hedioum-restarted /run/hedioum-undo 2>/dev/null"
check "SSH still works after the restart" ssh_in 22

echo "== another domain for the running server =="
DOM=vpn2.example.com; root | $C server-check | field sets_domain >"$W/sets"
check "the check announces the change" grep -q True "$W/sets"
root | $C server-setup >"$W/dom"; sed 's/"token":"[^"]*"/"token":"…"/' "$W/dom"
check "the new token names the new domain" [ "$(sni "$(field token <"$W/dom")")" = vpn2.example.com ]
check "only the domain changed" on "grep -q '\"domain\": \"vpn2.example.com\"' /etc/hedioum/hedioum.json && grep -q '$KEY' /etc/hedioum/hedioum.json && [ \$(stat -c %a:%u /etc/hedioum/hedioum.json) = 600:0 ]"
check "SSH still works" ssh_in 22
check "the old token still works" env HEDIOUM_LIVE_TOKEN="$TOKEN" /tmp/client.test -test.run TestUpgradeTokenLive -test.v
check "no leftovers" on "! ls -d /run/hedioum-undo /etc/hedioum/hedioum.json.new 2>/dev/null"
DOM=vpn3.example.com; root | $C server-setup >"$W/cut" & for _ in $(seq 120); do grep -q verify "$W/cut" && break; sleep 0.2; done
pkill -9 -f "$C server-setup"; wait 2>/dev/null
check "a half-done change was really under way" on "grep -q vpn3 /etc/hedioum/hedioum.json"
sleep 190
check "the server took it back alone" on "grep -q vpn2 /etc/hedioum/hedioum.json && systemctl is-active hedioum && ! ls -d /run/hedioum-undo 2>/dev/null"
DOM=

echo "== the owner updates and restarts the server through the tunnel, without SSH =="
# This branch's server program, with a throwaway release key, and test releases signed
# with it: a good one and one that cannot start. The e2e build reads them from a folder.
REL=$W/rel; RELKEY=$(go run ./scripts/e2e-release key "$REL") || exit 1
KEYFLAG="-X github.com/hedioum/Hedioum-Pool-Tunnel/internal/update.PublicKey=$RELKEY"
CGO_ENABLED=0 go build -tags e2e -ldflags "$KEYFLAG" -o "$W/cur" ./cmd/hedioum || exit 1
CGO_ENABLED=0 go build -tags e2e -ldflags "$KEYFLAG -X main.Version=v0.99.0" -o "$W/next" ./cmd/hedioum || exit 1
printf '#!/bin/sh\n[ "$1" = version ] && { echo "hedioum-tunnel v0.99.1"; exit 0; }\nexit 1\n' >"$W/bad"
go run ./scripts/e2e-release sign "$REL" 0.99.0 "$W/next" && go run ./scripts/e2e-release sign "$REL" 0.99.1 "$W/bad" || exit 1
CUR=$("$W/cur" version | awk '{print $2}' | tr -d v)
put() { if [ "$1" = host ]; then sudo cp -r "$2" "$3"; else docker cp "$2" "vps:$3" >/dev/null; fi; }
on "rm -rf /srv/e2e-release /root/cur"; put "$1" "$REL" /srv/e2e-release; put "$1" "$W/cur" /root/cur
on "echo file:///srv/e2e-release/ >/etc/hedioum/e2e-release && systemctl stop hedioum && install -m 755 /root/cur /usr/local/bin/hedioum-tunnel && rm /root/cur
# A unit older than this program's is rewritten at the first start, which fails once on purpose.
systemctl start hedioum; for _ in \$(seq 30); do systemctl is-active -q hedioum && break; sleep 1; done; sleep 2"
check "the server installs its helper at start" on "systemctl is-active hedioum && systemctl is-enabled hedioum-admin.path && systemctl is-active hedioum-admin.path"
live() { env HEDIOUM_LIVE_TOKEN="$TOKEN" "$@" /tmp/client.test -test.run TestTunnelServerLive -test.v -test.timeout 8m; }
PID=$(on "systemctl show -p MainPID --value hedioum")
check "a restart through the tunnel" live HEDIOUM_LIVE_ACTION=restart HEDIOUM_LIVE_INSTALLED="$CUR"
check "the service really restarted" [ "$(on "systemctl show -p MainPID --value hedioum")" != "$PID" ]
check "a second one right away is refused" live HEDIOUM_LIVE_ACTION=restart HEDIOUM_LIVE_WANT=server_busy
sleep 31 # the test pause between two changes
check "a program that cannot start is taken back at once" live HEDIOUM_LIVE_ACTION=update HEDIOUM_LIVE_VERSION=0.99.1 HEDIOUM_LIVE_WANT=setup_reverted
check "the old program runs again" on "/usr/local/bin/hedioum-tunnel version | grep -q 'v$CUR ' && systemctl is-active hedioum && ! ls -d /run/hedioum-undo /var/lib/hedioum-undo 2>/dev/null"
sleep 31 # the test pause between two changes
check "an update nobody confirms is taken back" live HEDIOUM_LIVE_ACTION=update HEDIOUM_LIVE_VERSION=0.99.0 HEDIOUM_LIVE_NOCONFIRM=1 HEDIOUM_LIVE_WANT=setup_reverted
check "the old program runs again" on "/usr/local/bin/hedioum-tunnel version | grep -q 'v$CUR ' && systemctl is-active hedioum && ! ls -d /run/hedioum-undo /var/lib/hedioum-undo 2>/dev/null"
sleep 31 # the test pause between two changes
check "an update through the tunnel" live HEDIOUM_LIVE_ACTION=update HEDIOUM_LIVE_VERSION=0.99.0 HEDIOUM_LIVE_INSTALLED=0.99.0
sleep 50 # longer than the test's undo timer
check "the update stays, confirmed" on "/usr/local/bin/hedioum-tunnel version | grep -q 'v0.99.0 ' && systemctl is-active hedioum && ! ls -d /run/hedioum-undo /var/lib/hedioum-undo 2>/dev/null && ! systemctl is-active -q hedioum-undo.timer"
check "the helper is still installed" on "systemctl is-active hedioum-admin.path"
check "SSH still works after the updates" ssh_in 22
check "the old token still works" env HEDIOUM_LIVE_TOKEN="$TOKEN" /tmp/client.test -test.run TestUpgradeTokenLive -test.v

[ "$1" = host ] || docker rm -f vps >/dev/null
[ $FAILED = 0 ] && echo "ALL PASSED ($1)"
exit $FAILED
