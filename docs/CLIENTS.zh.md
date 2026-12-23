🌐 **[🇬🇧 English](CLIENTS.md)** · **[🇮🇷 فارسی](CLIENTS.fa.md)** · **[🇷🇺 Русский](CLIENTS.ru.md)** · **🇨🇳 中文** · **[↩ 返回 README](../README.zh.md)**

# 📱 客户端应用

自 v0.12.0 起，Hedioum 有了自己的 Android、macOS、Windows 和 Linux 应用。它们把整部
手机或整台电脑直接接入你的**境外**服务器（foreign），既不需要伊朗境内的中枢，也不需要
单独的 SOCKS 或 VPN 客户端。应用在
**[最新版本](https://github.com/hedioum/Hedioum-Pool-Tunnel/releases/latest)** 中下载。
应用界面只有英文和波斯文，因此下文按钮名称保留英文。

<p>
  <img src="screenshots/android-add-server-en.png" width="200" alt="Add server">
  <img src="screenshots/android-server-setup-en.png" width="200" alt="Set up a server">
  <img src="screenshots/android-connected-en.png" width="200" alt="Connected">
  <img src="screenshots/android-speed-test-en.png" width="200" alt="Speed test">
</p>

<a id="getting-started"></a>

## 快速上手

1. **在境外服务器上获取配对令牌：**

       sudo hedioum-tunnel pairing-token            # add --public-ip IP if the detected address is wrong

   管理面板中也有：Advanced Settings →「Pairing token for the hub」。v0.11.1 的服务器还没有
   这条命令：请先运行 `sudo hedioum-tunnel update`，或使用旧的 32 位 Auth Token 加上服务器
   地址。
2. **为你的设备安装应用**（见下文）。
3. **添加服务器。** 粘贴令牌；或扫描另一个 Hedioum 应用在「Share this server」中显示的
   二维码：Android 用摄像头，电脑端应用从图片中读取二维码。在 v0.13 及更新的服务器上，Share
   会为你分享的对象创建单独的用户，以便日后限制或删除（[用户](SERVER.zh.md#users)）。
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

<a id="route"></a>

**路线（v0.14）。** 如果服务器的所有者添加了中继（relay：位于伊朗境内、把隧道转到服务器的
机器，见 [Relays](SERVER.md#relays)），一台服务器就有不止一条路线：Direct（服务器本身）和每个
中继。在服务器列表的 “Route to this server” 中选择（macOS：Share 和 Users 旁的 Route 按钮）。
Auto（推荐）会把每条路线测一次，留在能用的那条上，它不能用时就换下一条；中继在线但它后面的
服务器不响应时也会换。数据卡片会显示正在使用的路线；经过中继时，延迟会分两段显示：到中继，
以及经中继到服务器。更新和重启你自己的服务器总是直接发往服务器本身，从不经过中继。

(In English for now:) A relay cannot read what it carries: each stream is sealed between
the app and the server with your own key. With no other route to move to, the app says
"the relay answers, but the server does not answer through it" instead of connected,
and keeps trying.

<a id="install"></a>

## 安装

**Android.** 安装 `arm64` 的 APK；若提示不兼容，改用 `armv7`。允许从你打开文件的应用
安装。若 Play Protect 警告，选择「更多详情」→「仍然安装」。打开 Hedioum，添加服务器，
按下大按钮并允许 VPN。小米、华为、OPPO 和 vivo 还需开启「自启动」。

**macOS.** 打开 dmg，把 Hedioum 拖入「应用程序」。首次启动会被拒绝，因为应用未在 Apple
注册：打开「系统设置」→「隐私与安全性」→「仍要打开」。点击菜单栏中的盾牌，再点
**Install**，然后添加服务器。

如果没有 "Open Anyway" 按钮，或 macOS 提示应用已损坏（damaged），请在 Terminal 中运行 `xattr -dr com.apple.quarantine /Applications/Hedioum.app`，然后重新打开应用。只需一次；应用内更新不需要这样做。

<p><img src="screenshots/macos-menubar-en.png" width="240" alt="macOS 菜单栏中的 Hedioum"></p>

**Windows.** 运行安装程序并同意管理员权限提示。若 SmartScreen 警告，选择「更多信息」→
「仍要运行」。从开始菜单打开 Hedioum 并添加服务器。

<p><img src="screenshots/windows-details-en.png" width="240" alt="Windows 上的 Hedioum 及连接详情"></p>

**Linux.** 已在 Ubuntu 22.04、24.04 和 26.04，Debian 12 和 13，Fedora 以及 Arch 上测试。

    sudo apt install ./hedioum-client-X.Y.Z-linux-amd64.deb    # Debian, Ubuntu
    sudo dnf install ./hedioum-client-X.Y.Z-linux-amd64.rpm    # Fedora
    # Others, such as Arch: install nftables and gtk3 first
    tar xzf hedioum-client-X.Y.Z-linux-amd64.tar.gz && cd hedioum-client-X.Y.Z-linux-amd64 && sudo ./install.sh

然后从应用菜单打开 **Hedioum**。关闭窗口不会断开连接。无窗口时使用 `hedioum-client help`。

<p><img src="screenshots/linux-connected-en.png" width="240" alt="Linux 上的 Hedioum，已连接"></p>

<a id="updates"></a>

## 更新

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

<a id="uninstall"></a>

## 卸载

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

<a id="troubleshooting"></a>

## 故障排除

- **macOS 无法打开 Hedioum**（提示 "damaged"，或没有 "Open Anyway" 按钮）：在 Terminal 中运行
  `xattr -dr com.apple.quarantine /Applications/Hedioum.app`，然后重新打开应用。
- **崩溃或强制退出后网络仍被阻断：**
  - Linux：`sudo hedioum-client repair`
  - macOS：`sudo /Applications/Hedioum.app/Contents/MacOS/hedioum-client repair`
  - Windows，在以管理员身份打开的终端中：
    `& "C:\Program Files\Hedioum\hedioum-client.exe" repair`
- **给支持人员的报告：** Settings →「Save report」，或 `hedioum-client diag`（macOS 和 Windows 上使用上面的完整路径）。报告中不含
  令牌或密钥。

<a id="verify"></a>

## 校验下载

每个版本都附有 `SHA256SUMS` 以及用 minisign 签名的全部文件清单
（`hedioum-manifest.json` + `.minisig`）。先用项目公钥验证签名，再将文件的 SHA-256 与
清单中对应的行比对：

    minisign -V -P RWQ9xQzRP028etQEpQc3qVFyVs9TtGWJKOTGtd6aChCXNi7zeXGhqOr2 -m hedioum-manifest.json
    sha256sum FILE && grep '"FILE"' hedioum-manifest.json     # macOS: shasum -a 256 FILE

在 Windows 上，`Get-FileHash FILE` 以大写字母输出 SHA-256，比对时请忽略大小写。Android
可用 `apksigner verify --print-certs FILE.apk` 查看发布证书。公钥也在
[packaging/minisign.pub](../packaging/minisign.pub) 中。应用在安装每次更新前都会做同样的
校验。详见 **[docs/UPDATES.md](UPDATES.md)**。
