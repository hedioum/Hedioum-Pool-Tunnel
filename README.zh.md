# Hedioum Pool Tunnel

[![Latest release](https://img.shields.io/github/v/release/hedioum/Hedioum-Pool-Tunnel?color=blue&label=release)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/total?color=brightgreen&label=downloads)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)
[![License: GPL-3.0](https://img.shields.io/github/license/hedioum/Hedioum-Pool-Tunnel?color=blue)](LICENSE)
[![CI](https://img.shields.io/github/actions/workflow/status/hedioum/Hedioum-Pool-Tunnel/ci.yml?branch=main&label=CI)](https://github.com/hedioum/Hedioum-Pool-Tunnel/actions/workflows/ci.yml)
[![Stars](https://img.shields.io/github/stars/hedioum/Hedioum-Pool-Tunnel?style=flat)](https://github.com/hedioum/Hedioum-Pool-Tunnel/stargazers)

🌐 **[🇬🇧 English](README.md)** · **[🇮🇷 فارسی](README.fa.md)** · **[🇷🇺 Русский](README.ru.md)** · **🇨🇳 中文** · **[网站](https://hedioum.github.io/Hedioum-Pool-Tunnel/)**

Hedioum Pool Tunnel 让你的流量躲过基于 DPI 的网络审查（翻墙 / 科学上网）。它的加密隧道看起来
就像普通的 SSH、HTTPS、邮件、数据库或主机面板流量。它有三种用法：

- **服务器 ↔ 服务器：** 受审查网络内的中枢把流量经隧道送到境外服务器——供 X-UI / SOCKS
  用户、TUN 接口、整个局域网（网关模式）或 MikroTik 路由器使用。
- **设备 → 服务器：** Android、Windows、macOS 和 Linux 应用把手机或电脑直接连到境外服务器，
  无需中枢。
- **设备 → 中继 → 服务器（v0.14+）：** 受审查网络内的中继把应用的流量送到境外服务器，但无法
  读取其内容。

```text
服务器 ↔ 服务器   用户 ─▶ [ 中枢 ] ══ 伪装隧道 ══▶ [ 境外服务器 ] ─▶ 互联网
                  (X-UI, SOCKS, TUN, 整个局域网, MikroTik)
设备 → 服务器     [ Hedioum 应用 ] ══ 伪装隧道 ══▶ [ 境外服务器 ] ─▶ 互联网
                  (Android, Windows, macOS, Linux)
经过中继          [ Hedioum 应用 ] ══▶ [ 中继，无法读取 ] ══▶ [ 境外服务器 ] ─▶ 互联网
```

<a id="quick-access"></a>

## 🧭 快速入口

| 我想要… | 适用于 |
|---|---|
| 📱 **[应用](#download)** · Android · Windows · macOS · Linux | 把手机或电脑连到你的服务器 |
| 🖥 **[服务器](docs/SERVER.zh.md)** · 一键安装、CLI、管理面板 | 搭建境外服务器，如有需要再加一个中枢 |
| 🔁 **[中继](docs/SERVER.zh.md#relays)** · `setup-relay` | 位于境内、介于应用与境外服务器之间的服务器 |
| 📡 **[MikroTik](docs/MIKROTIK.zh.md)** · RouterOS 容器 | 直接在路由器上让整个局域网走隧道 |
| 🐳 **[Docker](docs/SERVER.zh.md#docker)** · `ghcr.io/hedioum/pool-tunnel` | 在容器中运行中枢 |
| 🔧 **[从源码构建](docs/SERVER.zh.md#build)** | 自己编译二进制 |

<a id="download"></a>

## ⬇️ 下载

| 平台 | 下载（含下载次数） | 要求 |
|---|---|---|
| 🤖 **Android** | [![arm64 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-0.13.1-android-arm64.apk?displayAssetName=false&label=arm64%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-0.13.1-android-arm64.apk) [![armv7 APK](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-0.13.1-android-armv7.apk?displayAssetName=false&label=armv7%20APK&logo=android&color=3DDC84&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-0.13.1-android-armv7.apk) | Android 9+（旧手机用 armv7） |
| 🪟 **Windows** | [![x64 installer](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-windows-x64-setup.exe?displayAssetName=false&label=x64%20installer&color=0078D4&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-windows-x64-setup.exe) | Windows 10 1809 / 11，x64 |
| 🍎 **macOS** | [![DMG](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/Hedioum-0.13.1.dmg?displayAssetName=false&label=universal%20DMG&logo=apple&color=555555&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/Hedioum-0.13.1.dmg) | macOS 13+，Apple 芯片或 Intel |
| 🐧 **Linux amd64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-amd64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-amd64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-amd64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-amd64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-amd64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-amd64.tar.gz) | systemd；Ubuntu、Debian、Fedora、Arch |
| 🐧 **Linux arm64** | [![deb](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-arm64.deb?displayAssetName=false&label=deb&logo=debian&color=A81D33&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-arm64.deb) [![rpm](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-arm64.rpm?displayAssetName=false&label=rpm&logo=fedora&color=294172&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-arm64.rpm) [![tar.gz](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-client-0.13.1-linux-arm64.tar.gz?displayAssetName=false&label=tar.gz&logo=linux&color=333333&style=for-the-badge)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-client-0.13.1-linux-arm64.tar.gz) | systemd；Ubuntu、Debian、Fedora、Arch |
| 🖥 **服务器** | `bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)` <br> 或二进制： [![amd64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-tunnel?displayAssetName=false&label=amd64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-tunnel) [![arm64](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-tunnel-arm64?displayAssetName=false&label=arm64&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-tunnel-arm64) [![armv7](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/v0.13.1/hedioum-tunnel-armv7?displayAssetName=false&label=armv7&logo=linux&color=333333)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/download/v0.13.1/hedioum-tunnel-armv7) | 带 systemd 的 Linux VPS，root 运行 |

旧版本与全部文件：**[所有版本](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)** ·
每个版本都已签名：**[校验下载](docs/CLIENTS.zh.md#verify)** ·
各平台安装说明：**[客户端应用](docs/CLIENTS.zh.md#install)**。

<a id="quick-start"></a>

## 🚀 快速开始

1. **安装服务器**：在受审查网络之外的 VPS 上以 root 运行：

       bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

   然后在随后的设置中选择 **Foreign Egress Node (Target)**。

2. **在该服务器上获取配对令牌**（pairing token）：

       sudo hedioum-tunnel pairing-token

3. **在应用中添加**：粘贴令牌（或扫描另一个 Hedioum 应用显示的二维码），然后按下大按钮。
   还没有服务器？在应用中选择「No server yet? Set one up」，它会通过 SSH 为你安装并配置服务器。

服务器 ↔ 服务器隧道（中枢、X-UI、网关模式）见 **[服务器指南](docs/SERVER.zh.md)**。

<a id="features"></a>

## 🌟 特性

- **16 种伪装，一致的人格：** SSH、HTTPS、邮件、数据库与主机/运维面板（cPanel、WHM、
  DirectAdmin、Grafana……），组合成真实管理员能认出的身份。未授权探测只会看到真实 `sshd`、
  面板登录页或每台唯一的网页诱饵。
- **真实证书：** 有域名时使用自动续期的 Let's Encrypt 证书；没有时使用自签名证书或
  DirectAdmin 面板人格。
- **现代加密：** ChaCha20-Poly1305，密钥由 HKDF 从你的令牌派生。令牌从不在链路上传输；
  信道绑定认证可防 MITM。
- **难以识别：** 每条连接的带宽上限浮动、连接寿命随协议而定、每台安装的伪装组合各不相同——
  没有两台服务器看起来一样。
- **快速且自愈：** Chaos Mesh 连接池按真实带宽伸缩，零中断排空；多端口连接竞速绕开被封端口；
  默认启用 BBR。
- **完整 TCP + UDP，无 DNS 泄漏：** QUIC/HTTP3 与语音视频通话可用，DNS 在境外服务器解析，
  IPv6 可选。
- **看不到内容的中继：** 在境内放一台服务器，介于应用与境外服务器之间。每条数据流都在应用与
  境外服务器之间单独加密，中继既看不到目的地，也看不到内容。应用会自动选择路线，某条路线失效
  时自动切换。
- **用户：** 给每个人自己的令牌，可限制流量、设备数和有效期，并决定他能使用哪些中继。
- **整网接入：** TUN 接口、透明网关模式、MikroTik/RouterOS，以及极小的多架构 Docker 镜像。
- **带断网保护的应用：** Android、Windows、macOS 与 Linux；已签名的一键更新；应用甚至能通过
  SSH 为你搭建服务器，并通过隧道更新或重启它。
- **易于运维：** 一键安装、粘贴一个令牌即可配对、终端管理面板、可回滚的自更新、
  speedtest/probe/IP 信誉检查、与其他服务共用 443 端口，以及把流量交给本地代理（3x-ui / WARP）。

<p>
  <img src="docs/screenshots/android-connected-en.png" height="320" alt="Android：已连接">
  <img src="docs/screenshots/android-server-setup-en.png" height="320" alt="Android：通过 SSH 搭建服务器">
  <img src="docs/screenshots/macos-menubar-en.png" height="320" alt="macOS 菜单栏">
  <img src="docs/screenshots/linux-connected-en.png" height="320" alt="Linux：已连接">
</p>

<a id="docs"></a>

## 📚 文档

| 页面 | 内容 |
|---|---|
| 📱 **[客户端应用](docs/CLIENTS.zh.md)** | 快速上手、各平台安装、更新、卸载、故障排除、校验下载 |
| 🖥 **[服务器](docs/SERVER.zh.md)** | 安装与更新（含 GitHub 被封时）、用户、中继、非交互式配置、诊断、管理面板、Docker、从源码构建 |
| 🏗 **[工作原理](docs/ARCHITECTURE.zh.md)** | 架构、拓扑以及全部特性的详细说明 |
| 📡 **[MikroTik](docs/MIKROTIK.zh.md)** | 在 RouterOS 容器中为整个局域网做网关，分步说明 |
| 🚀 [Deployment](docs/DEPLOY.md) · [Disguises](docs/MIMICS.md) · [Port 443 / front proxy](docs/FRONT_PROXY.md) · [Local proxy egress](docs/EGRESS_UPSTREAM.md) · [CDN fronting](docs/CDN_FRONTING.md) · [Updates and signing](docs/UPDATES.md) | 深入指南（英文） |

<a id="support"></a>

## ☕ 支持

如果这个项目对维护自由开放的互联网有帮助，欢迎给团队买杯咖啡（USDT）：
- **TRC20:** TRhwZFoHRZ9oux4emFXTj63aib9nuC2J2J
- **BEP20 / ERC20:** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **TON:** UQCqq0wYNDVhq9AXAZ5vOQ2ZgMmP6O0UTgvU1YhNeIpkUp1s

感谢支持！🙏

## 📄 许可证

[GPL-3.0](LICENSE).
