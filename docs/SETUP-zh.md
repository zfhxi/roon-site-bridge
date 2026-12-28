# 安装指南

> 语言 / Language：**中文** · [English](SETUP.md)

本指南将一步步带你从零开始，让 Roon 在其他站点顺利播放音乐。过程中只需复制粘贴几条命令；每条命令都会完整给出，并说明预期看到的输出。

**耗时：** VPN 就绪后，完成前两个站点的配置大约需要 30 分钟。

- [本指南常用术语](#本指南常用术语)
- [第 1 步：检查网络](#第-1-步检查网络)
- [第 2 步：为每个站点准备一台小型主机](#第-2-步为每个站点准备一台小型主机)
- [第 3 步：登录到设备](#第-3-步登录到设备)
- [第 4 步：安装 Hub](#第-4-步安装-hub)
- [第 5 步：初次使用 Web 管理界面](#第-5-步初次使用-web-管理界面)
- [第 6 步：添加远端站点](#第-6-步添加远端站点)
- [第 7 步：共享设备](#第-7-步共享设备)
- [第 8 步：在 Roon 中启用设备](#第-8-步在-roon-中启用设备)
- [更新与卸载](#更新)
- [故障排查](#故障排查)
- [反馈问题](#反馈问题)

## 本指南常用术语

| 术语 | 含义 |
|---|---|
| **Core** | 运行 Roon Server 的电脑（ROCK、Nucleus、PC、Mac、NAS 等）。整个环境只有一台。 |
| **Core 所在站点** | Core 所处的物理位置/局域网。 |
| **远端站点** | 其他各个地点：办公室、度假屋等。 |
| **Hub** | 位于 **Core 所在站点**、与 Core 处于同一局域网的小型常开 Linux 或 macOS 机器。 |
| **Agent** | 位于**每个远端站点**的小型常开 Linux 或 macOS 机器。 |
| **终端（Terminal）** | 用于输入命令的窗口。Mac 上是**终端**应用（按 ⌘-空格，输入 *Terminal* 或 *终端*）；Windows 上是 **PowerShell**（打开开始菜单，输入 *PowerShell*）。 |
| **IP 地址** | 设备在网络中的地址，例如 `192.168.1.50`。 |

## 第 1 步：检查网络

Roon Site Bridge 不会在站点之间建立隧道连接，这项工作由你的 **VPN** 完成。请先核对以下三项。如有任一项不满足，请先修复 VPN 再继续。

### 1a. 各站点使用不同的网段

在路由器的 App 或管理页面中，分别查看各站点任意一台设备的 IP 地址，对比前三段数字：

| Core 所在站点 | 远端站点 | 是否可用？ |
|---|---|---|
| 192.168.**1**.x | 192.168.**2**.x | ✅ 网段不同 |
| 192.168.1.x | 192.168.1.x | ❌ 网段冲突：请先在其中一个站点的路由器中更改局域网网段 |

### 1b. Core 所在站点可以访问远端站点

在 **Core 所在站点**的一台电脑上打开终端，输入 `ping` 加**远端站点**某台在线设备（音箱、数播等均可）的 IP 地址：

```
ping 192.168.2.50
```

✅ 正常：持续输出类似 `64 bytes from 192.168.2.50: icmp_seq=1 ttl=63 time=24.1 ms` 的结果。按 **Ctrl-C** 停止。

❌ 异常：出现 `Request timeout`、`Destination host unreachable` 或没有任何响应。说明 VPN 尚未打通站点间路由，请先解决该问题，否则后续步骤均无法生效。

### 1c. 远端站点可以访问 Core

反过来再测试一次：从**远端站点**的一台电脑 `ping` 你的 Core 的 IP 地址，同样必须能够连通。

> **你的 VPN 必须是路由模式，不能隐藏（NAT）源地址。** 双方设备必须看到彼此的真实 IP 地址。
> 大多数站点到站点 VPN（WireGuard、UniFi Site Magic、IPsec、OpenVPN）默认如此。
> Tailscale 子网路由器默认会做源地址转换（SNAT），请通过 `--snat-subnet-routes=false` 将其关闭。

## 第 2 步：为每个站点准备一台小型主机

你需要在 **Core 所在站点**准备一台常开主机（作为 Hub），并在**每个远端站点**各准备一台（作为 Agent）。它们占用的资源极低，最轻量的硬件即可胜任。可按便利程度任选其一：

**方案 A：树莓派（Raspberry Pi）**（任意 Pi 3、4 或 5，使用有线网口连接）

1. 在电脑上从 raspberrypi.com/software 安装 **Raspberry Pi Imager**。
2. 选择你的树莓派型号，系统选择 **Raspberry Pi OS Lite (64-bit)**（位于 *Raspberry Pi OS (other)* 下）。
3. 弹窗询问配置时点击 **编辑设置（Edit settings）**：设置用户名和密码（请记下来），并在 **服务（Services）** 选项卡中勾选 **开启 SSH**（使用密码认证）。
4. 写入存储卡后插入树莓派，接上**网线**和电源。

**方案 B：容器或虚拟机**（如果你使用 Proxmox、Unraid、群晖 VMM、ESXi 等）

- **Proxmox：** 使用 **Debian 12** 模板创建 LXC 容器，非特权容器即可。分配 1 核 CPU、256 MB 内存和 2 GB 磁盘绰绰有余。网络选择桥接到站点局域网（DHCP）。
- **其他虚拟化平台：** 创建一台轻量的 **Debian** 或 **Ubuntu** 虚拟机，网络设为桥接到站点局域网（不要置于 NAT 后面）。

**方案 C：任意闲置旧电脑**，安装 Debian 或 Ubuntu Server。

**方案 D：常开不休眠的 Mac**（Apple Silicon 或 Intel，例如 Mac mini）

- 可原生作为 **Hub** 或 **Agent** 运行（以 `launchd` 后台守护进程安装）。
- 保持 Mac 唤醒（**系统设置 → 能源 / 电池**：防止显示器关闭时自动休眠），建议优先使用有线以太网。
- 如果开启了 macOS 应用防火墙，请允许 `roon-site-bridge` 接收传入连接（并在 VPN 上放通 UDP **9005** 端口）。

**务必为每台机器分配固定 IP 地址。** 在路由器已连接设备列表中找到对应机器，设置 *保留 IP / 静态 IP / DHCP 保留*，并记下各台机器的 IP，后续步骤会用到。

> Hub 必须位于 **与 Core 相同的局域网内**。如果 Core 是 ROCK 或 Nucleus，无法直接在 Core 本机运行 Hub，因此需要一台单独的机器。

## 第 3 步：登录到设备

你将通过 SSH 从自己的电脑连接到这些机器并输入命令。

1. 在你的 Mac 或 PC 上打开**终端（Terminal）**（参见[常用术语](#本指南常用术语)）。
2. 输入 `ssh`、机器的用户名、`@` 和它的 IP 地址，然后按 **回车（Enter）**：
   ```
   ssh pi@192.168.1.20
   ```
   对于 Proxmox 容器，用户名通常为 `root`：`ssh root@192.168.1.20`。
3. 首次连接会询问 *Are you sure you want to continue connecting?*，输入 `yes` 并按 **回车**。
4. 输入该机器的密码。**输入密码时屏幕上不会显示任何字符**，这是正常现象，输完直接按 **回车**。
5. 看到类似 `pi@raspberrypi:~ $` 或 `root@hub:~#` 的提示符即表示登录成功。

粘贴命令的方法：Mac 按 **⌘-V**；Windows PowerShell **右键点击** 或按 **Ctrl-V**，然后按 **回车**。输入 `exit` 即可退出登录。

（Proxmox 用户也可以直接在 Proxmox Web 界面中打开容器的 **Console** 控制台操作。）

## 第 4 步：安装 Hub

登录到位于 **Core 所在站点**的机器（第 3 步），粘贴并运行这一行命令：

```sh
curl -fsSL https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh | sudo sh
```

如需通过环境变量指定 GitHub 仓库或 Web 管理端口（以下为默认值示例）：

```sh
curl -fsSL https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh | sudo REPO=adresner/roon-site-bridge RSB_WEB_PORT=8080 sh
```

脚本会自动下载最新版本、校验完整性、查找你的 Roon Core 并启动服务。你会看到类似输出：

```
==> Downloading roon-site-bridge-linux-arm64.tar.gz (latest)
==> Installing v0.9.2 in /opt/roon-site-bridge
==> First-time setup: looking for your Roon Core on this network
Hub interface eth0 (192.168.1.20, network 192.168.1.0/24). Looking for Roon Cores…
  found MyCore at 192.168.1.10 (Roon 2.0)
==> Roon Site Bridge v0.9.2 is running.

   Open the web admin:  http://192.168.1.20:8080
   Password:            kq7m-x2fp-9hvd
```

**请记下这里的初始密码。**

| 如果看到以下提示 | 处理方式 |
|---|---|
| `sudo: command not found` | 当前已是 root 用户（Proxmox 容器中很常见）。去掉末尾的 `sudo` 重新执行：`… \| sh` |
| `curl: command not found` | 改用 wget：`wget -qO- https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh \| sudo sh` |
| `no Core answered` | 该机器与 Core 不在同一局域网，或 Roon Server 尚未启动。稍后可在 Web 管理界面中手动填写 Core IP。 |
| `something already uses port 8080` | 本机 8080 端口已被其他程序占用。换一个端口重新运行，例如 `… \| sudo RSB_WEB_PORT=8090 sh`，或在 `config.json` 中设置 `RSB_WEB_PORT=8090` / `web_listen`。 |
| `systemd is not available on this Linux machine` | 当前 Linux 设备（如 QNAP NAS、Alpine、OpenWrt 或容器）不支持 systemd。按提示输入 `y` 将 `roon-site-bridge` 与 `hub.example.json` 下载到当前目录，然后按屏幕输出步骤手动执行 `init` 并启动 Hub。 |

## 第 5 步：初次使用 Web 管理界面

在 Core 所在站点的任意电脑上（或通过 VPN），打开浏览器访问安装脚本打印的地址，例如 `http://192.168.1.20:8080`，使用初始密码登录。

进入 **Settings（设置）**：

1. **Roon Core：** 检查是否已自动填入 Core 的 IP 地址；如未填入，点击 **Detect Cores** 或手动输入。
2. **Stand-in addresses for remote AirPlay（远端 AirPlay 替身地址）：** 仅当你需要共享远端站点的 **AirPlay** 音箱（包括 **Sonos**）时才需要配置。Roon 要求为每个远端 AirPlay 设备在 Core 所在网段提供一个空闲 IP。选择地址段的方法如下：
   - 在路由器设置中查看 **DHCP 地址范围**（例如 *192.168.1.100 – 192.168.1.200*）。
   - 在该范围**之外**挑出 10 个未被使用的地址，例如 `192.168.1.240-192.168.1.249`。
   - 确认这些地址无人占用：执行 `ping 192.168.1.240` 应当**无响应/失败**。
3. 点击 **Save & restart hub**。
4. 在 **Change admin password** 中修改一个便于记忆的管理员密码。

## 第 6 步：添加远端站点

1. 在 Web 管理界面中进入 **Sites → Add a site**。
2. **Site name（站点名称）：** 任意名称，例如 `Office`。**Agent address（Agent 地址）：** 填写该站点 Agent 机器的固定 IP（第 2 步中记录的地址）。点击 **Add site**。
3. 页面打开后会显示一个标题为 **Install or update the agent** 的文本框，里面是一条较长的单行命令。点击并**完整复制**它。
4. 登录到**该站点的 Agent 机器**（第 3 步），粘贴这条命令并按 **回车**。
5. 稍后会看到 `==> Done: agent v0.9.2 for site Office is running.`。如遇 `sudo` 或 `curl` 报错，处理方法与第 4 步相同。
6. 回到 Web 管理界面，约 10 秒内 **Overview** 页面就会将该站点显示为 **online**。

如有更多远端站点，重复上述步骤即可。

> **这条安装命令包含该站点的密钥。** 切勿公开发布。如果不慎泄露，请点击 **Sites → New key…** 重新生成密钥并重装该 Agent。

## 第 7 步：共享设备

在 **Overview** 页面中，每个站点下方都有两个列表：

- **Seen on the network, not shared（网络中发现但未共享）：** Agent 在该站点监听到的 Roon、AirPlay 和 Sonos 设备。
- **Shared with the Core（已共享给 Core）：** Core 已经可见的设备。

要共享某台设备，点击它旁边的 **Share…**，起个名字，勾选需要的协议，然后点击 **Share with Core**：

| 勾选项 | 适用设备 |
|---|---|
| **Roon Ready** | Roon Ready 数播/解码器、Roon Bridge，以及 Mac、PC、手机和平板上的 **Roon App**（使其能够发现 Core）。 |
| **AirPlay** | AirPlay 音箱，**包括远端站点的 Sonos**。需要配置替身地址（第 5 步）。若是 Sonos 立体声配对，只需共享列表中带有 AirPlay 标记的那只音箱。 |
| **Sonos** | 原生 Sonos 仅在 Core 所在局域网内有效。其他站点的 Sonos 请使用 AirPlay。 |

**列表中找不到我的设备？**

- **Roon Ready 设备**仅在寻找 Core 时才会广播自身。将设备断电重启一次，1 分钟内即可出现在列表中。
- **Roon App：** 打开它；当界面显示 *looking for your Roon Core* 时即会出现在列表中。
- **iPhone 与 iPad：** 在设备上打开 **设置 → 无线局域网 → 点击当前 Wi-Fi 右侧 ⓘ**，将 **私有无线局域网地址（Private Wi‑Fi Address）** 设为 **关闭（Off）** 或 **固定（Fixed）**。否则其 MAC 地址会不断变化，导致需要反复重新共享。
- **Tailscale / 未开启子网路由的点对点 VPN：** 如果 Core 无法直接路由到远端局域网网段，但设备本身拥有 Tailscale/VPN IP（例如 iPhone 为 `100.64.0.5`），可在 **Overview** 中点击该设备旁的 **Edit**，在 **VPN / reachable IP (optional)** 中填入它的 Tailscale/VPN IP 并点击 **Save**。确认 **Overview** 显示 `via <VPN-IP>` 后，前台打开 Roon App，并在 **Settings → Audio** 中启用设备。
- **或手动添加：** 点击 **+ Add a device by MAC**，在路由器已连接设备列表中查出设备的 MAC 地址（形如 `a4:83:e7:12:34:56`）并手动录入。

## 第 8 步：在 Roon 中启用设备

打开 Roon App，进入 **Settings → Audio**。已共享的设备会像本地设备一样出现在各自对应的分类下（Roon Ready、AirPlay 等）。点击设备旁的 **Enable** 并命名即可。

远端站点的 Roon App 现在也会自动发现并连接到 Core。

**可选：** 在 Roon 中进入 **Settings → Extensions**，点击 **Roon Site Bridge** 旁的 **Enable**。启用后，Web 管理界面的 Overview 页面就能实时展示所有播放区域（Zones）、当前播放曲目以及播放/暂停控制。

## 更新

- **Hub：** 登录到 Hub 机器，重新运行第 4 步中的安装命令即可，原有配置会自动保留。
- **Agent：** Hub 更新后，各 Agent 会在几分钟内自动完成自我更新。

每次更新都会将上一版本保留为 `roon-site-bridge.prev`，每次修改配置也会自动备份到 `/opt/roon-site-bridge/config-backups/`。

## 卸载

在 Hub 及每台 Agent 上运行：

```
curl -fsSL https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh | sudo sh -s uninstall
```

该命令会停止服务并移除全部程序文件，同时在 `/root/roon-site-bridge-config.json`（macOS 为 `/var/root/roon-site-bridge-config.json`）保留一份配置备份。

## 故障排查

**请先查看 Web 管理界面的 Overview → Needs attention**，它会自动检测大多数常见问题并给出修复建议。

| 问题现象 | 可能原因与解决方法 |
|---|---|
| 站点一直显示 **not installed** 或 **offline** | Agent 无法通过 VPN 访问 Hub。请在 Agent 机器上 `ping` Hub 的 IP；检查站点间防火墙是否放通 UDP **9005** 端口；核对 Sites 页面中的 **Agent address** 是否与 Agent 机器的真实 IP 一致。 |
| 设备已 **shared**，但地址显示 **not found** | Agent 尚未监听到该设备。请确认设备已开机且与 Agent 处于同一局域网，并重启一次该设备。 |
| 设备已共享，但未出现在 **Roon → Settings → Audio** | 重新检查第 1b 步（Core 必须能访问该设备），并重启设备。如果是 AirPlay 设备，请检查是否已配置替身地址（第 5 步）。 |
| **AirPlay** 设备播放**无声** | 未配置替身地址，或 Roon 缓存了旧地址：请重启一次 Roon Server（或重启 Core）。 |
| 设备播放一段时间后**掉线** | 通常是 Wi‑Fi 或 VPN 不稳定所致，有线网络更可靠。排查是否在特定时间点发生（如 VPN 密钥轮换、路由器重启）。 |
| 打不开 Web 管理界面 | 确认使用了 Hub 的 IP 和 8080 端口：`http://HUB-IP:8080`。在 Hub 上运行 `systemctl status roon-site-bridge` 检查服务状态。 |
| 忘记管理员密码 | 在 Hub 上运行：`sudo /opt/roon-site-bridge/roon-site-bridge passwd -random`，命令会生成并打印一个新密码。 |

**Hub 与 Agent 日常管理命令（启动、停止、重启、查看状态与日志）**（如已是 root 可去掉 `sudo`）：

```sh
# Linux (systemd) — Hub 与 Agent 通用
sudo systemctl start roon-site-bridge                   # 启动服务
sudo systemctl stop roon-site-bridge                    # 停止服务
sudo systemctl restart roon-site-bridge                 # 重启服务
sudo systemctl status roon-site-bridge                  # 查看服务运行状态
sudo journalctl -u roon-site-bridge -n 100 --no-pager   # 查看最近 100 行日志
sudo journalctl -u roon-site-bridge -f                  # 实时跟踪日志

# macOS (launchd) — Hub 与 Agent 通用
sudo launchctl bootstrap system /Library/LaunchDaemons/com.roon-site-bridge.plist  # 启动服务
sudo launchctl bootout system/com.roon-site-bridge                                 # 停止服务
sudo launchctl kickstart -k system/com.roon-site-bridge                            # 重启服务
sudo launchctl print system/com.roon-site-bridge | grep -E "state =|pid ="         # 查看服务运行状态
tail -n 100 /var/log/roon-site-bridge.log                                          # 查看最近 100 行日志
tail -f /var/log/roon-site-bridge.log                                              # 实时跟踪日志

# 不支持 systemd 的 Linux（当前目录手动运行）
sudo nohup ./roon-site-bridge -config ./config.json > ./roon-site-bridge.log 2>&1 &  # 后台启动
sudo pkill roon-site-bridge                                                          # 停止进程
ps aux | grep roon-site-bridge                                                       # 查看进程状态
tail -f ./roon-site-bridge.log                                                       # 实时跟踪日志

# 查看 Hub 业务状态（站点、已共享设备与最近通信时间 — 仅 Hub）
sudo /opt/roon-site-bridge/roon-site-bridge status
```

**Roon 自身日志**会记录它忽略某设备的原因。在 `RoonServer/Logs/RoonServer_log.txt` 中搜索该设备的 IP 或名称：

| Core 平台 | 日志目录 |
|---|---|
| ROCK / Nucleus | 网络共享 `\\ROCK\Data\RoonServer\Logs`（请替换为你的 Core 主机名） |
| Windows | `%LOCALAPPDATA%\RoonServer\Logs` |
| macOS | `~/Library/RoonServer/Logs` |
| Linux | `/var/roon/RoonServer/Logs` |

> 针对 **Tailscale 组网**、**Hub 与 Roon Server 同机部署（Linux / NAS）** 以及 **远端 macOS / iPhone 接入** 的进阶排查，还可参阅 [常见问题与排查（Q&A）](QA-zh.md)。

## 反馈问题

请在 GitHub 上提交 issue：<https://github.com/adresner/roon-site-bridge/issues/new/choose>。表单会引导你填写排查所需的信息：网络环境、`roon-site-bridge status` 输出以及日志。问题仅通过 Issue 统一跟踪，不提供一对一远程配置协助，因此请尽量提供完整细节。
