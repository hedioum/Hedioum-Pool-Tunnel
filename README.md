# Hedioum Pool Tunnel

[![Latest release](https://img.shields.io/github/v/release/hedioum/Hedioum-Pool-Tunnel?color=blue&label=release)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/total?color=brightgreen&label=downloads)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)
[![License: GPL-3.0](https://img.shields.io/github/license/hedioum/Hedioum-Pool-Tunnel?color=blue)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/hedioum/Hedioum-Pool-Tunnel/ci.yml?branch=main&label=CI)](https://github.com/hedioum/Hedioum-Pool-Tunnel/actions/workflows/ci.yml)
[![Stars](https://img.shields.io/github/stars/hedioum/Hedioum-Pool-Tunnel?style=flat)](https://github.com/hedioum/Hedioum-Pool-Tunnel/stargazers)

🌐 **🇬🇧 English** · **[🇮🇷 فارسی](README.fa.md)** · **[🇷🇺 Русский](README.ru.md)** · **[🇨🇳 中文](README.zh.md)** · **[Website](https://hedioum.github.io/Hedioum-Pool-Tunnel/)**

Hedioum Pool Tunnel hides your traffic from DPI-based censorship. Its encrypted tunnel looks
like ordinary SSH, HTTPS, mail, database or hosting-panel traffic. It works three ways:

- **Server ↔ server:** a hub inside the censored network tunnels to a foreign server, for
  X-UI / SOCKS users, a TUN interface, a whole LAN (gateway mode) or a MikroTik router.
- **Device → server:** the apps for Android, Windows, macOS and Linux connect a phone or
  computer straight to the foreign server. No hub needed.
- **Device → relay → server (v0.14+):** a relay inside the censored network carries the apps'
  traffic to the foreign server, without being able to read it.

```text
Server ↔ server   users ─▶ [ hub ] ══ disguised tunnel ══▶ [ foreign server ] ─▶ internet
                  (X-UI, SOCKS, TUN, whole LAN, MikroTik)
Device → server   [ Hedioum app ]  ══ disguised tunnel ══▶ [ foreign server ] ─▶ internet
                  (Android, Windows, macOS, Linux)
With a relay      [ Hedioum app ]  ══▶ [ relay, cannot read it ] ══▶ [ foreign server ] ─▶ internet
```

<a id="quick-access"></a>

## 🧭 Quick access

| I want… | For |
|---|---|
| 📱 **[The apps](#download)** · Android · Windows · macOS · Linux | Connect a phone or computer to your server |
| 🖥 **[A server](docs/SERVER.md)** · one-line install, CLI, dashboard | Set up the foreign server, and a hub if you want one |
| 🔁 **[A relay](docs/SERVER.md#relays)** · `setup-relay` | A server inside the country between the apps and the foreign server |
| 📡 **[MikroTik](docs/MIKROTIK.md)** · RouterOS container | Send a whole LAN through the tunnel from the router |
| 🐳 **[Docker](docs/SERVER.md#docker)** · `ghcr.io/hedioum/pool-tunnel` | Run the hub in a container |
| 🔧 **[Build from source](docs/SERVER.md#build)** | Compile the binary yourself |

<a id="download"></a>

## ⬇️ Download

| Platform | Download (with download count) | Needs |
|---|---|---|
| 🤖 **Android** | [![arm64 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-0.14.0-android-arm64.apk?displayAssetName=false&label=arm64%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-0.14.0-android-arm64.apk) [![armv7 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-0.14.0-android-armv7.apk?displayAssetName=false&label=armv7%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-0.14.0-android-armv7.apk) | Android 9+ (armv7 for older phones) |
| 🪟 **Windows** | [![x64 installer](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-windows-x64-setup.exe?displayAssetName=false&label=x64%20installer&color=0078D4&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-windows-x64-setup.exe) | Windows 10 1809 / 11, x64 |
| 🍎 **macOS** | [![DMG](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/Hedioum-0.14.0.dmg?displayAssetName=false&label=universal%20DMG&logo=apple&color=555555&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/Hedioum-0.14.0.dmg) | macOS 13+, Apple Silicon or Intel |
| 🐧 **Linux amd64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-amd64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-amd64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-amd64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-amd64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-amd64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-amd64.tar.gz) | systemd; Ubuntu, Debian, Fedora, Arch |
| 🐧 **Linux arm64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-arm64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-arm64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-arm64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-arm64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-client-0.14.0-linux-arm64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-client-0.14.0-linux-arm64.tar.gz) | systemd; Ubuntu, Debian, Fedora, Arch |
| 🖥 **Server** | `bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)` <br> or the binary: [![amd64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-tunnel?displayAssetName=false&label=amd64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-tunnel) [![arm64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-tunnel-arm64?displayAssetName=false&label=arm64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-tunnel-arm64) [![armv7](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.14.0/hedioum-tunnel-armv7?displayAssetName=false&label=armv7&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.14.0/hedioum-tunnel-armv7) | Linux VPS with systemd, as root |

Older versions and every file: **[all releases](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)** ·
each release is signed: **[verify your download](docs/CLIENTS.md#verify)** ·
install help per platform: **[client apps](docs/CLIENTS.md#install)**.

<a id="quick-start"></a>

## 🚀 Quick start

1. **Install the server** on a VPS outside the censored network, as root:

       bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

   Then choose **Foreign Egress Node (Target)** in the setup that follows.

2. **Get the pairing token** on that server:

       sudo hedioum-tunnel pairing-token

3. **Add it in the app**: paste the token (or scan the QR code from another Hedioum app)
   and press the big button. No server yet? In the app choose "No server yet? Set one up":
   it installs and sets up the server for you over SSH.

For a server ↔ server tunnel (hub, X-UI, gateway mode), see **[the server guide](docs/SERVER.md)**.

<a id="features"></a>

## 🌟 Features

- **16 disguises, coherent personas:** SSH, HTTPS, mail, databases and hosting/devops panels
  (cPanel, WHM, DirectAdmin, Grafana…), grouped into identities real admins would
  recognise. Unauthorized probes meet a real `sshd`, a panel login or a per-install web decoy.
- **Real certificates:** with a domain, an auto-renewing Let's Encrypt certificate;
  without one, a self-signed certificate or a DirectAdmin panel persona.
- **Modern encryption:** ChaCha20-Poly1305 keyed via HKDF from your token. The token never
  crosses the wire; channel-bound authentication defeats MITM.
- **Hard to profile:** fluctuating per-connection bandwidth caps, protocol-aware connection
  lifetimes and a per-install mix of disguises, so no two servers look alike.
- **Fast and self-healing:** Chaos Mesh pools scale on real bandwidth with zero-downtime
  draining; a multi-port connect race routes around a blocked port; BBR is on by default.
- **Full TCP + UDP, no DNS leak:** QUIC/HTTP3 and calls work, DNS is resolved on the foreign
  server, IPv6 is optional.
- **Blind relays:** put a server inside the country between the apps and the foreign server.
  Every stream is sealed between the app and the foreign server, so the relay sees neither the
  destination nor the content. The app picks the route itself and moves when one stops working.
- **Users:** give each person their own token, with limits on traffic, devices and time, and
  choose which relays they may use.
- **Whole networks:** TUN interface, transparent gateway mode, MikroTik/RouterOS and a tiny
  multi-arch Docker image.
- **Apps with a kill switch:** Android, Windows, macOS and Linux; signed one-click updates;
  the app can even set up your server over SSH, and update or restart it through the tunnel.
- **Easy to run:** one-line install, paste-one-token pairing, a terminal dashboard,
  rollback-safe self-update, speedtest/probe/IP-reputation checks, sharing port 443 with
  another service, and handing traffic to a local proxy (3x-ui / WARP).

<p>
  <img src="docs/screenshots/android-connected-en.png" height="320" alt="Android: connected">
  <img src="docs/screenshots/android-server-setup-en.png" height="320" alt="Android: set up a server over SSH">
  <img src="docs/screenshots/macos-menubar-en.png" height="320" alt="macOS menu bar">
  <img src="docs/screenshots/linux-connected-en.png" height="320" alt="Linux: connected">
</p>

<a id="docs"></a>

## 📚 Documentation

| Page | What's in it |
|---|---|
| 📱 **[Client apps](docs/CLIENTS.md)** | Getting started, installing on each platform, updates, uninstalling, troubleshooting, verifying a download |
| 🖥 **[Server](docs/SERVER.md)** | Install and update (also when GitHub is blocked), users, relays, non-interactive setup, diagnostics, dashboard, Docker, building from source |
| 🏗 **[How it works](docs/ARCHITECTURE.md)** | Architecture, topology and every feature in detail |
| 📡 **[MikroTik](docs/MIKROTIK.md)** | Whole-LAN gateway in a RouterOS container, step by step |
| 🚀 [Deployment](docs/DEPLOY.md) · [Disguises](docs/MIMICS.md) · [Port 443 / front proxy](docs/FRONT_PROXY.md) · [Local proxy egress](docs/EGRESS_UPSTREAM.md) · [CDN fronting](docs/CDN_FRONTING.md) · [Updates and signing](docs/UPDATES.md) | In-depth guides (English) |

<a id="support"></a>

## ☕ Support & Donate

If you found this project helpful for maintaining a free and open internet, and you want to support further development, consider buying the team a coffee!

**USDT (Tether) Donation Addresses:**
- **TRC20 (Tron):** TRhwZFoHRZ9oux4emFXTj63aib9nuC2J2J
- **BEP20 (BSC):** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **ERC20 (Ethereum):** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **TON (The Open Network):** UQCqq0wYNDVhq9AXAZ5vOQ2ZgMmP6O0UTgvU1YhNeIpkUp1s

Thank you for your support!

## 📄 License

[GPL-3.0](LICENSE).
