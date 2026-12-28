# 常见问题与排查（Q&A）

> 语言 / Language：**中文** · [English](QA.md)

本文整理了在 **Tailscale 组网**、**Hub 与 Roon Server 同机部署（Linux / QNAP QTS NAS）** 以及 **远端 macOS / iPhone 客户端接入** 场景下的常见问题与解决方案。

## 目录

- [一、Hub 与 Roon Server 同机部署（Linux / NAS + Tailscale）](#一hub-与-roon-server-同机部署linux--nas--tailscale)
  - [Q1：Hub 显示 `Delivered to Core` 正常增长，为什么 Roon 仍看不到远端音频设备？](#q1hub-显示-delivered-to-core-正常增长为什么-roon-仍看不到远端音频设备)
  - [Q2：同机部署排查的完整检查清单是什么？](#q2同机部署排查的完整检查清单是什么)
- [二、远端 macOS / iPhone 通过 Tailscale 接入](#二远端-macos--iphone-通过-tailscale-接入)
  - [Q3：iPhone 连上了 Tailscale 且与 Mac 在同一局域网，为什么能看到 Mac 音频却看不到 iPhone 音频？](#q3iphone-连上了-tailscale-且与-mac-在同一局域网为什么能看到-mac-音频却看不到-iphone-音频)
  - [Q4：在 macOS 上同机运行 Agent 与 Roon App 时有哪些注意事项？](#q4在-macos-上同机运行-agent-与-roon-app-时有哪些注意事项)
  - [Q5：站点显示 `online` 且 `Core → site` 增长，但 `site → Core` 始终为 `0`、设备显示 `not on network`，是什么原因？](#q5站点显示-online-且-core--site-增长但-site--core-始终为-0设备显示-not-on-network是什么原因)

---

## 一、Hub 与 Roon Server 同机部署（Linux / NAS + Tailscale）

### Q1：Hub 显示 `Delivered to Core` 正常增长，为什么 Roon 仍看不到远端音频设备？

#### 典型环境与现象

- **Hub + Roon Server** 同机运行在 Linux / QNAP QTS NAS（例如局域网 IP `192.168.22.249`，Tailscale IP `100.64.0.2`，Roon Server 运行在宿主机或 `network_mode: host` 容器中）。
- **Agent + Roon / RAATServer** 运行在远端主机（例如 macOS，Tailscale IP `100.64.0.3`）。

各项检查看似正常，但 Roon App 的 **Settings → Audio** 中始终没有远端音频设备：

1. Hub Web 界面显示 `Core → site`、`site → Core` 与 `Delivered to Core` 均正常增长，Recent activity 显示远端设备已向 Core 发送 Roon Ready discovery。
2. `rp_filter` 已关闭：
   ```sh
   sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.lo.rp_filter
   # net.ipv4.conf.all.rp_filter = 0
   # net.ipv4.conf.lo.rp_filter = 0
   ```
3. NAS 可以直接连通远端 `RAATServer` 的 TCP `9200` 端口：
   ```sh
   curl -v --connect-timeout 3 telnet://100.64.0.3:9200
   # * Connected to 100.64.0.3 (100.64.0.3) port 9200
   ```
4. 查看 NAS 上的 `RoonServer_log.txt`，远端 Roon 客户端能正常连接并触发设备刷新，但**始终没有收到来自远端 `100.64.0.3` 的发现回包**（缺少 `[raatserver] GOT SERVER` 记录）：
   ```text
   Info: [remoting/serverconnectionv2] Client connected: 100.64.0.3:52850
   Trace: [raatserver] [sood] Refreshing device list
   Warn: [servicemanager] failed to query for services 'com.roonlabs.raatserver.tcp' in domains 'addr:__ADDR__': Result[Status=NetworkError]
   ```

#### 根本原因

Linux 上的 **Tailscale** 默认会在 `iptables` 的 `INPUT` 链中挂载 `ts-input` 防伪造链，包含两条关键规则：

- 仅放行本机自身 Tailscale IP（如 `100.64.0.2/32`）经由 `lo` 进入；
- **丢弃所有源地址属于 `100.64.0.0/10`、但入接口不是 `tailscale0` 的数据包**（`! -i tailscale0 -s 100.64.0.0/10 -j DROP`）。

当 Hub 与 Roon Server 运行在同一台 NAS 上时：

1. Hub 通过 raw socket 伪造远端设备源地址发送发现回包：`src=100.64.0.3 → dst=192.168.22.249`。
2. 目标 IP 是本机地址，Linux 内核会经由 **`lo`（环回接口）** 投递给本机。
3. 数据包进入 `INPUT` 链后命中 `ts-input` 的 `! -i tailscale0 -s 100.64.0.0/10 -j DROP` 规则，被静默丢弃。
4. 由于 raw socket 的 `sendto()` 仍返回成功，Hub 面板会照常累加 `Delivered to Core`，但 Roon Server 实际上收不到任何回包。

#### 验证方法

在 NAS 上查看 `ts-input` 链的包计数，可以看到 `DROP ... !tailscale0 ... 100.64.0.0/10` 的 `pkts` 持续增长：

```sh
sudo iptables -L ts-input -n -v
```

#### 解决方案

在 NAS 的 `INPUT` 链最前面放行经由 `lo` 进入的 `100.64.0.0/10` 流量：

```sh
sudo iptables -I INPUT 1 -i lo -s 100.64.0.0/10 -j ACCEPT
```

说明：
- **安全性**：限定了 `-i lo`，仅放行本机环回接口流量，不会放行任何外部网卡传入的伪造包。
- **稳定性**：插在 `INPUT` 链中 `-j ts-input` 之前，避免 Tailscale 重载或刷新 `ts-input` 链时清除该规则。
- **生效方式**：执行后重启远端 Roon App（或在 **Settings → Audio** 等待下一次 SOOD 刷新），音频设备即可出现。
- **重启持久化**：`iptables` 规则在重启后会丢失，建议加入开机自启脚本（例如 QNAP QTS 的 `autorun.sh`，或 Linux 的 `systemd` / `iptables-persistent`）。

---

### Q2：同机部署排查的完整检查清单是什么？

若 Hub 面板已显示 `Delivered to Core > 0`，但 Roon 仍看不到远端音频设备，请按以下顺序逐项排查：

1. **检查 `rp_filter`（Linux 反向路径校验）**
   ```sh
   sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.lo.rp_filter
   ```
   若任一项为 `1`，内核会丢弃经 `lo` 投递的伪造源地址包，需放宽：
   ```sh
   sudo sysctl -w net.ipv4.conf.all.rp_filter=2 net.ipv4.conf.lo.rp_filter=0
   ```

2. **检查 Tailscale `ts-input` 防火墙链（Tailscale `100.64.0.0/10` 必查）**
   ```sh
   sudo iptables -L INPUT -n -v
   sudo iptables -L ts-input -n -v
   ```
   若存在 `!tailscale0` 丢弃 `100.64.0.0/10` 的规则，执行：
   ```sh
   sudo iptables -I INPUT 1 -i lo -s 100.64.0.0/10 -j ACCEPT
   ```

3. **验证 NAS 能否直连远端设备的 `RAATServer` TCP `9200` 端口**
   ```sh
   curl -v --connect-timeout 3 telnet://<远端IP>:9200
   ```
   若超时或被拒绝，请检查 VPN 路由/ACL 及远端主机防火墙（例如 macOS 需在 **系统设置 → 网络 → 防火墙 → 选项** 中允许 **Roon** 与 **RAATServer** 传入连接）。

4. **核对 `RoonServer_log.txt` 日志**
   ```sh
   grep -iE "<远端IP>|raatserver|GOT SERVER" /path/to/RoonServer/Logs/RoonServer_log.txt | tail -n 30
   ```
   正常收到发现回包后，日志会出现 `[raatserver] GOT SERVER` 及随后建立音频连接的记录。

---

## 二、远端 macOS / iPhone 通过 Tailscale 接入

### Q3：iPhone 连上了 Tailscale 且与 Mac 在同一局域网，为什么能看到 Mac 音频却看不到 iPhone 音频？

#### 原因

- Mac 上运行的 Agent 监听本地 Wi-Fi 网卡（如 `en0`，`192.168.1.0/24`），收到 iPhone 的 SOOD 发现包后，默认带着 iPhone 的**局域网 IP**（如 `192.168.1.8`）上报给 Hub。
- 如果未将远端局域网（`192.168.1.0/24`）作为 Tailscale 子网路由广播给 NAS，Roon Server 收到发现包后无法路由到 `192.168.1.8`，只能通过 Tailscale 联系 iPhone 的 **Tailscale IP**（如 `100.64.0.5`）。

#### 方案 A（推荐，无需广播整个子网）：使用 `VPN / reachable IP` 直连 iPhone 的 Tailscale IP

1. **固定 iPhone 的 Wi-Fi MAC 地址**
   - iOS 默认启用随机 MAC（私有无线局域网地址，例如 `b6:c1:8f:73:0b:d4` 这类本地管理 MAC），一旦轮换就需要重新共享设备。
   - 在 iPhone 上打开：**设置 → 无线局域网 → 点击当前 Wi-Fi 右侧 ⓘ → 私有无线局域网地址**，改为 **固定** 或 **关闭**。

2. **在 Hub Web 界面为 iPhone 填写 Tailscale IP（`advertise_ip`）**
   - 在 Hub **Overview** 页面中，点击对应设备（如 **iPhone 16**）右侧的 **Edit**；
   - 在 **VPN / reachable IP (optional)** 中填入 iPhone 的 Tailscale IP（如 `100.64.0.5`）并点击 **Save**（配置会实时推送给 Agent，无需重启 Hub）；
   - 确认 **Overview** 中该设备的地址列显示 `via 100.64.0.5`，且 **Recent activity** 出现类似 `iPhone 16 (100.64.0.5, MacBook Pro) → Core: Roon Ready discovery` 的记录。

3. **在 Roon 中启用 iPhone 音频设备**
   - 在 iPhone 上**前台打开 Roon App**，进入 **Settings → Audio** 查看并启用 iPhone 音频设备。
   - *(注：若 NAS 上 Hub 与 Roon Server 同机且运行 Tailscale，需已按 [Q1](#q1hub-显示-delivered-to-core-正常增长为什么-roon-仍看不到远端音频设备) 放行 `lo` 上的 `100.64.0.0/10` 流量。)*

#### 方案 B（适合远端还有无法安装 Tailscale 的数播/音箱）：开启 Tailscale 子网路由

如果远端局域网（`192.168.1.0/24`）内还有 Roon Ready 数播、AirPlay 音箱等无法单独安装 Tailscale 的设备，可以在该网段常开设备（Mac 或路由器）上广播子网路由（`--advertise-routes=192.168.1.0/24`），在 Tailscale 控制台批准，并在 NAS 上开启 `tailscale set --accept-routes`，使 NAS 能直接路由到 `192.168.1.x`。

---

### Q4：在 macOS 上同机运行 Agent 与 Roon App 时有哪些注意事项？

1. **允许传入连接（macOS 防火墙）**
   - 若开启了 macOS 系统防火墙，请在 **系统设置 → 网络 → 防火墙 → 选项** 中确认 **Roon**、**RAATServer**（以及作为 Hub 或服务运行的 **roon-site-bridge**）均设为 **允许传入连接**，否则 Roon Server 无法回连本机的 TCP `9200` 与音频流端口。
2. **本机 Tailscale IP 自动识别**
   - Agent 启动时会自动探测连接 Hub 所使用的本机可达 IP（例如 Tailscale `100.64.0.3`）并关联本机硬件 MAC，因此本机 Mac 无需手动填写 `VPN / reachable IP`，直接共享即可。
3. **保持唤醒**
   - 当 Mac 用作远端 Agent 时，建议在 **系统设置 → 电池 / 能源** 中防止显示器关闭后自动休眠，避免 Agent 与音频连接中断。

---

### Q5：站点显示 `online` 且 `Core → site` 增长，但 `site → Core` 始终为 `0`、设备显示 `not on network`，是什么原因？

#### 典型现象

- 在 Hub 的 **Overview** 页面中，远端站点显示 `online` 且心跳正常刷新，`Core → site` 计数持续增加，但 `site → Core` 始终为 `0`，已共享设备的地址列显示 **`not on network`**、`Last heard` 显示 **`not yet`**。
- 查看 Agent 日志（macOS 执行 `tail -n 50 /var/log/roon-site-bridge.log`，Linux 执行 `sudo journalctl -u roon-site-bridge -n 50 --no-pager`）可以看到：
  - Agent 配置的 Hub 地址是局域网 IP（如 `hub 192.168.22.249:9005`），且日志中始终没有 `allowed: ...` 与 `found at ...`；
  - 日志出现如下诊断警告：
    ```text
    WARNING: ignoring valid hub packet from 100.64.0.2 (configured hub is 192.168.22.249) — asymmetric VPN/Tailscale routing? Set hub_address to 100.64.0.2 in hub Settings and update this agent's config
    no reply from hub 192.168.22.249:9005 after 30s since startup (check hub_address, VPN return path, keys, clocks)
    ```

#### 根本原因

**Tailscale / 多网卡 VPN 下的非对称源 IP：**

1. 当 Hub 未设置 `hub_address` 时，默认会把自己的局域网 IP（如 `192.168.22.249:9005`）写入 Agent 配置。
2. Agent 通过 Tailscale 路由将心跳发往 `192.168.22.249:9005`（源 IP 为 `100.64.0.3`），Hub 正常收到并将站点标记为 **`online`**。
3. 当 Hub 向 `100.64.0.3:9005` 回发配置（`TypeConfig`）和发现请求（`TypeDiscovery`）时，Hub 主机内核经 `tailscale0` 发出该 UDP 包，**源 IP 变成了 Hub 的 Tailscale IP（`100.64.0.2`）**，而非 `192.168.22.249`。
4. Agent 仅接收来源 IP 与配置项 `hub`（`192.168.22.249`）一致的隧道包，因此丢弃了来自 `100.64.0.2` 的所有回包，导致 Agent 从未收到共享设备列表。

#### 解决方案

1. 打开 Hub Web 管理界面 → **Settings**，在 **Hub address**（`hub_address`）中填写 Hub 的 Tailscale IP（例如 `100.64.0.2`），点击 **Save & restart hub**。
2. 更新 Agent 配置（二选一）：
   - 在 **Sites** 页面重新复制该站点的一键安装命令，并在 Agent 机器上重新运行；或
   - 手动将 Agent 机器 `/opt/roon-site-bridge/config.json` 中的 `"hub"` 改为 `"100.64.0.2:9005"`，然后重启 Agent（macOS：`sudo launchctl kickstart -k system/com.roon-site-bridge`；Linux：`sudo systemctl restart roon-site-bridge`）。
3. 核对 Agent 日志中已出现 `allowed: ...` 和 `found at <Agent IP>`，且 Hub 的 **Overview** 页面已显示设备 IP 且 `site → Core` 开始增长。
