# HomeLab OS

A self-hosted console for a home gateway running OpenWrt. See what every device is doing, control it, and change the network without locking yourself out. One Go program and one web page, no external database, no cloud account.

[中文](README.md) | English

**[Live demo](https://homelab-os.yizhe.me)**: all data is made up. Click anything, a reload resets it.

![Overview on a laptop and a phone, with fictional data](docs/images/overview-en.png)

## What it does

- **Network**: live rates per port and device, latency, Wi-Fi, topology, floor plan, and a timeline of what happened
- **Device controls**: pause, rate limits, weekly schedules and daily quotas, enforced by nftables on the gateway
- **Proxy**: Mihomo groups, node tests, traffic by device and country, optional automatic exit switching
- **Speed tests**: internet, LAN and proxy, with history
- **Storage and containers**: disk health, files, Samba, Docker
- **Safe changes**: every network change is backed up first. A separate guard process rolls it back unless you confirm, and `:4443` stays open as a rescue page

It works on phones and desktops, in English and Chinese, light and dark.

## Before you install

**It is not promised to work perfectly in your environment.** It was written around the devices in my home and has only been fully verified on them. Other hardware or networks will probably need changes. When something breaks, have your AI assistant read the code, find the cause and adapt it. That is the recommended way to use this project.

### The hardware I use

| Role | Device | What it does |
| --- | --- | --- |
| Gateway | MINISFORUM GK41, J4125, two gigabit ports, iStoreOS | PPPoE, routing, DHCP, DNS, proxy. The console runs here too |
| Wireless AP | Two TP-Link TL-XDR5410 EasyMesh units, stock firmware | Both in wired AP mode, Wi-Fi only. The two units are cabled together too |

```text
Modem ── Gateway ══ cable ══ Living-room AP ══ cable ══ Bedroom AP
             └──── read-only HTTP ────┘
```

### How the gateway gets Wi-Fi data

Rates, traffic, limits and proxying happen on the gateway and don't involve the AP. But only the AP knows which band a device uses, how strong its signal is and which AP it hangs off. Mine is two TP-Link TL-XDR5410 EasyMesh units, all cabled: the living-room one to the gateway, the bedroom one to the living-room unit. No wireless backhaul.

The gateway does not flash the AP, does not unlock SSH and does not need `openssh-client`. It talks to the AP's web UI from its own process: logs in once with the `httpPassword` from `apNodes` in `site.json`, gets a `stok` session, then keeps reusing that session to read the `online_host` table read-only. It never logs out, because logging out would invalidate the session the next poll depends on. Each row gives the station's MAC, IP, hostname, SSID, 2.4G or 5G, signal in dBm, wired or wireless, and the mesh node it is attached to.

- **Only the main AP is queried.** Every `online_host` row carries `is_mesh` and the parent node's MAC, so one table covers the stations of both APs. Only the node without `isMesh` needs `provider: "tplink"` and the password; the satellite is there to label the floor plan.
- **Read-only.** One login, one table read. No AP setting is touched.
- **A wrong password gets locked out.** The firmware imposes a 20-second penalty on repeated failures, so the code stops trying for five minutes after a rejection instead of deepening the lockout.
- **Missing values stay empty.** `online_host` carries no trustworthy negotiated rate, SNR or PHY rate, so those fields are left blank rather than filled with estimates.
- **Change the address or password in `apNodes` in `site.json`**, no rebuild needed.
- **Other brands need another provider.** `apNodes[].provider` has two paths today: `"tplink"` uses the web UI JSON above; leaving it empty uses OpenWrt `iwinfo` over SSH with `trafficd` (the Xiaomi firmware path). See [`agent/collect_wireless_tplink.go`](agent/collect_wireless_tplink.go) and [`agent/collect_wireless.go`](agent/collect_wireless.go).
- **Without Wi-Fi data everything else still works.** Rates, traffic, limits and proxying are unaffected; you only miss band, signal and roaming.

### Requirements

| | |
| --- | --- |
| Architecture | x86-64 only. The chassis pictures show the gateway above |
| System | OpenWrt with fw4 (nftables) and cgroup v2, and `curl` installed |
| Network | WAN is PPPoE on `eth0` (`pppoe-wan`), LAN is `br-lan` |
| Time zone | Daily totals and schedules use UTC+8 |
| HTTPS | The included Caddy setup needs a domain on Cloudflare |
| Optional | Docker, Mihomo (Nikki), Home Assistant, a TP-Link EasyMesh AP you can log in to |

Pages of missing optional parts stay empty. The rest works as usual.

## Let an AI install it

Paste this into a coding agent that can run commands on your computer:

```text
Install HomeLab OS on my router: https://github.com/SimonWenHZ/homelab-os

1. Download the project and read README.en.md, docs/INSTALL.en.md, SECURITY.md and agent/SITE_CONFIG.md.
2. Ask me for the router's address and connect over SSH. Look, but change nothing yet: find out the model, CPU architecture, system version, network ports, WAN and LAN, disks, Docker, proxy and wireless APs. If my AP is a TP-Link EasyMesh unit, ask for its web UI password and put it in `apNodes` in site.json. The login is read-only and changes no AP setting; without the password, skip Wi-Fi data.
3. Compare that with the verified setup in the README. Tell me what works as is, what needs adapting, what won't work, and what you plan to change. If my router isn't a good fit, say so. Wait for my approval.
4. Back up the router's configuration to my computer first. Then write site.json to match my real network and deploy with the project's own script. Don't format any disk, and don't touch my existing WAN, firewall or proxy settings.
5. When a password or token is needed, tell me how to enter it in my own terminal. Don't ask me to paste it into the chat.
6. After installing, check every module: network, device controls, proxy, speed tests, storage, containers and the rescue page. Compare what the pages show with the router's real state. When something is wrong, read the code, find the cause, make it work and check again. The project does not promise to fit my environment, adapting it is your job. Ask me before any test that could cut the connection or affect other devices.
7. Finish with a table showing whether each module works, lacks hardware or a service, or was not verified. Don't call anything working if you didn't test it. Then tell me how to open the console, update it and uninstall it.
```

To do it yourself, see the [install steps](docs/INSTALL.en.md).

The console runs as root. Keep it on your LAN or a trusted VPN, never on the public internet. See [SECURITY.md](SECURITY.md).

## Contributing

`pnpm install && pnpm dev` starts the web page, `pnpm test` runs the tests. [CONTRIBUTING.md](CONTRIBUTING.md) explains the structure and the rules.

## License

[MITNC-1.0](LICENSE) (MIT + NO CLAUDE). Copyright (c) 2026 HomeLab OS contributors. The terms are close to MIT: you may use, change, share and sell it, as long as you keep the full license text. Anthropic and its affiliates are granted no rights. You may still use tools such as Claude to install and change this project for yourself. This is a source-available license, not an OSI-approved open source license.

Includes [Liquid Glass UI](vendor/liquid-glass) (MIT) and map data from Natural Earth (public domain). Product names and logos belong to their owners and are only used to identify them. This project is not affiliated with any of them.
