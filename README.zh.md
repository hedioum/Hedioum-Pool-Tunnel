# Hedioum 动态连接池隧道 (Chaos Mesh)

[![Downloads](https://img.shields.io/github/downloads/hedioum/Hedioum-Pool-Tunnel/total?color=brightgreen&label=downloads)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases)
[![Latest release](https://img.shields.io/github/v/release/hedioum/Hedioum-Pool-Tunnel?color=blue&label=release)](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)
[![Stars](https://img.shields.io/github/stars/hedioum/Hedioum-Pool-Tunnel?style=flat)](https://github.com/hedioum/Hedioum-Pool-Tunnel/stargazers)

🌐 **[🇬🇧 English](README.md)** · **[🇮🇷 فارسی](README.fa.md)** · **[🇷🇺 Русский](README.ru.md)** · **🇨🇳 中文**

Hedioum 是一款高性能、企业级的连接多路复用隧道，用于**绕过严格的深度包检测（DPI）与网络审查（翻墙 / 科学上网）**，并在高负载下避免 TCP 雪崩。它把加密的 VLESS/Trojan 流量包裹进动态伸缩的连接池中，这些连接佩戴一个**由 16 种伪装组成的军火库**——**SSH、TLS/HTTPS、邮件（SMTP/IMAP/SMTPS/IMAPS）、数据库（PostgreSQL/MySQL），以及托管/运维面板（cPanel、WHM、Webmail、DirectAdmin、Docker Registry、Grafana、Prometheus）**——并组装成一致的服务器**人格（persona）**，运行在现代认证加密之上。它还提供可选的操作系统级 **TUN 接口**与**透明网关模式**，并可**运行在 MikroTik/RouterOS 与 Docker** 中——无需改动任何设备即可把整段局域网经由伪装隧道路由出去。

> 架构：客户端 → Xray 面板（境内）→ **Hedioum 中枢（境内）** → 伪装隧道 → **境外出口节点** → 自由互联网。
> 出口节点生成令牌；先安装出口节点，再安装境内节点。

## 🌟 主要特性

- **Chaos Mesh 动态均衡：** 用「最少负载」算法取代简单轮询，按实时带宽（Mbps）而非仅连接数来扩缩物理连接。
- **抗 DPI（浮动限速）：** 每条物理连接在随机浮动的带宽上限下运行，打破静态特征，使流量看起来像普通、嘈杂的互联网流量。
- **零中断连接排空（Draining）：** 缩容时空闲连接进入 `Draining` 状态，等待其上逻辑流自然结束再关闭，用户无掉线、无卡顿。
- **认证加密（ChaCha20-Poly1305）：** 传输层由 HKDF 从你的令牌派生密钥的现代 AEAD 流保护。**令牌从不在链路上发送**，同时用作密钥，被动观察者只能看到随机盐 + 密文。
- **真实证书（Let's Encrypt）或 DirectAdmin 伪装：** 为节点指定域名（`--domain`）即可获得**自动续期的真实 Let's Encrypt 证书**（ACME，带 DNS A/AAAA 预检、自愈续期、以及安全的自签名回退）；无域名时使用自签名。节点还可佩戴 **DirectAdmin 控制面板伪装**：在 **2222 端口**提供像素级还原的 DirectAdmin *Evolution* 登录页（明/暗主题，资源内嵌于二进制），此处自签名证书是「正常」的。
- **协议感知的连接生命周期：** 除原始流量外，最强的隧道特征是「协议 × 连接存活时间」。SSH 是长寿命的主干；每条非 SSH 伪装都是辅助连接，具有**随机的 5–60 分钟寿命 + 1–5 GB 传输额度**，随后排空并churn 到全新连接。每台服务器的时序由其密钥派生，彼此各不相同。
- **完整 TCP + UDP：** 单个本地 SOCKS5 端口同时服务 TCP（CONNECT）与 UDP（ASSOCIATE），因此 QUIC/HTTP3、DNS、语音/视频通话可用。UDP 走独立子连接池，与 TCP 隔离；节点间从不出现裸 UDP——它被封装在伪装的 TCP 链路里。
- **可选 IPv6：** 节点间链路与出口可用 IPv6（`egress_ip_mode`：`ipv4` 默认 / `ipv6` / `dual`），默认不泄露服务器的 IPv6 身份。
- **可选 TUN 模式 + 无泄漏 DNS：** 除 SOCKS5 端口外，每个节点还可暴露一个操作系统级 **TUN 接口**（`--tun`），让隧道能当作普通网络接口使用；外加一个 **`:53` DNS 转发器**（`--dns`），通过隧道解析（无本地泄漏）。它是 per-node 的（各自的接口 + `/24`）、可选，且**永不成为主机默认路由**——因此中枢自身的出口与 SSH 保持直连。TUN 引擎（在节点 SOCKS 之上的 gVisor 用户态协议栈）不需要外部 `ip` 程序，因此在 `FROM scratch` 容器内也能工作。
- **透明网关模式（路由整个局域网）：** 通过 `--gateway`，一个枢纽——尤其是 **MikroTik/RouterOS** 上或任意 Linux 路由器上的单个容器——变成透明的 L3 网关：局域网设备仍以路由器为网关，你把想走隧道的流量**打标 + 路由**到容器（正是 WireGuard/L2TP 模式），整段局域网便经由伪装隧道出口——**无需改动任何设备、无需外部代理**。基于 TUN 引擎；用 netlink 路由（`iif` 规则 + `ip_forward`）并带 RouterOS 7.22 防护。**已在真实 RouterOS CHR 和普通 Linux 路由器上端到端验证**（局域网客户端出口 IP = 境外节点，TCP+UDP，无 DNS 泄漏，不锁死访问）。
- **运行于 MikroTik / Docker：** 以极小的多架构（`amd64/arm64/armv7`）`FROM scratch` 镜像（~17 MB）发布于 `ghcr.io/hedioum/pool-tunnel`，**已在 RouterOS 容器中验证运行，TUN 与网关模式均可用**——见分步 **[MikroTik 指南](docs/MIKROTIK.zh.md)**。
- **可插拔协议伪装——16 种军火库：** 一个节点同时监听多种伪装。**SSH**（逐字节镜像主机自身 `sshd` 的真实 SSH-2.0 banner）；**隐式 TLS** 于 **TLS/HTTPS**、**HTTPS-alt（:8443）**、**SMTPS/IMAPS（465/993）**、一个 **Docker Registry（:5000）**、**Grafana（:3000）**、**Prometheus（:9090）**，以及 **cPanel / WHM / Webmail** 面板（`:2083/2087/2096`，真实的 `cpsrvd` 服务器头与像素级还原的登录页）；**STARTTLS** 于 **SMTP/IMAP（587/143）**、**PostgreSQL（:5432）** 与 **MySQL（:3306）**（真实的协议序言——`SSLRequest`、MySQL v10 问候——在升级到 TLS 之前）；以及 **DirectAdmin** 面板（:2222）。中枢以**每台独特的浮动分布**在它们之间分散物理连接（Chaos Mesh v2）。未授权探测会被路由到与协议相符的诱饵——真实 `sshd`、真实面板登录页，或 `Server`/`ETag`/`Last-Modified` **每台唯一**的网页人格；**80 端口**也运行诱饵，让裸 IP 在信誉扫描器眼里像普通网站主机。
- **一致的服务器人格（Persona）：** 节点可以佩戴一个**人格**而非随机伪装组合——一个真实管理员能认出的自洽身份：**`cpanel`**（TLS + cPanel/WHM/Webmail）、**`directadmin`**（TLS + DirectAdmin）或 **`devops`**（TLS + HTTPS-alt + Docker + Grafana + Prometheus）。每个人格是 **SSH + 9 个一致的伪装**，由节点令牌确定性地派生（因此中枢能从共享令牌推导出完全相同的集合），并有一致性规则确保不兼容的面板永不同时出现。用 `--persona cpanel|directadmin|devops` 选择，或 `--persona auto`。
- **仅需粘贴的接入（v2 配对令牌）：** `setup-foreign` 打印一个自包含的**配对令牌**（base64url），已携带出口 IP、每个 伪装→端口 映射、人格与认证密钥——因此中枢只需粘贴一行即可接入：`setup-iran --token <PAIRING_TOKEN> --socks-port 40001`。无需手动 `--target-ip`/`--mimics`/`--persona`。
- **多端口连接竞速（connect-race）：** 中枢以「无害优先」的加权竞速并结合每端点可达性记忆（冷却/退避）在一个节点的所有伪装端口上拨号；因此若某个端口（如 `:22`）在你的链路上被封或限速，隧道仍会经由其他端口建立并自动恢复。
- **设计上不泄露 DNS：** SOCKS5 入口把**目标域名**（而非本地解析出的 IP）透传进隧道，DNS 在**境外节点**解析——客户端设为远程 DNS（`domainStrategy: AsIs`）即可。
- **信道绑定令牌认证（无双重加密）：** TLS 伪装用绑定到服务器实时证书指纹的 HMAC 认证对端，**证明持有令牌却从不发送它**，同时只保留**单层**加密以获得统一高吞吐。客户端用 **uTLS**，按端口使用真实用户会用的客户端 ClientHello（Web 端口用 Chrome，邮件端口用邮件客户端，数据库端口用 Go 驱动）。
- **吞吐工程：** 安装时启用 BBR + `fq`，Yamux 流窗口放宽到 16MB，内置 `speedtest` 与 `probe` 命令。

## 🚀 安装与更新

先安装**境外（出口）节点**以生成境内节点所需的令牌。完整指南见 **[docs/DEPLOY.md](docs/DEPLOY.md)**。

### 一键安装（GitHub 可达时）
在每台 VPS 以 root 运行（先境外）：

    bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

### 非交互式（自动化）

    hedioum-tunnel install
    hedioum-tunnel setup-foreign --persona auto --move-ssh --domain vpn.example.com   # 境外；打印配对令牌
    hedioum-tunnel setup-iran   --alias DE-01 --token <PAIRING_TOKEN> --socks-port 40001   # 粘贴令牌；加 --tun --dns 可暴露 TUN 接口
    systemctl start hedioum.service

`--persona auto|cpanel|directadmin|devops` 选择一个一致的身份（SSH + 9 个伪装）；`--mimics all`（或逗号分隔列表）仍可用于显式集合。`setup-foreign` 打印自包含的**配对令牌**——把它粘贴到 `setup-iran`，出口 IP、端口与人格便会自动配置好（无需 `--target-ip`/`--mimics`）。`--domain` 可选（真实 Let's Encrypt 证书）。在中枢上加 `--tun`（与 `--dns`）以暴露一个 TUN 接口 + 无泄漏的 `:53` 解析器。

**就地编辑节点**（仅改你传入的字段；令牌保持不变，除非 `--token`/`--rotate-token`）：

    hedioum-tunnel edit-foreign --tls-port 2087 --decoy-style directadmin   # 境外
    hedioum-tunnel edit-node --alias DE-01 --bw 12                          # 境内中枢

### 诊断

    hedioum-tunnel probe     --node DE-01       # 每种伪装的可达性（中枢）
    hedioum-tunnel speedtest --node DE-01       # 真实的无整形出口吞吐（中枢）
    hedioum-tunnel check-ip                     # 出口 IP 信誉：CLEAN / LIKELY-FLAGGED（境外；在 hub 上经 --node 的隧道检测）

## ⚙️ 管理面板

随时从终端运行交互式面板：

    hedioum-tunnel

可查看活动连接池与每节点端点、监控实时日志、动态**添加/编辑/删除**节点、运行 speedtest / probe / check-ip、安全自更新、彻底卸载。

## 📱 客户端应用

自 v0.12.0 起，Hedioum 有了自己的 Android、macOS、Windows 和 Linux 应用。它们把整部
手机或整台电脑直接接入你的**境外**服务器（foreign），既不需要伊朗境内的中枢，也不需要
单独的 SOCKS 或 VPN 客户端。应用在
**[最新版本](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)** 中下载。
应用界面只有英文和波斯文，因此下文按钮名称保留英文。

<p>
  <img src="docs/screenshots/android-add-server-en.png" width="200" alt="Add server">
  <img src="docs/screenshots/android-server-setup-en.png" width="200" alt="Set up a server">
  <img src="docs/screenshots/android-connected-en.png" width="200" alt="Connected">
  <img src="docs/screenshots/android-speed-test-en.png" width="200" alt="Speed test">
</p>

### 快速上手

1. **在境外服务器上获取配对令牌：**

       sudo hedioum-tunnel pairing-token            # add --public-ip IP if the detected address is wrong

   管理面板中也有：Advanced Settings →「Pairing token for the hub」。v0.11.1 的服务器还没有
   这条命令：请先运行 `sudo hedioum-tunnel update`，或使用旧的 32 位 Auth Token 加上服务器
   地址。
2. **为你的设备安装应用**（见下文）。
3. **添加服务器。** 粘贴令牌；或扫描另一个 Hedioum 应用在「Share this server」中显示的
   二维码：Android 用摄像头，电脑端应用从图片中读取二维码。
4. **按下大按钮。** 应用随即连接，并在隧道断开时阻断网络。

**还没有服务器？** 选择「No server yet? Set one up」，应用会通过 SSH 为你安装并配置服务器。
需要一台位于伊朗境外、全新安装的 Ubuntu 或 Debian 服务器及其 root 登录信息，且该服务器
要能访问 GitHub，以下载服务器程序及其签名清单。

| 平台 | 最低系统 | 文件 | 安装 | 断网保护 · 托盘 · 更新 |
|---|---|---|---|---|
| **Android** | Android 9 | `hedioum-X.Y.Z-android-arm64.apk`（旧手机用 `…-armv7.apk`） | 打开 APK | VPN 服务 · 通知 + 快捷设置磁贴 · 已签名；经 Android 安装器安装 |
| **macOS** | macOS 13，Apple 芯片或 Intel | `Hedioum-X.Y.Z.dmg` | 拖入「应用程序」 | pf · 菜单栏 · 已签名；每天检查，一键更新（可选自动） |
| **Windows** | Windows 10 1809 / 11，x64 | `hedioum-client-X.Y.Z-windows-x64-setup.exe` | 运行安装程序 | WFP · 托盘 · 已签名；每天检查，一键更新（可选自动） |
| **Linux** | 带 systemd 的 amd64 / arm64 | `hedioum-client-X.Y.Z-linux-<arch>.deb`、`.rpm` 或 `.tar.gz` | 包管理器 | nftables · 托盘（桌面支持时）· 已签名；每天检查，一键更新（可选自动） |

隧道断开时，每个应用都会有意阻断网络（断网保护）。要不经隧道上网，请关闭应用。每个
应用都会显示出口地址及其国家、延迟、每个端口的状态和测速；隧道的速度与显眼程度由你
选择（Careful / Balanced / Fast）。

### 安装

**Android.** 安装 `arm64` 的 APK；若提示不兼容，改用 `armv7`。允许从你打开文件的应用
安装。若 Play Protect 警告，选择「更多详情」→「仍然安装」。打开 Hedioum，添加服务器，
按下大按钮并允许 VPN。小米、华为、OPPO 和 vivo 还需开启「自启动」。

**macOS.** 打开 dmg，把 Hedioum 拖入「应用程序」。首次启动会被拒绝，因为应用未在 Apple
注册：打开「系统设置」→「隐私与安全性」→「仍要打开」。点击菜单栏中的盾牌，再点
**Install**，然后添加服务器。

<p><img src="docs/screenshots/macos-menubar-en.png" width="240" alt="macOS 菜单栏中的 Hedioum"></p>

**Windows.** 运行安装程序并同意管理员权限提示。若 SmartScreen 警告，选择「更多信息」→
「仍要运行」。从开始菜单打开 Hedioum 并添加服务器。

<p><img src="docs/screenshots/windows-details-en.png" width="240" alt="Windows 上的 Hedioum 及连接详情"></p>

**Linux.** 已在 Ubuntu 22.04、24.04 和 26.04，Debian 12 和 13，Fedora 以及 Arch 上测试。

    sudo apt install ./hedioum-client-X.Y.Z-linux-amd64.deb    # Debian, Ubuntu
    sudo dnf install ./hedioum-client-X.Y.Z-linux-amd64.rpm    # Fedora
    # Others, such as Arch: install nftables and gtk3 first
    tar xzf hedioum-client-X.Y.Z-linux-amd64.tar.gz && cd hedioum-client-X.Y.Z-linux-amd64 && sudo ./install.sh

然后从应用菜单打开 **Hedioum**。关闭窗口不会断开连接。无窗口时使用 `hedioum-client help`。

<p><img src="docs/screenshots/linux-connected-en.png" width="240" alt="Linux 上的 Hedioum，已连接"></p>

### 更新

应用每天检查一次新版本（可在设置中选 daily、weekly 或 never），并显示 **Update** 按钮。
「Update automatically」默认关闭，需你自行开启。安装前，应用会校验版本的签名和文件的
SHA-256，且绝不安装更旧的版本。

- **macOS** 只更新位于 `/Applications` 中的副本。
- **Windows** 只更新由安装程序安装的副本。
- **Android** 下载并校验文件，再由你在 Android 安装器中确认。
- **Android 测试版用户：需卸载一次。** 发布密钥已更换，Android 不会就地更新测试版。卸载
  会删除已保存的服务器，之后请重新添加。

全部使用同一版本：服务器与所有应用共用一个版本号，并在同一个版本中发布。应用搭建或更新
服务器时，安装的是与自身同一版本的服务器程序；若服务器比应用旧或新，应用会提示你。

### 卸载

- **Android：** 像其他应用一样卸载。
- **macOS：** Settings →「Remove Hedioum…」（或
  `sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client uninstall`）。这会删除
  服务和已保存的服务器。然后把 Hedioum 从「应用程序」拖到废纸篓。
- **Windows：** 「设置」→「应用」→ Hedioum →「卸载」。这会删除服务、网络驱动、防火墙
  规则和已保存的服务器。
- **Linux：** `sudo apt remove hedioum-client` 保留已保存的服务器，
  `sudo apt purge hedioum-client` 连同它们一起删除；`sudo dnf remove hedioum-client`
  会删除它们。tar.gz 安装的，在解压出的文件夹中运行 `sudo ./uninstall.sh`（若已删除该
  文件夹，请重新解压）。
- **服务器：** `sudo hedioum-tunnel uninstall`。

### 故障排除

- **崩溃或强制退出后网络仍被阻断：**
  - Linux：`sudo hedioum-client repair`
  - macOS：`sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client repair`
  - Windows，在以管理员身份打开的终端中：
    `& "C:\Program Files\Hedioum\hedioum-client.exe" repair`
- **给支持人员的报告：** Settings →「Save report」，或 `hedioum-client diag`（macOS 和 Windows 上使用上面的完整路径）。报告中不含
  令牌或密钥。

### 校验下载

每个版本都附有 `SHA256SUMS` 以及用 minisign 签名的全部文件清单
（`hedioum-manifest.json` + `.minisig`）。先用项目公钥验证签名，再将文件的 SHA-256 与
清单中对应的行比对：

    minisign -V -P RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2 -m hedioum-manifest.json
    sha256sum FILE && grep '"FILE"' hedioum-manifest.json     # macOS: shasum -a 256 FILE

在 Windows 上，`Get-FileHash FILE` 以大写字母输出 SHA-256，比对时请忽略大小写。Android
可用 `apksigner verify --print-certs FILE.apk` 查看发布证书。公钥也在
[packaging/minisign.pub](packaging/minisign.pub) 中。应用在安装每次更新前都会做同样的
校验。详见 **[docs/UPDATES.md](docs/UPDATES.md)**。

## 🐳 Docker 与 MikroTik

Hedioum 以极小的多架构（`amd64/arm64/armv7`）`FROM scratch` 镜像（~17 MB）发布于
`ghcr.io/hedioum/pool-tunnel`。在容器中运行中枢：

    docker run -d --name hedioum --restart unless-stopped \
      --cap-add NET_ADMIN --device /dev/net/tun \
      -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest

（仅 SOCKS 模式既不需要该 cap 也不需要该 device。）先用一次性运行写入配置，例如
`docker run --rm -v /etc/hedioum:/etc/hedioum ghcr.io/hedioum/pool-tunnel:latest setup-iran
--alias FR --token <PAIRING_TOKEN> --socks-port 40001 --tun --dns`。镜像没有 shell，但你仍可
通过 `docker exec hedioum hedioum-tunnel test --node FR` 运行任意子命令（speedtest、probe、
edit-node……）；改配置后用 `docker restart hedioum` 生效。

**在 MikroTik/RouterOS 上**，同一镜像运行于 RouterOS 容器中——TUN 与**网关模式**均可用。开启
`--gateway`，然后在路由器上只需把流量 `mark` 并 `route` 到容器的 veth IP，即可让**整段局域网**
走隧道（无需改动任何设备）。从一台全新路由器开始的完整分步指南：**[docs/MIKROTIK.zh.md](docs/MIKROTIK.zh.md)**。

## 🛠 从源码构建

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make all        # linux amd64 + arm64

## ☕ 支持

如果这个项目对维护自由开放的互联网有帮助，欢迎给团队买杯咖啡（USDT）：
- **TRC20:** TRhwZFoHRZ9oux4emFXTj63aib9nuC2J2J
- **BEP20 / ERC20:** 0x051e31cb70076854C0b62F816d5a89D3def4A22E
- **TON:** UQCqq0wYNDVhq9AXAZ5vOQ2ZgMmP6O0UTgvU1YhNeIpkUp1s

感谢支持！🙏
