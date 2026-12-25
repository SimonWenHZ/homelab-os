import { APS, DAY_BYTES, apOf, devices, online, proxyShare, rate, ssidOf, state, uplinkOf, wan, type Band, type Device } from "./home.ts";
import { DOMAINS, egressOf, flows, proxies } from "./proxy.ts";
import { DAY, HOUR, T0, dateOf, hash, noise, rnd, round, sec, seedOf, t } from "./util.ts";

export const CATEGORIES = [
  ["streaming", "视频与流媒体", "#ef4444", 46], ["dev", "开发与代码", "#0f172a", 31], ["ai", "AI / LLM", "#8b5cf6", 38],
  ["cloud", "云服务与办公", "#3b82f6", 22], ["apple", "Apple / iCloud", "#64748b", 14], ["social", "社交与通讯", "#10b981", 12],
  ["homelab", "自建与内网", "#006FFF", 9], ["smart", "智能家居 / IoT", "#f97316", 9],
] as const;

export interface Container { id: string; name: string; image: string; cpu: number; mem: number; limit: number; ports: string; running: boolean; since: number }
const container = (name: string, image: string, cpu: number, mem: number, limit: number, ports = ""): Container => ({
  id: rnd(seedOf(name)).toString(16).slice(2, 14).padEnd(12, "0"), name, image, cpu, mem, limit, ports, running: true,
  since: T0 - (3 + 40 * hash(name + "up")) * DAY,
});
export const containers: Container[] = [
  container("home-assistant", "ghcr.io/home-assistant/home-assistant:stable", 1.4, 612, 1536),
  container("immich-server", "ghcr.io/immich-app/immich-server:release", 3.2, 884, 2048, "2283:2283"),
  container("jellyfin", "jellyfin/jellyfin:latest", 2.1, 420, 2048, "8096:8096"),
  container("caddy", "caddy:2-alpine", 0.1, 18, 256, "443:443"),
  container("immich-postgres", "ghcr.io/immich-app/postgres:16", 0.9, 268, 1024),
  container("openlist", "openlistteam/openlist:latest", 0.1, 31, 512, "5244:5244"),
  container("immich-redis", "valkey/valkey:8", 0.2, 22, 256),
  container("uptime-kuma", "louislam/uptime-kuma:1", 0.4, 96, 512, "3001:3001"),
];
const uptime = (c: Container, ts: number): string => {
  if (!c.running) return "Exited (0)";
  const s = (ts - c.since) / 1000;
  return s < 60 ? `Up ${Math.max(1, Math.floor(s))} seconds` : s < 3600 ? `Up ${Math.floor(s / 60)} minutes` : s < 172800 ? `Up ${Math.floor(s / 3600)} hours` : `Up ${Math.floor(s / 86400)} days`;
};

export const fan = { mode: "auto", dutyPct: 60, autoStartC: 40, autoRampC: 45, autoFullC: 75, autoStartPct: 47 };
export function fanState(ts: number): Record<string, unknown> {
  const duty = fan.mode === "full" ? 100 : fan.mode === "manual" ? fan.dutyPct : fan.autoStartPct;
  return {
    available: true, chip: "ITE IT8784E", hwmonName: "hwmon4", rpm: Math.round(duty * 35 + 40 * noise(5, ts / 5000)), mode: fan.mode,
    dutyPct: duty, pwm: Math.round(duty * 2.55), cpuPeciC: 43, boardTempC: 39, vrmTempC: 46,
    autoStartC: fan.autoStartC, autoStopC: fan.autoStartC - 3, autoRampC: fan.autoRampC, autoFullC: fan.autoFullC, autoStartPct: fan.autoStartPct,
  };
}

const series = <T>(n: number, step: number, now: number, f: (at: number) => T): Array<T & { at: number }> => {
  const last = Math.floor(now / step) * step;
  return Array.from({ length: n }, (_, i) => {
    const at = last - (n - 1 - i) * step;
    return { at, ...f(at) };
  });
};

