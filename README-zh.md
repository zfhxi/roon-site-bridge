# Roon Site Bridge

> 语言 / Language：**中文** · [English](README.md)

在通过站点到站点 VPN（site-to-site VPN）互联的**多个站点**（家、办公室、度假屋等）间共用**一台 Roon Core**，并且**只共享你选定的设备**。所有站点可同时工作。它不会向远端网络广播任何信息，因此一个站点的音箱绝不会出现在另一个站点的 Apple Music 或“家庭” App 中。

- **Roon Ready** 设备与 Roon Bridge（例如办公室里的数播/串流播放器）
- **AirPlay** 音箱，包括**其他站点的 Sonos**（详见下文 *Sonos* 一节）
- 位于远端站点、需要发现 Core 的 **Roon 客户端**（Mac、iPhone）
- 提供 Web 管理界面，用于勾选设备、添加站点（附带一行 Agent 安装命令）以及健康检查

> 与 Roon Labs 无关联。“Roon” 是 Roon Labs LLC 的注册商标。

## 工作原理

```
 Core 所在站点                                 远端站点（每个站点部署一个 agent）
 Roon Core ◄── hub (Linux/macOS，同局域网) ◄═══ VPN, UDP 9005 ═══► agent (Linux/macOS) ──► 选定的设备
```

Roon 通过本地广播和组播来发现设备，而这些数据包无法跨越 VPN。**agent** 监听其所在站点的局域网，**仅将你选择共享的设备**的发现信息转发出去；**hub** 则将这些发现信息**单独交给 Core**。发现完成后，音频流会直接经由你的 VPN 在 Core 与设备之间按常规路由传输。本桥接工具只传输设备发现数据，每分钟仅几个数据包。

## 环境要求

- **路由模式**的站点到站点 VPN：Core 所在网络与远端设备之间可以使用真实 IP 互相 `ping` 通（无 NAT）。WireGuard、UniFi Site Magic、IPsec 和 OpenVPN 通常默认满足此条件；Tailscale 子网路由器需开启 `--snat-subnet-routes=false`。
- **各站点使用不同的子网**（例如 `192.168.1.x` 与 `192.168.2.x`）。
- 在 **Core 所在网络**中准备一台常开的 **Linux**（systemd）或 **macOS**（launchd，支持 Apple Silicon 与 Intel）机器作为 **hub**，并在**每个远端站点**各准备一台作为 **agent**：可以是 Raspberry Pi、Debian/Ubuntu 虚拟机、Proxmox 容器（非特权容器亦可）或常开不休眠的 Mac（如 Mac mini）。Linux（`amd64`、`arm64`、`armv7`）与 macOS（`arm64`、`amd64`）可以自由混用。
- hub 与各 agent 之间通过 VPN 放通 **UDP 9005** 端口。
- 各机器时钟误差在 2 分钟以内（使用 NTP；Raspberry Pi OS、Debian 和 Ubuntu 默认已开启）。

## 快速开始

**初次接触？请跟随[分步安装指南](docs/SETUP-zh.md)操作**，无需 Linux 基础。

1. 在 hub 机器（位于 Core 所在网络）上运行：
   ```sh
   curl -fsSL https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh | sudo sh
   ```
   如需通过环境变量指定 GitHub 仓库或 Web 管理端口（以下为默认值示例）：
   ```sh
   curl -fsSL https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh | sudo REPO=adresner/roon-site-bridge RSB_WEB_PORT=8080 sh
   ```
   （没有 curl 可改用 `wget -qO- … | sudo sh`；已是 root 用户可省略 `sudo`，例如 `… | REPO=adresner/roon-site-bridge RSB_WEB_PORT=8080 sh`。）脚本会安装最新版本、自动查找你的 Core，并打印 Web 管理界面地址和初始密码。若在不支持 systemd 的 Linux 设备上运行，脚本会询问是否将 `roon-site-bridge` 与示例配置文件 `hub.example.json` 下载到当前目录，并给出手动初始化和启动 hub 的步骤。
2. 打开 **http://HUB-IP:8080** （可通过 `RSB_WEB_PORT=8090` 更改端口，例如 `... | sudo RSB_WEB_PORT=8090 sh` 或运行时使用 `RSB_WEB_PORT=8090 roon-site-bridge`）。进入 **Settings** 检查 Core 设置；若需使用远端 AirPlay，请配置 **stand-in addresses（替身地址）**（见下文）。
3. 进入 **Sites → Add a site**：填写站点名称和 agent 机器的 IP，然后在那台机器上运行页面给出的一行安装命令。
4. 进入 **Overview**：在想要共享的设备旁点击 **Share…**，随后在 Roon 中启用它们（**Settings → Audio**）。

