🌐 **[🇬🇧 English](SERVER.md)** · **[🇮🇷 فارسی](SERVER.fa.md)** · **[🇷🇺 Русский](SERVER.ru.md)** · **🇨🇳 中文** · **[↩ 返回 README](../README.zh.md)**

# 🖥 服务器：安装、管理与 Docker

<a id="install"></a>

## 🚀 安装与更新

二进制文件自给自足：它自行安装 systemd 服务、打开防火墙并管理配置——因此 `install.sh` 只是一个轻量引导程序（检测架构 → 下载 → 运行二进制）。

先安装**境外（出口）节点**以生成境内节点所需的令牌。完整指南见 **[docs/DEPLOY.md](DEPLOY.md)**。

### 一键安装（GitHub 可达时）
在每台 VPS 以 root 运行（先境外）：

    bash <(curl -fsSL https://raw.githubusercontent.com/hedioum/Hedioum-Pool-Tunnel/main/install.sh)

### 手动安装（GitHub 被封时）
把对应架构的二进制（`hedioum-tunnel` / `hedioum-tunnel-arm64`）复制到服务器，然后：

    chmod +x hedioum-tunnel && ./hedioum-tunnel install && hedioum-tunnel

### 非交互式（自动化）

    hedioum-tunnel install
    hedioum-tunnel setup-foreign --persona auto --move-ssh --domain vpn.example.com   # 境外；打印配对令牌
    hedioum-tunnel setup-iran   --alias DE-01 --token <PAIRING_TOKEN> --socks-port 40001   # 粘贴令牌；加 --tun --dns 可暴露 TUN 接口
    systemctl start hedioum.service

`--persona auto|cpanel|directadmin|devops` 选择一个一致的身份（SSH + 9 个伪装）；`--mimics all`（或逗号分隔列表）仍可用于显式集合。`setup-foreign` 打印自包含的**配对令牌**——把它粘贴到 `setup-iran`，出口 IP、端口与人格便会自动配置好（无需 `--target-ip`/`--mimics`）。`--domain` 可选（真实 Let's Encrypt 证书）。在中枢上加 `--tun`（与 `--dns`）以暴露一个 TUN 接口 + 无泄漏的 `:53` 解析器。更新可安全回滚（`hedioum-tunnel update`，GitHub 被封时用 `update --file <path>`）。

**就地编辑节点**（仅改你传入的字段；令牌保持不变，除非 `--token`/`--rotate-token`）：

    hedioum-tunnel edit-foreign --tls-port 2087 --decoy-style directadmin   # 境外
    hedioum-tunnel edit-node --alias DE-01 --bw 12                          # 境内中枢

### 诊断

    hedioum-tunnel probe     --node DE-01       # 每种伪装的可达性（中枢）
    hedioum-tunnel speedtest --node DE-01       # 真实的无整形出口吞吐（中枢）
    hedioum-tunnel check-ip                     # 出口 IP 信誉：CLEAN / LIKELY-FLAGGED（境外；在 hub 上经 --node 的隧道检测）

<a id="users"></a>

## 👥 用户（境外服务器，v0.13+）

给每个人一把自己的密钥，而不是服务器自身的令牌。用户令牌可在所有 Hedioum 应用中使用，不会改变
服务器的外观，并且可以单独限制或删除。

    sudo hedioum-tunnel users add ali --quota 50G --days 30 --devices 2   # 打印 ali 的令牌和二维码
    sudo hedioum-tunnel users                                             # 列表：状态、已用流量、限制
    sudo hedioum-tunnel users show ali                                    # 再次显示令牌和二维码
    sudo hedioum-tunnel users set ali --quota 100G --expires 2027-03-01   # 修改限制（--disable / --enable）
    sudo hedioum-tunnel users reset-usage ali                             # 流量从零重新计算
    sudo hedioum-tunnel users reset-key ali                               # 新令牌；旧令牌失效
    sudo hedioum-tunnel users remove ali                                  # 令牌立即失效

- **限制：** `--quota` 上下行合计（`500M`、`50G`、`none`）；`--days` 或 `--expires 最后一天` 设定到期
  时间；`--devices` 限制同时使用该用户的设备数。v0.13 及更新的应用会标明自己的设备，因此同一地址后的
  两部手机（中继、家用路由器）算两个设备，同一部手机在 Wi-Fi 与移动数据间切换算一个。旧版应用按
  地址（/24 或 /64）计算。静默一分钟的设备不再计入。
- 超出限制的用户仍能连接，v0.13 及更新的应用会说明原因（“流量已用完”“已过期”“设备过多”）；旧版
  应用显示“服务器无应答”。已删除的用户对服务器而言是陌生人。
- 运行中的服务器几秒内即可读取更改，无需重启。用户及其流量保存在 `/etc/hedioum/users/`（Docker
  中同样位于数据卷内）。
- 应用中的 **Share this server** 在 v0.13+ 服务器上会创建新用户，因此服务器自身的令牌永远不会离开
  所有者的设备。新用户名为 `share-MMDD-xxxx`；可用 `users set` 加以限制。Share 需要能从所有者的
  设备连到服务器。Share 也可以交出**你自己的令牌**（完全权限：无限制，并可管理用户），供与你一起
  管理服务器的人使用。
- 应用中的**此服务器的用户**（v0.13+）可列出、添加、限制、停用和删除用户，并以文本和二维码显示用户
  的令牌。
- hub（服务器到服务器）仍使用服务器自身的令牌。
- **在 v0.13 之前分享过？** 通过旧版应用的 Share 获得此服务器的人持有服务器自身的令牌：可无限制
  连接，也能管理用户。如果不信任对方，请更换令牌（`edit-foreign --rotate-token`）：服务器的外观会
  随之改变，hub 和你自己的应用都需要新令牌。

<a id="relays"></a>

## 🔁 Relays (v0.14+)

This section is in English for now: see [Relays in SERVER.md](SERVER.md#relays). In short: a
relay is a box (usually inside Iran) that carries the apps' pipes to the foreign. It is
blind: every stream through it is sealed between the app and the foreign with the user's
own key, which the relay never has. The owner chooses which relays each user may use
(`users set NAME --relays a,b|all|none`).

<a id="dashboard"></a>

## ⚙️ 管理面板

随时从终端运行交互式面板：

    hedioum-tunnel

**面板功能：**
- 查看活动出口连接池、每个节点的端点（伪装 → 目标）以及实时的抗 DPI 动态（限速与抖动）。
- 实时监控守护进程日志中的 Scale-Up/Down 事件与带宽用量。
- 动态添加、**编辑**或删除境外节点（编辑时每个字段预填当前值——回车即保留），并可就地**编辑境外节点配置**。
- 直接从菜单运行 **Speedtest**、**Probe**（每种伪装的可达性）和 **check-ip**（出口 IP 信誉）。
- 安全自更新（获取最新 GitHub 版本）。
- 彻底卸载并清除守护进程。

<a id="docker"></a>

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
走隧道（无需改动任何设备）。从一台全新路由器开始的完整分步指南：**[docs/MIKROTIK.zh.md](MIKROTIK.zh.md)**。

<a id="build"></a>

## 🛠 从源码构建

如需手动编译静态二进制：

    git clone https://github.com/hedioum/Hedioum-Pool-Tunnel.git
    cd Hedioum-Pool-Tunnel
    make all        # linux amd64 + arm64
