# 常见问题与排查（Q&A）

本文记录在 **Tailscale 组网、Hub 与 Roon Server 同机部署在 Linux / QNAP QTS NAS** 场景下的典型问题与解决方案。

---

## Q1：Hub 显示 `Delivered to Core` 正常增长，`rp_filter=0` 且 NAS 到远端 `9200` 端口畅通，为什么 Roon 仍然看不到远端音频设备？

### 现象与日志特征

典型环境：
- **Hub + Roon Server** 同机运行在 Linux / QNAP QTS NAS（例如局域网 IP `192.168.22.249`，Tailscale IP `100.64.0.2`，Roon Server 运行在 `network_mode: host` 容器或宿主机中）。
- **Agent + Roon / RAATServer** 运行在远端设备（例如 macOS，Tailscale IP `100.64.0.3`）。

检查结果均看似正常，但 Roon App 的 **Settings → Audio** 中始终不出现远端音频设备：

1. Hub Web 界面显示 `Core → site`、`site → Core` 与 `Delivered to Core` 计数均正常增长，且 Recent activity 显示远端设备已向 Core 转发 Roon Ready discovery。
2. Linux 反向路径校验已关闭：
   ```sh
   sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.lo.rp_filter
   # net.ipv4.conf.all.rp_filter = 0
   # net.ipv4.conf.lo.rp_filter = 0
   ```
3. NAS 可以直接连通远端 `RAATServer` 的 TCP `9200` 端口（说明 Tailscale 路由与远端防火墙均正常）：
   ```sh
   curl -v --connect-timeout 3 telnet://100.64.0.3:9200
   # * Connected to 100.64.0.3 (100.64.0.3) port 9200
   ```
4. 查看 NAS 上 `RoonServer_log.txt`，可以看到远端 Roon 客户端连接并触发了设备刷新，但**始终没有收到来自远端 `100.64.0.3` 的 RAATServer 发现回包**（没有 `[raatserver] GOT SERVER` 记录）：
   ```text
   Info: [remoting/serverconnectionv2] Client connected: 100.64.0.3:52850
   Trace: [raatserver] [sood] Refreshing device list
   Warn: [servicemanager] failed to query for services 'com.roonlabs.raatserver.tcp' in domains 'addr:__ADDR__': Result[Status=NetworkError]
   ```

### 根本原因

Linux 上的 **Tailscale** 默认会在 `iptables` 的 `INPUT` 链中挂载 `ts-input` 防伪造链，包含两条关键规则：

- 仅放行本机自身 Tailscale IP（如 `100.64.0.2/32`）经由 `lo` 进入；
- **丢弃所有源地址属于 `100.64.0.0/10`、但入接口不是 `tailscale0` 的数据包**（`! -i tailscale0 -s 100.64.0.0/10 -j DROP`）。

当 Hub 与 Roon Server 运行在同一台 NAS 上时：

1. Hub 通过 raw socket 伪造远端设备源地址发送发现回包：`src=100.64.0.3 → dst=192.168.22.249`。
2. 由于目标 IP 是本机地址，Linux 内核通过 **`lo`（环回接口）** 投递给本机。
3. 数据包进入 `INPUT` 链后命中 `ts-input` 的 `! -i tailscale0 -s 100.64.0.0/10 -j DROP` 规则，被内核静默丢弃。
4. 因为 raw socket 的 `sendto()` 仍返回成功，Hub 面板会照常累加 `Delivered to Core`，但 Roon Server 实际上一个回包都没收到。

### 验证方法

在 NAS 上查看 `ts-input` 链的命中计数，可以看到 `DROP ... !tailscale0 ... 100.64.0.0/10` 的 `pkts` 计数不断增长：

```sh
sudo iptables -L ts-input -n -v
```

### 解决方案

在 NAS 的 `INPUT` 链最前面放行来自 `lo` 接口的 `100.64.0.0/10` 流量：

```sh
sudo iptables -I INPUT 1 -i lo -s 100.64.0.0/10 -j ACCEPT
```

说明：
- **安全性**：限定了 `-i lo`，仅放行本机环回接口的流量，不会放行任何来自外部网卡的伪造包。
- **稳定性**：规则插入在 `INPUT` 链中 `-j ts-input` 跳转之前，避免 Tailscale 重载或刷新 `ts-input` 链时将该规则清空。
- **生效方式**：添加规则后，重启远端 Roon App（或在 Roon 中打开 **Settings → Audio** 等待下一次 SOOD 刷新），音频设备即可出现。
- **重启持久化**：`iptables` 规则在 NAS 重启后会失效，建议将上述命令加入开机自启脚本（例如 QNAP QTS 的 `autorun.sh` 或 Linux 的 `systemd` / `iptables-persistent`）。

---

## Q2：Hub 与 Roon Server 同机部署在 Linux / NAS 上时，完整的排查顺序是什么？

若 Hub 面板已显示 `Delivered to Core > 0`，但 Roon 仍看不到远端音频设备，建议按以下顺序逐项检查：

1. **检查 `rp_filter`（反向路径校验）**
   ```sh
   sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.lo.rp_filter
   ```
   若其中任一项为 `1`，内核会丢弃经 `lo` 投递的伪造源地址包，需放宽：
   ```sh
   sudo sysctl -w net.ipv4.conf.all.rp_filter=2 net.ipv4.conf.lo.rp_filter=0
   ```

2. **检查 Tailscale `ts-input` 防火墙链（使用 Tailscale `100.64.0.0/10` 时必查）**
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
   若超时或被拒绝，请检查 VPN 路由/ACL 以及远端主机防火墙（例如 macOS 需在 **系统设置 → 网络 → 防火墙 → 选项** 中允许 **Roon** 和 **RAATServer** 传入连接）。

4. **核对 `RoonServer_log.txt` 日志**
   ```sh
   grep -iE "<远端IP>|raatserver|GOT SERVER" /path/to/RoonServer/Logs/RoonServer_log.txt | tail -n 30
   ```
   正常收到发现回包后，日志中会出现 `[raatserver] GOT SERVER` 及随后建立音频连接的记录。