**更新：** 重新运行 hub 安装命令即可。各 agent 会在几分钟内自动完成更新：默认从 hub 拉取；若 agent 与 hub 的 CPU/系统架构不同（例如树莓派 agent 搭配 PC hub），则从 GitHub Releases 拉取。你可以在 **Settings → Agents update themselves** 中关闭自动更新。

想自行编译？运行 `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o roon-site-bridge .`，将二进制文件复制到 `/opt/roon-site-bridge/`，运行 `roon-site-bridge init`，然后安装 `roon-site-bridge.service`（Linux systemd）或 `com.roon-site-bridge.plist`（macOS launchd）。

## 共享设备

在 **Overview** 页面中，每个站点都会列出：

- **Shared with the Core（已共享给 Core）：** 你的设备、当前 IP（桥接程序按 MAC 地址跟踪设备，因此 DHCP 变更 IP 也不受影响）以及最近一次通信时间。点击协议标签可单独开启或关闭该协议；点击 **Pause** 可暂时停止共享而不移除设备。
- **Seen on the network, not shared（网络中发现但未共享）：** agent 监听到的 Roon、AirPlay 和 Sonos 设备（若设备广播了名称会一并显示）。点击 **Share…** 即可共享。

共享后，在 Roon 中启用对应设备（**Settings → Audio**）。

| 协议 | 用途 |
|---|---|
| **Roon Ready** | Roon Ready 数播/串流设备、Roon Bridge，以及 Mac 和手机上的 **Roon App**（帮助它们发现 Core）。iPhone 用户请将该 Wi-Fi 网络的 *私有无线局域网地址（Private Wi‑Fi Address）* 设为 *固定（Fixed）* 或 *关闭（Off）*。 |
| **AirPlay** | AirPlay 音箱，包括远端站点的 Sonos。对于 Sonos 立体声配对，只需共享广播 AirPlay 的那只音箱。 |
| **Sonos** | 原生 Sonos 协议，**仅在 Core 所在局域网内有效**（见下文）。 |

### AirPlay 需要替身地址（stand-in addresses）

Roon 会将 AirPlay 音频发送到发现公告的*来源 IP*，并且只信任同网段内的发送者。因此，每个远端 AirPlay 设备都需要一个**替身地址（stand-in）**：即 Core 所在网段中一个空闲 IP，由 hub 持有并转发（NAT）到真正的远端设备。请在 **Settings → Stand-in addresses** 中设置一段位于 DHCP 地址池之外的空闲地址范围（例如 `10.1.0.240-10.1.0.249`），桥接程序会自动分配。如果不配置替身地址，远端 AirPlay 设备虽然会在 Roon 中显示，但播放时没有声音。如果你在设置替身地址之前就已经在 Roon 中启用了远端 AirPlay 设备，请重启一次 Roon Server，让它忘掉旧地址。

在 Linux 上，hub 需要 `nft`（nftables）和 `ip`（iproute2），并具备修改本机网络配置的权限（root，或在容器中赋予 `NET_ADMIN`）。在 macOS 上，hub 使用系统自带的 `pfctl`、`ifconfig` 和 `sysctl`（通过 launchd 以 root 运行，并使用独立的 `com.apple/rsb_standin` PF anchor）。它仅转发替身地址对应的流量。

### Sonos

Roon 的原生 Sonos 支持只接受与 Core 位于同一子网的音箱。经实测，Roon 会读取远端音箱的分组拓扑，但随后会丢弃非同网段地址的播放器。**对于其他站点的 Sonos，请改用 AirPlay。** 实际体验很好，Roon 甚至可以正确识别 Five 等具体型号。

### Squeezebox

暂未支持桥接。Squeezebox 播放器和 squeezelite 可以直接指定 Core 的 IP，从而无需桥接即可跨 VPN 使用：例如运行 `squeezelite -s CORE-IP`，或在 piCorePlayer / 播放器设置中填写服务器地址。如果你有无法手动指定服务器地址的播放器并愿意协助测试内置支持，欢迎提交 issue。

## Roon 扩展（可选）

hub 本身也是一个 Roon 扩展（Extension）。在 Roon 中打开 **Settings → Extensions**，在 **Roon Site Bridge** 旁点击一次 **Enable** 即可。启用后，Overview 页面将展示所有 Roon 播放区域（Zone）的状态、正在播放的内容以及播放/暂停控制，远端设备对应的区域还会标注所属站点。Roon 的 Extensions 页面也会显示类似“2 of 2 sites online · 6 devices shared”的状态摘要。授权会被自动保存（位于配置文件的 `roon_tokens` 中）。