const count = (list: Device[], ts: number, ap: number, band?: Band): number =>
  list.filter((d) => !d.port && apOf(d, ts) === ap && (!band || d.band === band)).length;

export function radioRows(ts: number): Array<Record<string, unknown>> {
  const here = devices.filter((d) => online(d, ts));
  const n = (band: Band): number => here.filter((d) => d.band === band).length;
  return [
    { iface: "wl0", ssid: "HomeLab (5G)", band: "5 GHz", channel: 149, freqGhz: "5.745 GHz", widthMhz: 160, txPowerDbm: 30, noiseFloorDbm: -96, maxRateMbps: 5764, coChannelExternal: 0, strongNeighbors: 0, strongestDbm: 0, clientsCount: n("5g") },
    { iface: "wl1", ssid: "HomeLab (2.4G)", band: "2.4 GHz", channel: 6, freqGhz: "2.437 GHz", widthMhz: 20, txPowerDbm: 27, noiseFloorDbm: -92, maxRateMbps: 688, coChannelExternal: 2, strongNeighbors: 0, strongestDbm: -71, clientsCount: n("2.4g") },
    { iface: "wl2", ssid: "HomeLab-IoT", band: "2.4 GHz", channel: 6, freqGhz: "2.437 GHz", widthMhz: 20, txPowerDbm: 27, noiseFloorDbm: -92, maxRateMbps: 344, coChannelExternal: 2, strongNeighbors: 0, strongestDbm: -71, clientsCount: n("iot") },
  ];
}

