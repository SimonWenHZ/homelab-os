# HomeLab OS

跑在 OpenWrt 家用网关上的控制台：看清每台设备在做什么，随手管控，改网络也不会把自己锁在外面。一个 Go 程序加一套网页，不需要外部数据库，也不需要云账号。

中文 | [English](README.en.md)

**[在线演示](https://homelab-os.yizhe.me)**：数据全是虚构的，可以随便点，刷新就还原。

![电脑和手机上的概览页，图中均为虚构数据](docs/images/overview-zh.png)

## 能做什么

- **网络**：各网口和设备的实时网速、延迟、Wi-Fi、拓扑、户型图，以及回看发生过什么的时光机
- **设备管控**：暂停上网、限速、每周排期、每日配额，由网关的 nftables 执行
- **代理**：Mihomo 策略组、节点测速、按设备和国家统计流量，可选自动切换出口
- **测速**：外网、内网、代理，带历史
- **存储与容器**：磁盘健康、文件、Samba、Docker
- **安全改动**：网络改动先备份，没确认就由独立的守护进程回滚，另有 `:4443` 救援页面

手机和电脑都能用，支持中英文和深浅色。

## 安装之前

**不承诺在你的环境里直接完美运行。** 它是围绕我家这一套设备写的，也只在这套设备上完整验证过。换了硬件或网络，多半要改一改。遇到问题，让你的 AI 助手读代码、查原因、帮你适配，这也是推荐的用法。

### 我用的硬件

| 角色 | 设备 | 负责什么 |
| --- | --- | --- |
| 网关（软路由） | MINISFORUM GK41，J4125，双千兆网口，iStoreOS | 拨号、路由、DHCP、DNS、代理，控制台也跑在这里 |
| 无线 AP | 两台 TP-Link TL-XDR5410 易展版，原厂固件 | 有线 AP 模式，只负责 Wi-Fi；主卧那台用 5G 回程挂在客厅那台 |

```text
光猫 ── 网关 ══ 网线 ══ 客厅 AP ══ 5G 回程 ══ 主卧 AP
         └──── HTTP 只读查询 ────┘
```

### 网关怎么拿到 Wi-Fi 数据

网速、流量、限速和代理都在网关上完成，和 AP 无关。但设备连的是哪个频段、信号多强、挂在哪台 AP 上，只有 AP 自己知道。我这套是两台 TP-Link TL-XDR5410 易展版：客厅那台用网线接网关，主卧那台用 5G 无线回程挂在客厅那台上。

网关不给 AP 刷固件、不解锁 SSH，也不用装 `openssh-client`。它在自己进程里直接请求 AP 的 Web 后台：用 `site.json` 里 `apNodes` 的 `httpPassword` 登录一次拿到 `stok` 会话，之后一直复用这个会话，只读地拉 `online_host` 表；不主动登出，因为登出会把下一次轮询要用的会话作废。拿到的就是每台终端的 MAC、IP、主机名、SSID、2.4G 还是 5G、信号强度（dBm）、有线还是无线、挂在哪台易展节点上。

- **只登录主 AP。** 易展的 `online_host` 每行都带 `is_mesh` 和所属节点的 MAC，主 AP 一张表就覆盖客厅和主卧两台 AP 的终端。所以只有不设 `isMesh` 的那台要写 `provider: "tplink"` 和密码，副 AP 只用来在页面上标位置。
- **全程只读。** 一次登录加一次读表，不改 AP 的任何设置。
- **密码错了会被锁。** 固件对连续错密码有 20 秒惩罚，所以代码在密码被拒后 5 分钟内不再尝试，免得越试锁得越久。
- **没有可信值的字段留空。** `online_host` 里没有可靠的协商速率、SNR 和 PHY 速率，这些字段空着，不填估算值。
- **换地址或密码只改 `site.json`** 的 `apNodes`，不用重新编译。
- **别的品牌要另写 provider。** `apNodes[].provider` 现在两条路：`"tplink"` 走上面的 Web 后台 JSON，留空走 OpenWrt 的 `iwinfo`（SSH 加 `trafficd`，小米固件那套）。代码分别在 [`agent/collect_wireless_tplink.go`](agent/collect_wireless_tplink.go) 和 [`agent/collect_wireless.go`](agent/collect_wireless.go)。
- **拿不到 Wi-Fi 数据也不影响别的。** 网速、流量、限速、代理照常，只是少了频段、信号和漫游这些。

### 环境要求

| | |
| --- | --- |
| 架构 | 只支持 x86-64。机箱图按上面那台网关绘制 |
| 系统 | OpenWrt，fw4（nftables），cgroup v2，并装好 `curl` |
| 网络 | WAN 为 `eth0` 上的 PPPoE（`pppoe-wan`），LAN 为 `br-lan` |
| 时区 | 每日统计和排期用北京时间 |
| HTTPS | 自带的 Caddy 配置需要一个托管在 Cloudflare 的域名 |
| 可选 | Docker、Mihomo（Nikki）、Home Assistant、能登录 Web 后台的 TP-Link 易展 AP |

没装可选组件时，对应页面没有数据，其余照常。

## 让 AI 帮你装

把下面这段复制给能在你电脑上运行命令的 AI 编程助手：

```text
帮我把 HomeLab OS 装到我的软路由上：https://github.com/imetn/homelab-os

1. 下载项目，读完 README.md、docs/INSTALL.md、SECURITY.md 和 agent/SITE_CONFIG.md。
2. 问我软路由的地址，用 SSH 登录。先只看不改：查清型号、CPU 架构、系统版本、网口、WAN 和 LAN、磁盘、Docker、代理和无线 AP。如果 AP 是 TP-Link 易展，问我 Web 后台密码，写进 site.json 的 apNodes；只读登录，不改 AP 设置，拿不到密码就跳过 Wi-Fi 数据。
3. 对照 README 里已验证的环境，告诉我哪些能直接用、哪些要适配、哪些用不了，以及你打算改什么。不适合装就直说。等我同意再动手。
4. 先备份路由器配置并下载到我的电脑，再按真实情况写好 site.json，用项目自带的脚本部署。不要格式化磁盘，不要改动我现有的拨号、防火墙和代理设置。
5. 需要设置密码或填写令牌时，告诉我在自己的终端里怎么操作，不要让我发到聊天里。
6. 装完逐个模块检查：网络、设备管控、代理、测速、存储、容器、救援页面。拿页面数据和路由器上的实际情况对比，有问题就读代码、找原因、改到能用，再查一遍。这个项目不保证适配我的环境，适配是你的工作。会断网或影响其他设备的测试，先问我。
7. 最后列一张表：每个模块是正常、缺少硬件或服务，还是没有验证。没测过的不要说正常。再告诉我怎么打开控制台、怎么更新、怎么卸载。
```

想自己动手，看[安装步骤](docs/INSTALL.md)。

控制台以 root 运行，只放在局域网或可信 VPN 里，不要暴露到公网。详见 [SECURITY.md](SECURITY.md)。

## 参与开发

`pnpm install && pnpm dev` 启动网页，`pnpm test` 跑测试。代码结构和约定见 [CONTRIBUTING.md](CONTRIBUTING.md)。

## 许可证

[MITNC-1.0](LICENSE)（MIT + NO CLAUDE）。版权所有 (c) 2026 HomeLab OS contributors。条款与 MIT 相近，可以使用、修改、分发和商用，须保留许可证全文；不授权给 Anthropic 及其关联方。你自己用 Claude 等工具安装和修改本项目不受限制。它属于源码可用许可证，不是 OSI 认可的开源许可证。

包含 [Liquid Glass UI](vendor/liquid-glass)（MIT）和 Natural Earth 地图数据（公有领域）。产品名称与标志归各自所有者，仅用于识别，本项目与它们没有关联。