## 健康检查

Overview 页面会列出检测到的各类问题及对应的修复建议：Core 不在 hub 所在网络、agent 离线或尚未安装、agent 版本过旧、子网重叠、agent 时钟偏移、密钥不匹配，以及已共享但无法找到的设备。

## 安全性

- hub ↔ agent 之间的数据包按站点使用 HMAC-SHA256 签名并附带时间戳。
- Web 管理界面受密码保护（PBKDF2），表单具备 CSRF 防护。登录状态有效期为 30 天，修改密码会使所有已登录会话失效。
- 管理界面使用明文 HTTP：请仅在局域网或 VPN 内访问，切勿暴露到公网。
- agent 安装命令中包含该站点的密钥，请像密码一样妥善保管。点击 **Sites → New key** 可使旧密钥立即失效。

## 服务管理（Hub 与 Agent）

Hub 与 Agent 使用相同的服务名称（Linux systemd 为 `roon-site-bridge`，macOS launchd 为 `com.roon-site-bridge`）。如已是 root 用户可省略 `sudo`。

**Linux（systemd）：**
```sh
sudo systemctl start roon-site-bridge                   # 启动
sudo systemctl stop roon-site-bridge                    # 停止
sudo systemctl restart roon-site-bridge                 # 重启
sudo systemctl status roon-site-bridge                  # 查看服务运行状态
sudo journalctl -u roon-site-bridge -n 100 --no-pager   # 查看最近 100 行日志
sudo journalctl -u roon-site-bridge -f                  # 实时跟踪日志
```

**macOS（launchd）：**
```sh
sudo launchctl bootstrap system /Library/LaunchDaemons/com.roon-site-bridge.plist  # 启动
sudo launchctl bootout system/com.roon-site-bridge                                 # 停止（因开启 KeepAlive，直接 kill 会自动拉起）
sudo launchctl kickstart -k system/com.roon-site-bridge                            # 重启
sudo launchctl print system/com.roon-site-bridge | grep -E "state =|pid ="         # 查看服务运行状态
tail -n 100 /var/log/roon-site-bridge.log                                          # 查看最近 100 行日志
tail -f /var/log/roon-site-bridge.log                                              # 实时跟踪日志
```

**查看 Hub 业务状态**（站点在线情况、已共享设备与最近通信时间，仅 Hub）：
```sh
sudo /opt/roon-site-bridge/roon-site-bridge status
```

*（在不支持 systemd 的 Linux 设备上手动运行时：后台启动用 `sudo nohup ./roon-site-bridge -config ./config.json > ./roon-site-bridge.log 2>&1 &`，停止用 `sudo pkill roon-site-bridge`，查看状态用 `ps aux | grep roon-site-bridge` 或 `./roon-site-bridge status`，查看日志用 `tail -f ./roon-site-bridge.log`。）*

## 故障排查

请参阅[安装指南中的故障排查表](docs/SETUP-zh.md#故障排查)以及[常见问题与排查（Q&A）](docs/QA-zh.md)。简明排查步骤如下：

1. 首先查看 **Overview → Needs attention**。
2. 查看 **Roon 自身日志**了解它为何忽略了某设备。在 Core 上打开 `RoonServer/Logs/RoonServer_log.txt`，过滤 `mdns/discovery`、`airplay`、`sonos`、`autodetect`。
3. 使用上方的服务管理命令查看 Hub / Agent 运行状态与日志。
4. 开启 **Settings → Advanced → Debug logging** 可记录每一个被转发的数据包。

Roon Ready 设备与已连接的客户端在建立连接后非常安静，空闲时流量为零属于正常现象。

## 回滚与卸载

每次更新都会将旧版二进制文件保留为 `roon-site-bridge.prev`，每次配置变更也会在 `config-backups/` 目录保留备份。hub 重启期间替身地址转发不会中断，因此更新不会打断正在播放的 AirPlay。卸载（hub 或 agent 均适用）请运行：`curl -fsSL https://raw.githubusercontent.com/adresner/roon-site-bridge/main/install.sh | sudo sh -s uninstall`。卸载时会自动保留配置文件备份至 `/root/roon-site-bridge-config.json`（Linux）或 `/var/root/roon-site-bridge-config.json`（macOS）。

## 许可证

MIT 许可证，详见 [LICENSE](LICENSE)。设计说明与协议调研详见 [DESIGN.md](DESIGN.md)。