export function telemetry(q: URLSearchParams): Record<string, unknown> {
  const ts = Date.now();
  const n = q.get("history") === "1" ? 1200 : 60;
  const here = devices.filter((d) => online(d, ts));
  const now = wan(ts);
  const share = proxyShare(ts);
  const mbps = (bytes: number): number => round((bytes * 8) / 1e6, 2);
  const cpu = 8 + 6 * noise(1, ts / 4000) + mbps(now.down) / 60;
  const sum = (list: Device[], dir: "up" | "down"): number => list.reduce((a, d) => a + rate(d, dir, ts), 0);
  // An access point is one cable: what its devices download leaves the gateway on that port.
  const behind = (port: number): Device[] => here.filter((d) => d.port === port || (!d.port && APS[apOf(d, ts) - 1]?.port === port));
  const passed = DAY_BYTES + ((ts - T0) / 1000) * 16e6;

  const out: Record<string, unknown> = {
    mode: "live", timestamp: ts,
    activeApps: { ts, apps: CATEGORIES.slice(0, 6).map(([id, label, color, conns]) => ({ id, label, color, conns: Math.round(conns * (0.8 + 0.4 * noise(seedOf(id), ts / 5000))) })) },
    traffic24h: { total: Math.round(passed), proxy: Math.round(passed * 0.44) },
    wanRates: series(n, 2350, ts, wan),
    wanHours: Array.from({ length: 24 }, (_, i) => ({ hour: Math.floor(ts / HOUR) - 23 + i, samples: 240, online: 240, maxLatency: round(5 + 6 * rnd(8, i)) })),
    apNodes: APS.map((ap, i) => ({
      id: ap.id, name: ap.name, model: "Wi-Fi 7 AP", location: ap.location, ip: ap.ip, mac: devices[i].mac,
      backhaul: `ETH${ap.port} 2.5G`, backhaulSpeedMbps: 2500, channel5g: `CH ${ap.ch5} / 160 MHz`, channel24g: `CH ${ap.ch24} / 20 MHz`,
      clients5g: count(here, ts, i + 1, "5g"), clients24g: count(here, ts, i + 1, "2.4g"), clientsIot: count(here, ts, i + 1, "iot"), clientsWired: 0, online: true,
    })),
    system: {
      host: "HomeLab Demo", osVersion: "OpenWrt 25.12.7", kernelVersion: "6.12.122",
      cpuPct: round(cpu), cpuCores: [0, 1, 2, 3].map((i) => round(cpu * (0.7 + 0.6 * noise(20 + i, ts / 3000)))),
      memUsedGb: round(4.1 + 0.3 * noise(2, ts / 60000), 2), memTotalGb: 15.4, uptimeSec: 3634512 + sec(ts - T0), tempC: Math.round(40 + 5 * noise(3, ts / 20000)),
      cpuPowerW: round(4.2 + 2.4 * noise(4, ts / 4000)), load1: round(0.3 + 0.3 * noise(6, ts / 30000), 2), lanIp: "10.0.0.1", wanIp: "203.0.113.24",
      wanAddress: { ipv6Prefix: "2001:db8:20::/60", since: sec(T0) - 9 * 86400, redials: 0, ipv4Changes: 0, prefixChanges: 0 },
      wanIsp: "Example Fiber", wanAsn: "AS64500", wanCarrierId: "other", wanOnline: true,
      wanLatencyMs: round(4.1 + 1.4 * noise(7, ts / 3000)), wanHopMs: round(1.6 + 0.5 * noise(9, ts / 3000)),
      conntrackCount: Math.round(1840 + 300 * noise(10, ts / 4000)), fanRpm: fanState(ts).rpm, fan: fanState(ts),
      hardwareIo: {
        usb2Slots: [{ portLabel: "USB 2.0 #1", state: "empty" }, { portLabel: "USB 2.0 #2", state: "empty" }],
        usb3Slots: [{ portLabel: "USB 3.0 #1", state: "connected" }, { portLabel: "USB 3.0 #2", state: "empty" }],
        usbDevices: [{ bus: 2, devPath: "1", portLabel: "USB 3.0 #1", name: "Portable SSD", vendorId: "0000", productId: "0001", speedMbps: 5000, maxPowerMa: 504, deviceClass: "storage", blockDevice: "sdb", readMBs: round(40 * noise(11, ts / 5000)), writeMBs: round(22 * noise(12, ts / 5000)) }],
        hdmi: "disconnected", dp: "disconnected", console: "ttyS0", consoleActive: false, diskActiveMBs: round(4 + 18 * noise(13, ts / 4000)),
        lanPorts: Object.fromEntries(here.map((d) => [d.mac.toLowerCase(), `ETH${d.port ?? APS[apOf(d, ts) - 1].port}`])),
      },
    },
    ports: Array.from({ length: 6 }, (_, i) => ({
      id: `eth${i}`, status: i === 4 ? "up-1g" : "up-2.5g", speedMbps: i === 4 ? 1000 : 2500, duplex: "Full", crcErrors: 0, ratesValid: true,
      rxMbps: i ? round(sum(behind(i), "up"), 3) : mbps(now.down), txMbps: i ? round(sum(behind(i), "down"), 3) : mbps(now.up),
    })),
    clients: here.map((d) => ({
      mac: d.mac, ip: d.ip, hostname: d.host, alias: d.name, model: d.model, fixedIp: d.fixed, online: true, iface: "br-lan", band: d.band,
      ssid: ssidOf(d), uplinkNode: uplinkOf(d, ts), signalDbm: d.dbm && Math.round(d.dbm - 2 + 4 * noise(d.seed, ts / 6000)), snr: d.dbm && d.dbm + 95, linkSpeedMbps: d.speed ?? d.link,
      rxMbps: round(rate(d, "down", ts), 4), txMbps: round(rate(d, "up", ts), 4),
      totalRxGb: round(d.down * 1.3 + 2 * hash(d.mac), 2), totalTxGb: round(d.up * 1.2 + hash(d.mac + "t"), 2),
      uptimeSec: Math.round(d.leaves ? 900 + 3000 * hash(d.mac) : 9000 + 4e5 * hash(d.mac)), conns: Math.round(1 + d.down / 2 + 9 * noise(d.seed ^ 5, ts / 8000)),
      historyRx: Array.from({ length: 60 }, (_, i) => round(rate(d, "down", ts - (60 - i) * 2000), 3)),
      historyTx: Array.from({ length: 60 }, (_, i) => round(rate(d, "up", ts - (60 - i) * 2000), 3)),
    })),
    disks: [
      { id: "nvme-docker", name: t("NVMe 应用盘", "NVMe apps"), model: "NVMe SSD 1TB", mount: "/mnt/nvme", device: "/dev/nvme0n1p4", filesystem: "ext4", role: t("Docker / 应用", "Docker / apps"), usedGb: 318.4, totalGb: 931.5, tempC: 41, readMBs: round(16 * noise(14, ts / 4000)), writeMBs: round(9 * noise(15, ts / 4000)), state: "active" },
      { id: "sata-data", name: t("数据盘", "Data disk"), model: "SATA SSD 4TB", mount: "/mnt/sata", device: "/dev/sda1", filesystem: "ext4", role: t("影音 / 照片 / 备份", "Media / photos / backups"), usedGb: 2316, totalGb: 3725, tempC: 36, readMBs: round(90 * noise(16, ts / 6000)), writeMBs: round(26 * noise(17, ts / 6000)), state: "active" },
    ],
    docker: containers.map((c, i) => ({
      id: c.id, name: c.name, image: c.image, stack: "homelab", status: c.running ? "running" : "exited", uptime: uptime(c, ts), ports: c.ports,
      network: i % 2 ? "bridge" : "host", volumes: [`/mnt/nvme/apps/${c.name}:/config:rw`],
      cpuPct: c.running ? round(c.cpu * (0.5 + noise(seedOf(c.name), ts / 3000))) : 0, memMb: c.running ? Math.round(c.mem * (0.97 + 0.05 * noise(seedOf(c.name) ^ 1, ts / 20000))) : 0, memLimitMb: c.limit,
    })),
    services: [["dnsmasq", "Dnsmasq DNS / DHCP"], ["nikki", "代理内核"], ["sqm", "SQM CAKE 防膨胀"], ["dockerd", "Docker 引擎"], ["tailscale", "Tailscale 外网救援"], ["dropbear", "Dropbear SSH"]].map(([id, name]) => ({ id, name, running: true, enabled: true })),
    sqm: { enabled: true, iface: "pppoe-wan", downKbps: 950000, upKbps: 95000, qdisc: "cake" },
    tailscale: { online: true, ip: "100.64.0.1", version: "1.106.4", directPeers: 4, relayPeers: 0 },
  };
  const mihomo: Record<string, unknown> = {
    selections: Object.fromEntries(Object.values(proxies).filter((p) => p.now).map((p) => [p.name, p.now])),
    memorySource: "rss", online: true, version: "v1.19.35", mode: state.mode, memoryMb: Math.round(112 + 12 * noise(18, ts / 20000)), connections: Math.round(210 + 50 * noise(19, ts / 6000)),
    proxyTrafficGb: round((passed * 0.44) / 1e9), directTrafficGb: round((passed * 0.56) / 1e9),
    proxyRateMbps: mbps(now.down * share), directRateMbps: mbps(now.down * (1 - share)),
    rates: series(n, 2350, ts, wan),
    proxyRates: series(n, 2350, ts, (at) => ({ up: Math.round(wan(at).up * proxyShare(at)), down: Math.round(wan(at).down * proxyShare(at)) })),
  };
  if (q.get("compact") === "1") out.compact = true;
  else Object.assign(mihomo, {
    proxies, flows: flows(ts),
    domainStats: DOMAINS.map(([domain, group, , set], i) => {
      const egress = egressOf(group);
      return { domain, rule: set === "cn" ? "GeoIP" : "RuleSet", egress, isProxy: egress !== "DIRECT", downGb: round(8 * rnd(30, i), 2), upGb: round(0.6 * rnd(31, i), 3), connections: 1 + Math.round(9 * rnd(32, i)) };
    }),
    ruleProviders: [["reject", 152184], ["streaming", 1842], ["apple", 1104], ["microsoft", 684], ["dev", 926], ["gaming", 412], ["geoip-cn", 8420]].map(([name, ruleCount]) => ({ name, behavior: "Domain", ruleCount, updatedAt: `${dateOf(ts)} 04:00` })),
  });
  out.mihomo = mihomo;
  return out;
}
