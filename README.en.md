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
| Gateway | BKHD H31XF-N150, x86-64, six ports, OpenWrt | PPPoE, routing, DHCP, DNS, proxy. The console runs here too |
| Wireless AP | Xiaomi BE6500 Pro (RD08), stock firmware, SSH unlocked | Wired AP mode, Wi-Fi only |

```text
Modem ── Gateway ══ cable ══ Wireless AP ── phones, computers, smart home
            └── read-only SSH ──┘
```

### How the gateway gets Wi-Fi data

Rates, traffic, limits and proxying happen on the gateway and don't involve the AP. But only the AP knows which band a device uses and how strong its signal is. So the gateway logs in to the AP with an SSH key and runs read-only commands such as `trafficd`, `iwinfo` and `iw`. It never changes AP settings.

- **Xiaomi routers ship with SSH disabled. You have to unlock it yourself first.** The method depends on the model and firmware version. Unlocking can brick the router or void its warranty, and a firmware update may undo it.
- With several APs in a mesh, only the main one needs it.
- Install `openssh-client` on the gateway, OpenWrt's built-in SSH client won't do. Then add the AP's address and key path to `apNodes` in `site.json`.
- Without SSH everything else still works. You only miss Wi-Fi data such as signal, band and roaming.
- For other brands, adapt [`agent/collect_wireless.go`](agent/collect_wireless.go), which parses the output of Xiaomi firmware.

### Requirements

| | |
| --- | --- |
| Architecture | x86-64 only. The chassis pictures show the gateway above |
| System | OpenWrt with fw4 (nftables) and cgroup v2, and `curl` installed |
| Network | WAN is PPPoE on `eth0` (`pppoe-wan`), LAN is `br-lan` |
| Time zone | Daily totals and schedules use UTC+8 |
| HTTPS | The included Caddy setup needs a domain on Cloudflare |
| Optional | Docker, Mihomo (Nikki), Home Assistant, a Xiaomi AP with SSH unlocked |

Pages of missing optional parts stay empty. The rest works as usual.

## Let an AI install it

Paste this into a coding agent that can run commands on your computer:

```text
Install HomeLab OS on my router: https://github.com/imetn/homelab-os

1. Download the project and read README.en.md, docs/INSTALL.en.md, SECURITY.md and agent/SITE_CONFIG.md.
2. Ask me for the router's address and connect over SSH. Look, but change nothing yet: find out the model, CPU architecture, system version, network ports, WAN and LAN, disks, Docker, proxy and wireless APs. If my AP is a Xiaomi router, ask whether SSH is unlocked. If not, explain how and what the risks are, and let me decide. If I'd rather not, skip Wi-Fi data.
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
