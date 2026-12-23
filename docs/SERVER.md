🌐 **🇬🇧 English** · **[🇮🇷 فارسی](SERVER.fa.md)** · **[🇷🇺 Русский](SERVER.ru.md)** · **[🇨🇳 中文](SERVER.zh.md)** · **[↩ Back to README](../README.md)**

# 🖥 Server: install, manage, Docker

<a id="install"></a>

## 🚀 Installation & Updates

The binary is self-sufficient: it installs its own systemd service, opens the
firewall, and manages its config — so `install.sh` is just a thin bootstrap
(detect architecture → download → run the binary). See **[docs/DEPLOY.md](DEPLOY.md)** for the full guide, including non-interactive (Ansible-friendly) setup and the GitHub-blocked path.

**Installation Order:** install the **Foreign (egress)** node first to generate the auth token the Iran node needs.

### One-line bootstrap (GitHub reachable)
Run on each VPS as root (foreign first):

    bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

### Manual (GitHub blocked)
Copy the matching binary (`hedioum-tunnel` / `hedioum-tunnel-arm64`) to the server, then:

    chmod +x hedioum-tunnel && ./hedioum-tunnel install && hedioum-tunnel

### Non-interactive (automation)

    hedioum-tunnel install
    hedioum-tunnel setup-foreign --persona auto --move-ssh --domain vpn.example.com   # foreign; prints a pairing token
    hedioum-tunnel setup-iran   --alias DE-01 --token <PAIRING_TOKEN> --socks-port 40001   # paste the token; add --tun --dns to expose a TUN interface
    systemctl start hedioum.service

`--persona auto|cpanel|directadmin|devops` picks a coherent identity (SSH + 9 mimics);
`--mimics all` (or a comma list) still works for an explicit set. `setup-foreign` prints a
self-contained **pairing token** — paste it into `setup-iran` and the exit IP, ports and
persona are configured for you (no `--target-ip`/`--mimics` needed). `--domain` is optional
(a real Let's Encrypt cert once DNS points at the node; self-signed otherwise). Add `--tun`
(and `--dns`) on the hub to expose a TUN interface + a leak-free `:53` resolver. Updates are
rollback-safe (`hedioum-tunnel update`, or `update --file <path>` when GitHub is blocked).

**Editing a node in place** (only the flags you pass change; the token is kept unless
`--token`/`--rotate-token`):

    hedioum-tunnel edit-foreign --tls-port 2087 --decoy-style directadmin   # on the foreign
    hedioum-tunnel edit-node --alias DE-01 --bw 12                          # on the Iran hub

### Diagnostics

    hedioum-tunnel probe     --node DE-01                 # per-mimic reachability of every endpoint (hub)
    hedioum-tunnel speedtest --node DE-01 --mimic tls     # real un-shaped egress throughput (hub)
    hedioum-tunnel check-ip                               # egress IP reputation: CLEAN / LIKELY-FLAGGED (foreign; on a hub, through --node's tunnel)

<a id="users"></a>

## 👥 Users (foreign, v0.13+)

Give each person a key of their own instead of the server's token. A user's token works in
every Hedioum app, never changes how the server looks, and can be limited or removed alone.

    sudo hedioum-tunnel users add ali --quota 50G --days 30 --devices 2   # prints ali's token and QR code
    sudo hedioum-tunnel users                                             # list: state, traffic used, limits
    sudo hedioum-tunnel users show ali                                    # the token and QR code again
    sudo hedioum-tunnel users set ali --quota 100G --expires 2027-03-01   # change limits (--disable / --enable)
    sudo hedioum-tunnel users reset-usage ali                             # count from zero again
    sudo hedioum-tunnel users reset-key ali                               # new token; the old one stops working
    sudo hedioum-tunnel users remove ali                                  # the token stops working at once

- **Limits:** `--quota` counts both directions together (`500M`, `50G`, `none`); `--days` or
  `--expires LAST-DAY` sets the end; `--devices` limits how many devices use the user at once.
  Apps of v0.13 or newer name their device, so two phones behind one address (a relay, a home
  router) are two devices and one phone on Wi-Fi and mobile data is one. Older apps are counted
  by address (its /24 or /64). A device that goes quiet stops counting after a minute.
- A user over a limit still connects, and apps of v0.13 or newer say why ("traffic used up",
  "expired", "too many devices"); older apps show "the server does not answer". A removed
  user is a stranger to the server.
- The running server picks changes up within seconds, without a restart. Users and their
  traffic live in `/etc/hedioum/users/` (inside the Docker volume too).
- **Share this server** in the apps makes a new user on a v0.13+ server, so the server's own
  token never leaves the owner's device. The new user is named `share-MMDD-xxxx`; limit it
  with `users set`. Share needs the server reachable from the owner's device. Share can also
  hand on **your own token** (full access: no limits, and it can manage users) for someone
  who runs the server with you.
- **Users of this server** in the apps (v0.13+) lists, adds, limits, turns off and removes
  users, and shows a user's token as text and QR code, without a terminal.
- Hubs (server-to-server) keep using the server's own token.
- **Shared before v0.13?** Anyone who got this server through Share in an older app holds the
  server's own token: they can connect without limits and manage users. If that is not
  someone you trust, change the token (`edit-foreign --rotate-token`): the server's look
  changes with it, and hubs and your own apps need the new token.

<a id="relays"></a>

## 🔁 Relays (foreign, v0.14+)

A relay is a box (usually inside Iran) that the apps connect to instead of this server. It
ends the apps' pipes with the users' own keys, which it fetches from this server, and carries
their streams here over a pool of its own. This server stays the one place that decides:
users, quotas, end dates, devices, traffic and the exit to the internet are all here. The
relay never resolves names or dials the internet.

    sudo hedioum-tunnel relays add tehran --host r.example.ir --ip 203.0.113.5 --ports tls=443,ssh=2200   # prints the relay token
    sudo hedioum-tunnel relays                      # list
    sudo hedioum-tunnel relays show tehran          # the relay token again
    sudo hedioum-tunnel relays remove tehran        # the relay's pipes close at once
    sudo hedioum-tunnel users set ali --routes relay   # ali only through relays (all | relay | direct)

- **Relay token:** `relays add` prints a token with this server's address and ports and a key
  of the relay's own (never yours or a user's). Set the relay box up with it
  (`hedioum-tunnel setup-relay --token ...`). Keep it private: it lets the relay fetch the
  users' keys. Removing the relay stops it at once.
