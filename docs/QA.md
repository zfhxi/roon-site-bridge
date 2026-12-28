# Troubleshooting & Q&A

> Language / 语言：**English** · [中文](QA-zh.md)

This document covers common issues and solutions when running Roon Site Bridge over **Tailscale**, co-hosting the **Hub and Roon Server on the same Linux / QNAP QTS NAS**, and connecting **remote macOS / iPhone clients**.

## Contents

- [1. Hub & Roon Server Co-hosted on Linux / NAS with Tailscale](#1-hub--roon-server-co-hosted-on-linux--nas-with-tailscale)
  - [Q1: The Hub shows `Delivered to Core` increasing, why does Roon still not list the remote audio device?](#q1-the-hub-shows-delivered-to-core-increasing-why-does-roon-still-not-list-the-remote-audio-device)
  - [Q2: What is the full checklist for troubleshooting a co-hosted Linux / NAS Hub?](#q2-what-is-the-full-checklist-for-troubleshooting-a-co-hosted-linux--nas-hub)
- [2. Remote macOS / iPhone Clients over Tailscale](#2-remote-macos--iphone-clients-over-tailscale)
  - [Q3: My iPhone is on Tailscale and on the same remote LAN as my Mac — why does Roon show my Mac's audio but not my iPhone's?](#q3-my-iphone-is-on-tailscale-and-on-the-same-remote-lan-as-my-mac--why-does-roon-show-my-macs-audio-but-not-my-iphones)
  - [Q4: What should I check when running the Agent and Roon App on the same Mac?](#q4-what-should-i-check-when-running-the-agent-and-roon-app-on-the-same-mac)

---

## 1. Hub & Roon Server Co-hosted on Linux / NAS with Tailscale

### Q1: The Hub shows `Delivered to Core` increasing, why does Roon still not list the remote audio device?

#### Typical Setup & Symptoms

- **Hub + Roon Server** run on the same Linux / QNAP QTS NAS (e.g., LAN IP `192.168.22.249`, Tailscale IP `100.64.0.2`, with Roon Server running on the host or in a `network_mode: host` container).
- **Agent + Roon / RAATServer** run on a remote machine (e.g., macOS at Tailscale IP `100.64.0.3`).

Everything looks healthy, yet the remote audio device never appears under **Settings → Audio** in Roon:

1. The Hub web UI shows `Core → site`, `site → Core`, and `Delivered to Core` increasing, and Recent activity logs Roon Ready discovery forwarded to the Core.
2. Linux reverse-path filtering is disabled:
   ```sh
   sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.lo.rp_filter
   # net.ipv4.conf.all.rp_filter = 0
   # net.ipv4.conf.lo.rp_filter = 0
   ```
3. The NAS can reach the remote `RAATServer` on TCP port `9200`:
   ```sh
   curl -v --connect-timeout 3 telnet://100.64.0.3:9200
   # * Connected to 100.64.0.3 (100.64.0.3) port 9200
   ```
4. `RoonServer_log.txt` on the NAS shows the remote Roon client connecting and triggering a refresh, but **never logs receiving a discovery reply from `100.64.0.3`** (no `[raatserver] GOT SERVER` entry):
   ```text
   Info: [remoting/serverconnectionv2] Client connected: 100.64.0.3:52850
   Trace: [raatserver] [sood] Refreshing device list
   Warn: [servicemanager] failed to query for services 'com.roonlabs.raatserver.tcp' in domains 'addr:__ADDR__': Result[Status=NetworkError]
   ```

#### Root Cause

On Linux, **Tailscale** installs an anti-spoofing chain named `ts-input` in `iptables` (`INPUT`), which contains two key rules:

- Allow only the host's own Tailscale IP (e.g., `100.64.0.2/32`) arriving on `lo`;
- **Drop all packets sourced from `100.64.0.0/10` arriving on any interface other than `tailscale0`** (`! -i tailscale0 -s 100.64.0.0/10 -j DROP`).

When the Hub and Roon Server share the same NAS:

1. The Hub uses a raw socket to spoof the remote endpoint's source IP: `src=100.64.0.3 → dst=192.168.22.249`.
2. Because the destination IP is local, Linux delivers the packet through **`lo` (loopback)**.
3. Entering `INPUT` on `lo`, the packet matches `! -i tailscale0 -s 100.64.0.0/10 -j DROP` in `ts-input` and is silently dropped by the kernel.
4. Because `sendto()` on the raw socket still succeeds, the Hub increments `Delivered to Core`, while Roon Server never receives a single reply.

#### Verification

Inspect the `ts-input` packet counters on the NAS; you will see the `pkts` counter rising on the `DROP ... !tailscale0 ... 100.64.0.0/10` rule:

```sh
sudo iptables -L ts-input -n -v
```

#### Solution

Insert a rule at the top of `INPUT` allowing `100.64.0.0/10` traffic arriving on `lo`:

```sh
sudo iptables -I INPUT 1 -i lo -s 100.64.0.0/10 -j ACCEPT
```

Notes:
- **Security:** Scoped to `-i lo`, so it only permits local loopback delivery and does not accept spoofed packets from external interfaces.
- **Stability:** Placed before the `-j ts-input` jump in `INPUT`, so Tailscale will not wipe it out when refreshing `ts-input`.
- **Effect:** After adding the rule, restart the remote Roon app (or open **Settings → Audio** and wait a few seconds for the next SOOD refresh); the audio device will appear immediately.
- **Persistence:** `iptables` rules do not survive a reboot. Add the command to a startup script (such as `autorun.sh` on QNAP QTS, or `systemd` / `iptables-persistent` on Linux).

---

### Q2: What is the full checklist for troubleshooting a co-hosted Linux / NAS Hub?

If the Hub shows `Delivered to Core > 0` but Roon does not display the remote audio device, check these four items in order:

1. **Check Linux `rp_filter` (reverse-path filtering)**
   ```sh
   sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.lo.rp_filter
   ```
   If either is `1`, Linux drops spoofed raw packets delivered via `lo`. Relax it with:
   ```sh
   sudo sysctl -w net.ipv4.conf.all.rp_filter=2 net.ipv4.conf.lo.rp_filter=0
   ```

2. **Check Tailscale's `ts-input` chain (required when endpoints use `100.64.0.0/10`)**
   ```sh
   sudo iptables -L INPUT -n -v
   sudo iptables -L ts-input -n -v
   ```
   If `!tailscale0` drops `100.64.0.0/10`, run:
   ```sh
   sudo iptables -I INPUT 1 -i lo -s 100.64.0.0/10 -j ACCEPT
   ```

3. **Verify TCP connectivity from the NAS to the remote `RAATServer` port `9200`**
   ```sh
   curl -v --connect-timeout 3 telnet://<remote-ip>:9200
   ```
   If this times out or is refused, check VPN routes/ACLs and the remote host's firewall (on macOS, ensure **Roon** and **RAATServer** are set to **Allow incoming connections** under **System Settings → Network → Firewall → Options**).

4. **Check `RoonServer_log.txt`**
   ```sh
   grep -iE "<remote-ip>|raatserver|GOT SERVER" /path/to/RoonServer/Logs/RoonServer_log.txt | tail -n 30
   ```
   Once discovery replies reach Roon Server, `[raatserver] GOT SERVER` and the subsequent audio connection logs will appear.

---

## 2. Remote macOS / iPhone Clients over Tailscale

### Q3: My iPhone is on Tailscale and on the same remote LAN as my Mac — why does Roon show my Mac's audio but not my iPhone's?

#### Cause

- The Agent on your Mac listens on its local Wi-Fi interface (e.g., `en0`, `192.168.1.0/24`). When it hears the iPhone's SOOD discovery packet, it forwards the iPhone's **LAN IP** (e.g., `192.168.1.8`) to the Hub by default.
- Unless the remote LAN subnet (`192.168.1.0/24`) is advertised as a Tailscale subnet route to the NAS, Roon Server cannot route back to `192.168.1.8` — it can only reach the iPhone via its **Tailscale IP** (e.g., `100.64.0.5`).

#### Option A (Recommended, no subnet routing needed): Route via the iPhone's Tailscale IP (`VPN / reachable IP`)

1. **Fix the iPhone's Wi-Fi MAC address**
   - iOS enables randomized MAC addresses (*Private Wi-Fi Address*, e.g. `b6:c1:8f:73:0b:d4`) by default. When the MAC rotates, the device has to be re-shared.
   - On the iPhone, go to **Settings → Wi-Fi → ⓘ** next to the current network → **Private Wi-Fi Address**, and set it to **Fixed** or **Off**.

2. **Set `VPN / reachable IP` (`advertise_ip`) in the Hub Web UI**
   - On the Hub **Overview** page, click **Edit** next to the iPhone (e.g., **iPhone 16**).
   - Enter the iPhone's Tailscale IP (e.g., `100.64.0.5`) in **VPN / reachable IP (optional)** and click **Save** (pushed live to the Agent, no Hub restart required).
   - Confirm that **Overview** displays `via 100.64.0.5` under Address, and **Recent activity** logs `iPhone 16 (100.64.0.5, MacBook Pro) → Core: Roon Ready discovery`.

3. **Enable the iPhone audio device in Roon**
   - Open the **Roon app in the foreground** on the iPhone, then go to **Settings → Audio** and enable the iPhone endpoint.
   - *(Note: If the Hub and Roon Server share a Linux/NAS host running Tailscale, make sure you have already applied the `lo` `iptables` rule from [Q1](#q1-the-hub-shows-delivered-to-core-increasing-why-does-roon-still-not-list-the-remote-audio-device).)*

#### Option B (Best if you also have streamers/speakers that cannot run Tailscale): Advertise a Tailscale Subnet Route

If your remote LAN (`192.168.1.0/24`) also has Roon Ready streamers or AirPlay speakers that cannot run Tailscale directly, advertise `192.168.1.0/24` from an always-on node on that LAN (`--advertise-routes=192.168.1.0/24`), approve it in the Tailscale admin console, and enable `tailscale set --accept-routes` on the NAS so it can reach `192.168.1.x` directly.

---

### Q4: What should I check when running the Agent and Roon App on the same Mac?

1. **macOS Application Firewall**
   - If the firewall is enabled, open **System Settings → Network → Firewall → Options** and ensure **Roon**, **RAATServer** (and **roon-site-bridge** when running as a service or Hub) are set to **Allow incoming connections**, so Roon Server can connect back to TCP port `9200` and audio stream ports.
2. **Automatic local Tailscale IP detection**
   - On startup, the Agent automatically detects the local IP used to reach the Hub (e.g., Tailscale `100.64.0.3`) and associates it with the Mac's hardware MAC address. You do not need to manually fill in `VPN / reachable IP` for the Mac running the Agent itself.
3. **Keep the Mac awake**
   - Under **System Settings → Battery / Energy**, prevent automatic sleeping when the display is off so the Agent and active audio sessions stay online.
