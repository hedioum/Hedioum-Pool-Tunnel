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