- **What the apps are told:** `--host` / `--ip` are what the apps dial to reach the relay
  (behind NAT, the public addresses), `--ports` the relay's public mimic ports (default: this
  server's), `--sni` the TLS name the apps send to it. Every user's token (`users show`) and
  account answer then lists the relay as a route; apps of v0.14 learn a relay added later on
  their next connect. Older apps keep using the first route of the token.
- **This server's address for the apps:** the domain when there is one, else the address in
  the last relay token (`relays add`, auto-detected or `--public-ip`). It is kept in
  `relays.json` as `direct_host`.
- **Routes per user:** `all` (default: this server first, then every relay), `relay` (only
  relays: the token never names this server, and the user's key does not open it directly:
  such a connection meets the decoy) or `direct` (never through a relay).
- **Devices and limits** work through a relay exactly as on a direct connection: the app's
  device id travels with each stream, so one phone is one device on either route.
- The relay's own connections count as trusted once they log in, like a hub's, so one relay
  carrying many users is never locked out by the SSH penalty.
- Relays live in `/etc/hedioum/users/relays.json` next to the users; the running server picks
  changes up within seconds, without a restart.

<a id="dashboard"></a>

## ⚙️ Management Dashboard

To manage servers, view live connection status, or perform lifecycle operations, run the interactive dashboard from your terminal at any time:

    hedioum-tunnel

**Dashboard Capabilities:**
- View active egress pools, per-node endpoints (mimic → target), and live DPI Evasion dynamics (Limits & Jitter).
- Monitor real-time daemon logs for Scale-Up/Down events and bandwidth usage.
- Add, **Edit**, or Remove foreign egress nodes dynamically (edit pre-fills each field with its current value — press Enter to keep it), and **Edit the foreign configuration** in place.
- Run a **Speedtest** or **Probe** endpoints (per-mimic reachability) straight from the menu.
- Perform a safe Self-Update (fetches latest GitHub release).
- Completely Uninstall and purge the daemon.

<a id="docker"></a>

## 🐳 Docker & MikroTik

Hedioum ships as a tiny multi-arch (`amd64/arm64/armv7`) `FROM scratch` image (~17 MB) at
`ghcr.io/hedioum/pool-tunnel`. Run the hub in a container:

    docker run -d --name hedioum --restart unless-stopped \
      --cap-add NET_ADMIN --device /dev/net/tun \
      -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest

(SOCKS-only needs neither the cap nor the device.) Write the config first with a one-off
run, e.g. `docker run --rm -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest
setup-iran --alias FR --token <PAIRING_TOKEN> --socks-port 40001 --tun --dns`. The image has
no shell, but you still run any subcommand via `docker exec hedioum hedioum-tunnel test
--node FR` (speedtest, probe, edit-node, …); after a config edit, `docker restart hedioum`
to apply.

**On MikroTik/RouterOS** the same image runs inside a RouterOS container — with TUN and
**gateway mode** working. Turn on `--gateway`, then on the router just `mark` the traffic and
`route` it to the container's veth IP to send a **whole LAN** through the tunnel (no per-device
change). Full step-by-step from a bare router: **[docs/MIKROTIK.md](MIKROTIK.md)**.

<a id="build"></a>

## 🛠 Building from Source

If you wish to compile the static binary manually:

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make build-linux
