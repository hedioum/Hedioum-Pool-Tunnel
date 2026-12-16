# Hedioum Dynamic Pool Tunnel (Chaos Mesh)

[![Downloads](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/total?color=brightgreen&label=downloads)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)
[![Latest release](https://img.shields.io/github/v/release/hedioum/Hedioum-Pool-Tunnel?color=blue&label=release)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)
[![Stars](https://img.shields.io/github/stars/hedioum/Hedioum-Pool-Tunnel?style=flat)](https://github.com/hedioum/Hedioum-Pool-Tunnel/stargazers)

🌐 **🇬🇧 English** · **[🇮🇷 فارسی](README.fa.md)** · **[🇷🇺 Русский](README.ru.md)** · **[🇨🇳 中文](README.zh.md)** · **[Latest release](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)**

Hedioum Pool Tunnel is a high-performance, enterprise-grade connection multiplexer designed to bypass strict Deep Packet Inspection (DPI) and thwart TCP Meltdown under heavy load. It operates as a Custom SDN Overlay, wrapping encrypted VLESS/Trojan traffic into highly obfuscated, dynamically scaling connection pools that wear a **16-mimic arsenal** of interchangeable disguises — **SSH, TLS/HTTPS, mail (SMTP/IMAP/SMTPS/IMAPS), databases (PostgreSQL/MySQL), and hosting/devops panels (cPanel, WHM, Webmail, DirectAdmin, Docker Registry, Grafana, Prometheus)** — assembled into coherent server **personas**, over a modern authenticated-encryption transport. It also exposes an optional OS-level **TUN interface** and a **transparent gateway mode**, and runs **on MikroTik/RouterOS and in Docker** — routing a whole LAN through the disguised tunnel with no per-device change.

## 🌟 Key Features

- **Chaos Mesh Dynamic Balancing:** Replaces traditional Round-Robin with a smart "Least Loaded" distribution algorithm. The system actively monitors real-time bandwidth (Mbps) and scales physical connections up or down based on actual traffic volume, not just stream count.
- **DPI Evasion (Fluctuating Caps):** Implements dynamic bandwidth jitter. Each physical connection operates under a randomized, fluctuating bandwidth limit (e.g., 8 Mbps ± 2 Mbps) to break static patterns, making the tunnel indistinguishable from organic, noisy internet traffic.
- **Zero-Downtime Connection Draining:** During scale-down events, idle physical connections are placed in a `Draining` state. They wait for active logical streams (like open socket connections) to finish naturally before closing, ensuring zero lag or disconnections for end-users.
- **Enterprise Lifecycle Management:** Features an interactive TUI dashboard equipped with a Blue-Green Self-Updater (with automatic rollback on failure) and a Clean Uninstaller that purges all traces without leaving orphaned files.
- **Authenticated Encryption (ChaCha20-Poly1305):** The transport is wrapped in a modern AEAD stream keyed via HKDF from your token. ChaCha20 needs no AES-NI, so overhead stays minimal on cheap/ARM VPS. The token is never sent on the wire and also keys the cipher, so a passive observer sees only random salts followed by ciphertext.
- **Real Certificate (Let's Encrypt) or DirectAdmin Persona:** Point a domain at the foreign node (`--domain`) and the TLS mimic serves a genuine, **auto-renewing Let's Encrypt certificate** (ACME) — CT-logged like any real HTTPS host, with a DNS A/AAAA pre-check, a self-healing warm-and-renew loop, and a graceful self-signed fallback so a certificate hiccup can never break the tunnel. Without a domain, a self-signed cert is used. Optionally the node wears a **DirectAdmin control-panel persona**: a pixel-faithful DirectAdmin *Evolution* login (light + dark mode, real assets embedded in the binary) on **:2222**, where a self-signed certificate is authentic — and the web ports answer exactly like a real DirectAdmin box.
- **Protocol-Aware Connection Lifecycle:** After raw volume, the strongest real-world tunnel tell is *protocol × connection lifetime*. SSH is the trusted long-lived backbone (rotating on a randomized multi-hour schedule); every non-SSH mimic is auxiliary with a **randomized 5–60 min lifetime + 1–5 GB transfer budget**, then it drains and the pool churns to a fresh pipe with a new random mimic. Each server's timings are seeded from its secret token, so no two servers churn alike.
- **Full TCP + UDP:** A single local SOCKS5 port serves both TCP (CONNECT) and UDP (ASSOCIATE), so QUIC/HTTP3, DNS, and voice/video calls work. UDP rides its own dedicated (still SSH-masked) connection sub-pool, isolated from TCP so a bulk download can't stall a call, with drop-on-congestion so a slow link never buffers unboundedly. UDP never touches the wire between the nodes — it is tunnelled over the masked TCP link.
- **Optional IPv6:** The inter-node link and egress-to-internet can use IPv6 (`egress_ip_mode`: `ipv4` default / `ipv6` / `dual`), opt-in so the server's IPv6 identity is never leaked by default.
- **Opt-in TUN mode + leak-free DNS:** Besides the SOCKS5 port, each node can expose an OS-level **TUN interface** (`--tun`) so the tunnel is usable as a plain network interface, plus a **`:53` DNS forwarder** (`--dns`) that resolves through the tunnel (no local leak). It is per-node (own interface + `/24`), opt-in, and **never becomes the host default route** — so the hub's own egress and SSH stay direct. The TUN engine (a gVisor userspace stack over the node's SOCKS) needs no external `ip` binary, so it works inside a `FROM scratch` container.
- **Transparent Gateway mode (route a whole LAN):** with `--gateway`, a hub — especially a single container on **MikroTik/RouterOS** or any Linux router — becomes a transparent L3 gateway: LAN devices keep the router as their gateway, you **mark + route** the traffic you want tunneled to the container (exactly the WireGuard/L2TP pattern), and it forwards a whole LAN through the disguised tunnel — **no per-device change and no external proxy**. Built on the TUN engine; routing via netlink (`iif` rule + `ip_forward`) with a RouterOS-7.22 guard. **Validated end-to-end on a real RouterOS CHR and a plain Linux router** (LAN client's exit IP = the foreign, TCP+UDP, no DNS leak, no lock-out).
- **Runs on MikroTik / in Docker:** ships as a tiny multi-arch (`amd64/arm64/armv7`) `FROM scratch` image (~17 MB) at `ghcr.io/hedioum/pool-tunnel`, **verified running inside a RouterOS container with TUN + gateway mode working** — see the step-by-step **[MikroTik guide](docs/MIKROTIK.md)**.
- **Pluggable Protocol Mimicry — 16-mimic arsenal:** A single node listens behind many camouflages at once. **SSH** (real SSH-2.0 banner mirrored byte-for-byte from the host's own `sshd`); **implicit-TLS** on **TLS/HTTPS**, **HTTPS-alt (:8443)**, **SMTPS/IMAPS (465/993)**, a **Docker Registry (:5000)**, **Grafana (:3000)**, **Prometheus (:9090)**, and the **cPanel / WHM / Webmail** panels (`:2083/2087/2096`, real `cpsrvd` server header and pixel-faithful login pages); **STARTTLS** on **SMTP/IMAP (587/143)**, **PostgreSQL (:5432)** and **MySQL (:3306)** (genuine protocol prologues — `SSLRequest`, a MySQL v10 greeting — before the TLS upgrade); and a **DirectAdmin** panel (`:2222`). The hub spreads its physical pipes across them with a **per-install fluctuating distribution** (Chaos Mesh v2), so two servers running the same build present different, shifting on-wire signatures. Every mimic routes unauthorized probes to a protocol-appropriate decoy — the real `sshd`, a real panel login, or a web persona whose `Server`/`ETag`/`Last-Modified` are **per-install unique** (seeded from the token, no fleet-wide signature). A plaintext decoy on **`:80`** makes even the bare IP look like an ordinary web host to reputation scanners. See **[docs/MIMICS.md](docs/MIMICS.md)**.
- **Coherent Server Personas:** Instead of a random mimic mix, a node can wear a **persona** — a self-consistent identity that real admins would recognize: **`cpanel`** (TLS + cPanel/WHM/Webmail), **`directadmin`** (TLS + DirectAdmin), or **`devops`** (TLS + HTTPS-alt + Docker + Grafana + Prometheus). Each persona is **SSH + 9 coherent mimics**, seeded deterministically from the node's token (so the hub can re-derive the exact same set from the shared token), with a coherence rule so incompatible panels never co-appear. Pick one with `--persona cpanel|directadmin|devops`, or `--persona auto`.
- **Paste-only onboarding (v2 pairing token):** `setup-foreign` prints a single self-contained **pairing token** (base64url) that already carries the exit IP, every mimic→port mapping, the persona and the auth key — so the hub is onboarded by pasting one string: `setup-iran --token <PAIRING_TOKEN> --socks-port 40001`. No `--target-ip`/`--mimics`/`--persona` to match by hand.
- **Multi-port connect-race:** the hub dials a node across all its mimic ports with a weighted, innocuous-first race and per-endpoint reachability memory (cooldown/backoff), so if one port (e.g. `:22`) is blocked or throttled on your path, the tunnel still comes up over the others and recovers automatically.
- **No DNS Leak by Design:** the SOCKS5 ingress forwards the destination **domain** (never a locally-resolved IP) through the tunnel, so DNS is resolved on the **foreign** node — configure your client for remote DNS (`domainStrategy: AsIs`) and the Iran box emits no DNS query for tunneled destinations. See the verification steps in [docs/MIMICS.md](docs/MIMICS.md).
- **Channel-Bound Token Auth (no double crypto):** The TLS mimic authenticates the peer with an HMAC bound to the server's live certificate fingerprint — proving knowledge of the token *without ever sending it* and defeating MITM — while keeping a **single** crypto layer (the TLS session itself) for uniform, high-throughput performance. The client uses **uTLS** with the ClientHello of the client a real user of that port runs (Chrome on web ports, a mail client's on mail ports, a Go driver's on database ports).
- **Throughput Engineering:** BBR congestion control + `fq` qdisc are enabled on install, Yamux stream windows are widened to 16 MB for high bandwidth-delay-product links, and a built-in `speedtest` command measures real end-to-end egress throughput (un-shaped) per endpoint.
- **Share port 443 with another service:** route by TLS SNI either inside Hedioum (`edit-foreign --sni-passthrough panel.example.com=127.0.0.1:2053`: listed SNIs are forwarded raw to your panel, xray or website) or with an nginx / HAProxy front proxy (`edit-foreign --front-proxy tls` and `front-proxy`, which prints the config). Probes without the tunnel SNI still get Hedioum's real TLS and decoy unless you route them elsewhere. See **[docs/FRONT_PROXY.md](docs/FRONT_PROXY.md)**.
- **Hand outgoing traffic to a local SOCKS5 proxy (3x-ui / Xray):** the foreign can pass every TCP stream and UDP flow to a proxy on `127.0.0.1` instead of dialing out itself, so that proxy decides what goes direct and what goes through WARP. Fails closed; the SSRF gate stays in front. `edit-foreign --egress-upstream 127.0.0.1:10808`, or Advanced Settings. See **[docs/EGRESS_UPSTREAM.md](docs/EGRESS_UPSTREAM.md)**.

## 🏗 Architecture Topology

1. **X-UI (Iran):** Authenticates the user, splits domestic traffic, and forwards international traffic to the local SOCKS5 Bridge.
2. **Hedioum Hub (Iran):** Receives the SOCKS5 payload, evaluates pool health, and multiplexes the stream (via HashiCorp Yamux) over an authenticated, encrypted physical connection pool using the Chaos Mesh algorithm.
3. **Hedioum Egress (Foreign):** Authenticates the Hub via the channel-bound handshake (unauthenticated probes are diverted to a protocol-appropriate decoy — the real `sshd`, an Apache-shaped site on web ports, a mail or database dialogue on mail and database ports), enforces SSRF protections (resolve-once, blocks private/link-local/CGNAT), resolves the destination DNS here (no leak in Iran), and dials the open internet over IPv4/IPv6/dual per `egress_ip_mode`.

## 🚀 Installation & Updates

The binary is self-sufficient: it installs its own systemd service, opens the
firewall, and manages its config — so `install.sh` is just a thin bootstrap
(detect architecture → download → run the binary). See **[docs/DEPLOY.md](docs/DEPLOY.md)** for the full guide, including non-interactive (Ansible-friendly) setup and the GitHub-blocked path.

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

## 📱 Client Apps

Since v0.12.0, Hedioum has its own apps for Android, macOS, Windows and Linux. They
connect a whole phone or computer straight to your **foreign** server, so you need no Iran
hub and no separate SOCKS or VPN client. Download them from the
**[latest release](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)**.

<p>
  <img src="docs/screenshots/android-add-server-en.png" width="200" alt="Add server">
  <img src="docs/screenshots/android-server-setup-en.png" width="200" alt="Set up a server over SSH">
  <img src="docs/screenshots/android-connected-en.png" width="200" alt="Connected">
  <img src="docs/screenshots/android-speed-test-en.png" width="200" alt="Speed test">
</p>

### Getting started

1. **Get the pairing token** on your foreign server:

       sudo hedioum-tunnel pairing-token            # add --public-ip IP if the detected address is wrong

   It is also in the dashboard: Advanced Settings → "Pairing token for the hub". A
   v0.11.1 server does not have this command yet: run `sudo hedioum-tunnel update` first,
   or use its old 32-character Auth Token together with the server's address.
2. **Install the app** for your device (below).
3. **Add the server.** Paste the token. Or scan the QR code that another Hedioum app
   shows under "Share this server": with the camera on Android; the desktop apps read
   the QR code from a picture.
4. **Press the big button.** The app connects and blocks the internet whenever the tunnel is
   down.

**No server yet?** Choose "No server yet? Set one up". The app installs and sets up the
server for you over SSH. You need a fresh Ubuntu or Debian server outside Iran, its root
login, and a server that can reach GitHub to download the server program and its signed
manifest.

| Platform | Minimum OS | File | Install | Kill switch · Tray · Updates |
|---|---|---|---|---|
| **Android** | Android 9 | `hedioum-X.Y.Z-android-arm64.apk` (`…-armv7.apk` for older phones) | Open the APK | VPN service · notification + quick tile · signed; you install it with Android's installer |
| **macOS** | macOS 13, Apple Silicon or Intel | `Hedioum-X.Y.Z.dmg` | Drag to Applications | pf · menu bar · signed; daily check, one-click update (automatic optional) |
| **Windows** | Windows 10 1809 / 11, x64 | `hedioum-client-X.Y.Z-windows-x64-setup.exe` | Run the installer | WFP · tray · signed; daily check, one-click update (automatic optional) |
| **Linux** | amd64 / arm64 with systemd | `hedioum-client-X.Y.Z-linux-<arch>.deb`, `.rpm` or `.tar.gz` | Package manager | nftables · tray (if the desktop has one) · signed; daily check, one-click update (automatic optional) |

Every app blocks the internet while the tunnel is down (kill switch). Turn the app off to
go online without the tunnel. Every app shows the exit address and its country, the
ping, each port's state and a speed test. You choose how fast and how visible the tunnel
is (Careful / Balanced / Fast).

### Installing

**Android.** Install the `arm64` APK; if the phone says it does not fit, use `armv7`.
Allow installing from the app you opened it with. If Play Protect warns, choose "More
details" and then "Install anyway". Open Hedioum, add your server, press the big button and
allow the VPN. On Xiaomi, Huawei, Oppo and Vivo, also allow "Autostart".

**macOS.** Open the dmg and drag Hedioum to Applications. The first start is refused
because the app is not registered with Apple: open System Settings → Privacy & Security →
"Open Anyway". Click the shield in the menu bar, then **Install**, then add your server.

<p><img src="docs/screenshots/macos-menubar-en.png" width="240" alt="Hedioum in the macOS menu bar"></p>

**Windows.** Run the installer and accept the administrator prompt. If SmartScreen
warns, choose "More info" → "Run anyway". Open Hedioum from the Start menu and add your
server.

<p><img src="docs/screenshots/windows-details-en.png" width="240" alt="Hedioum on Windows with connection details"></p>

**Linux.** Tested on Ubuntu 22.04, 24.04 and 26.04, Debian 12 and 13, Fedora and Arch.

    sudo apt install ./hedioum-client-X.Y.Z-linux-amd64.deb    # Debian, Ubuntu
    sudo dnf install ./hedioum-client-X.Y.Z-linux-amd64.rpm    # Fedora
    # Others, such as Arch: install nftables and gtk3 first
    tar xzf hedioum-client-X.Y.Z-linux-amd64.tar.gz && cd hedioum-client-X.Y.Z-linux-amd64 && sudo ./install.sh

Then open **Hedioum** from the applications menu. Closing the window does not disconnect.
Without a window, use `hedioum-client help`.

<p><img src="docs/screenshots/linux-connected-en.png" width="240" alt="Hedioum on Linux, connected"></p>

### Updates

The apps check for a new release once a day (Settings: daily, weekly or never) and show
an **Update** button. "Update automatically" is off unless you turn it on. Before
installing, an app checks the release's signature and the file's SHA-256, and it never
installs an older version.

- **macOS** updates only a copy in `/Applications`.
- **Windows** updates only a copy installed by the installer.
- **Android** downloads and checks the file; you confirm it in Android's installer.
- **Android beta testers: uninstall once.** The release key changed, so Android refuses to
  update a beta in place. Uninstalling deletes the saved servers: add them again.

One version covers everything: the server and all apps share one version number and ship
in one release. When an app sets up or updates a server, it installs the server program
of its own release. An app tells you when its server is older or newer than itself.

### Uninstalling

- **Android:** uninstall like any app.
- **macOS:** Settings → "Remove Hedioum…" (or
  `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client uninstall`). This
  removes the service and the saved servers. Then drag Hedioum from Applications to the
  Trash.
- **Windows:** Settings → Apps → Hedioum → Uninstall. This removes the
  service, the network driver, the firewall rules and the saved servers.
- **Linux:** `sudo apt remove hedioum-client` keeps the saved servers; `sudo apt purge
  hedioum-client` deletes them too. `sudo dnf remove hedioum-client` deletes them. For the
  tar.gz, run `sudo ./uninstall.sh` in the unpacked folder (unpack it again if you
  deleted it).
- **Server:** `sudo hedioum-tunnel uninstall`.

### Troubleshooting

- **The internet stays blocked** after a crash or a forced quit:
  - Linux: `sudo hedioum-client repair`
  - macOS: `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client repair`
  - Windows, in a terminal opened as administrator:
    `& "C:\Program Files\Hedioum\hedioum-client.exe" repair`
- **A report for support:** Settings → "Save report", or `hedioum-client diag` (on macOS and Windows, with the full path shown above). The report
  holds no tokens or keys.

### Verify your download

Each release has `SHA256SUMS` and a manifest of every file, signed with minisign
(`hedioum-manifest.json` + `.minisig`). Check the signature with the project's key, then
compare your file's SHA-256 with its line in the manifest:

    minisign -V -P RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2 -m hedioum-manifest.json
    sha256sum FILE && grep '"FILE"' hedioum-manifest.json     # macOS: shasum -a 256 FILE

On Windows, `Get-FileHash FILE` prints the SHA-256 in capitals; compare it ignoring case.
For Android, `apksigner verify --print-certs FILE.apk` shows the release certificate. The
key is also in [packaging/minisign.pub](packaging/minisign.pub). The apps run the same
check before they install an update. See **[docs/UPDATES.md](docs/UPDATES.md)**.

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
change). Full step-by-step from a bare router: **[docs/MIKROTIK.md](docs/MIKROTIK.md)**.

## 🛠 Building from Source

If you wish to compile the static binary manually:

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make build-linux

## ☕ Support & Donate

If you found this project helpful for maintaining a free and open internet, and you want to support further development, consider buying the team a coffee!

**USDT (Tether) Donation Addresses:**
- **TRC20 (Tron):** TRhwZFoHRZ9oux4emFXTj63aib9nuC2J2J
- **BEP20 (BSC):** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **ERC20 (Ethereum):** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **TON (The Open Network):** UQCqq0wYNDVhq9AXAZ5vOQ2ZgMmP6O0UTgvU1YhNeIpkUp1s

Thank you for your support!