import { tr } from "../i18n/index.ts";
import { DeviceIcon } from "./DeviceIcon";
import { useEffect, useId, useMemo, useState } from "react";
import { HardwareGlyph } from "./HardwareGlyph";
import {
  IconCube as Box,
  IconClock as Clock3,
  IconCpu as Cpu,
  IconLayers as Layers,
  IconRotateCcw as RotateCcw,
  IconZap as Zap,
} from "./v5/KubaiIcons";
import type { ChassisSpec, EthernetPort, HardwareIOTelemetry, NetworkSnapshot } from "../types/network";
import { FanControlCard } from "./FanControlCard";
import { N150Chassis, frontKeysOf, rearKeysOf, type Perspective } from "./N150Chassis";
import { SpecPortIcon } from "./ChassisSpec";
import {
  ExplodedInspector,
  N150ExplodedView,
  findPrimaryDrives,
  type ExplodedLayer,
} from "./N150ExplodedView";
import "./n150.css";

type TwinView = Perspective | "exploded";
const speed = (v?: number) => (!v ? "—" : v >= 1000 ? `${v / 1000}G` : `${v}M`);
const usbSpeed = (v?: number) => (!v ? "—" : v >= 1000 ? `${v / 1000} Gbps` : `${v} Mbps`);
const rate = (v: number) => (v === 0 ? "0" : v < 0.01 ? "<0.01" : Number(v.toFixed(v < 10 ? 2 : 1)).toString());
const shortRate = (v: number) => v >= 100 ? Math.round(v) : rate(v);
const display = (v?: string) => (v === "connected" ? tr("已连接") : v === "disconnected" ? tr("未连接") : "—");
const isUp = (p?: EthernetPort) => p?.status.startsWith("up");
type Frame = { at: number; ports: EthernetPort[] };
function Rates({ port: p }: { port?: EthernetPort }) {
  if (!p || !isUp(p) || !p.ratesValid || p.rxMbps == null || p.txMbps == null) return <span>—</span>;
  return (
    <>
      <span className="bk-tx">↑{rate(p.txMbps)}</span>
      <span className="bk-rx">↓{rate(p.rxMbps)}</span>
    </>
  );
}

function PortSocket() {
  return (
    <svg className="bk-socket" viewBox="0 0 48 34" fill="none" aria-hidden="true">
      <rect x="1" y="1" width="46" height="32" rx="4" stroke="currentColor" strokeWidth="1.5" fill="var(--port-bezel)" />
      <path d="M6 6H42V19H37V23H31V28H17V23H11V19H6Z" fill="var(--port-well)" />
      <path d="M10 7v6m4-6v6m4-6v6m4-6v6m4-6v6m4-6v6m4-6v6m4-6v6" stroke="var(--port-pin)" strokeWidth="2" />
      <rect x="5" y="25" width="8" height="4" rx="1" fill="var(--port-led)" />
      <rect x="35" y="25" width="8" height="4" rx="1" fill="var(--port-led)" />
    </svg>
  );
}

/** Load tier of a port against its negotiated speed; undefined without a real measurement. */
export function portLoad(p?: EthernetPort): "idle" | "active" | "busy" | "hot" | undefined {
  if (!isUp(p) || !p?.ratesValid || !p.speedMbps) return undefined;
  const peak = Math.max(p.rxMbps ?? 0, p.txMbps ?? 0);
  const share = peak / p.speedMbps;
  return share >= 0.85 ? "hot" : share >= 0.5 ? "busy" : peak >= 0.1 ? "active" : "idle";
}

function RearPorts({ ports, active, select, downstream, spec }: {
  ports: EthernetPort[];
  active: string;
  select: (id: string) => void;
  downstream?: Record<string, NetworkSnapshot["clients"]>;
  spec?: ChassisSpec;
}) {
  return (
    <div className="bk-ports" role="group" aria-label={tr("以太网端口")}>
      {rearKeysOf(spec).slice(1).map(id => {
        const port = ports.find(p => p.id === id);
        const up = isUp(port);
        const link = up ? speed(port?.speedMbps) : port ? tr("未连接") : "—";
        const measured = up && port?.ratesValid && port.rxMbps != null && port.txMbps != null;
        const devices = (up && downstream?.[id]) || [];
        return (
          <button type="button" key={id} data-load={portLoad(port)} data-speed={port?.speedMbps} data-link={up ? "up" : port ? "down" : "unknown"}
            aria-pressed={id === active} onClick={() => select(id)}>
            <strong>{id}</strong>
            <PortSocket />
            <span className="bk-negotiated">{link}</span>
            {measured ? (
              <span className="bk-wide bk-port-live" title={`↑ ${rate(port.txMbps!)} / ↓ ${rate(port.rxMbps!)} Mbps`}>
                <span className="bk-tx"><span aria-hidden="true">↑</span><span className="sr-only">{tr("上传 Mbps")}{" "}</span>{shortRate(port.txMbps!)}</span>
                <span className="bk-rx"><span aria-hidden="true">↓</span><span className="sr-only">{tr("下载 Mbps")}{" "}</span>{shortRate(port.rxMbps!)}</span>
              </span>
            ) : <span className="bk-wide bk-missing">{up ? "—" : null}</span>}
            {downstream && (
              <span className="bk-downstream" title={devices.map((c) => c.alias || c.name).join(" / ") || undefined}>
                {devices[0] && <HardwareGlyph kind={devices[0].kind} size="xs" />}
                {devices.length > 1 && <span>+{devices.length - 1}</span>}
              </span>
            )}
          </button>
        );
      })}
    </div>
  );
}

export function PortInspector({
  id,
  port: p,
  frames,
  clients,
}: {
  id: string;
  port?: EthernetPort;
  frames: Frame[];
  clients: NetworkSnapshot["clients"];
}) {
  const [at, setAt] = useState<number>();
  const [drawer, setDrawer] = useState<"none" | "history" | "clients">("none");
  const selected = frames.find((f) => f.at === at);
  const history = (selected ?? frames.at(-1))?.ports.find((port) => port.id === id);
  const duplex = p?.duplex === "Full" ? tr("全双工") : p?.duplex === "Half" ? tr("半双工") : "";
  const link = isUp(p) ? [speed(p?.speedMbps), duplex].filter(Boolean).join(" / ") : tr("链路断开");
  const hasClients = clients.length > 0 && isUp(p);
  return (
    <div className="bk-inspector bk-port-info">
      <div className="bk-port-bar">
        <strong>{p?.label ?? id}</strong>
        {p && (
          <>
            <span className="bk-wide">{id === "ETH0" ? tr("PPPoE 上联") : p.vlanLabel}</span>
            <span className="bk-wide" title={isUp(p) ? [p.speedMbps + " Mbps", p.duplex].filter(Boolean).join(" / ") : undefined}>{link}</span>
            <span className="bk-wide">CRC {p.crcErrors}</span>
          </>
        )}
        <span className="bk-port-actions">
          {hasClients && (
            <button
              type="button"
              className="bk-port-toggle"
              aria-expanded={drawer === "clients"}
              onClick={() => setDrawer((d) => (d === "clients" ? "none" : "clients"))}
            >
              {tr("终端 ({0})", clients.length)}
            </button>
          )}
          <button
            type="button"
            className="bk-port-toggle"
            aria-expanded={drawer === "history"}
            onClick={() => {
              setDrawer((d) => {
                const next = d === "history" ? "none" : "history";
                if (next !== "history") setAt(undefined);
                return next;
              });
            }}
          >
            <Clock3 size={13} />
            {tr("端口时光机")}
          </button>
        </span>
      </div>
      {p && (
        <div className="bk-compact bk-port-stats">
          <span>{p.id === "ETH0" ? tr("PPPoE 上联") : p.vlanLabel}</span>
          <span>{link}</span>
          <span>CRC {p.crcErrors}</span>
          {isUp(p) && <span className="bk-port-rates"><Rates port={p} />{p.ratesValid && <span>Mbps</span>}</span>}
        </div>
      )}
      <div className="bk-history-body" hidden={drawer !== "history"}>
        {!frames.length ? (
          tr("等待下一次采样")
        ) : (
          <>
            {frames.length > 1 && (
              <input
                type="range"
                aria-label={tr("回看端口采样")}
                min="0"
                max={frames.length - 1}
                value={selected ? frames.indexOf(selected) : frames.length - 1}
                onChange={(e) => setAt(frames[+e.target.value].at)}
              />
            )}
            <div className="bk-detail">
              {new Date((selected ?? frames[frames.length - 1]).at).toLocaleTimeString("zh-CN", { hour12: false })}
              <span>{speed(history?.speedMbps)}</span>
              <Rates port={history} />{isUp(history) && history?.ratesValid && " Mbps"}
              <span>CRC {history?.crcErrors ?? "—"}</span>
            </div>
          </>
        )}
      </div>
      {hasClients && (
        <div className="bk-clients" hidden={drawer !== "clients"}>
          {clients.map((c) => (
            <div key={c.id} className="bk-client-row" title={`${c.alias || c.name} / ${c.ip}`}>
              <DeviceIcon kind={c.kind} size={22} />
              <span className="bk-client-name">{c.alias || c.name}</span>
              <span className="bk-client-ip">{c.ip}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function frontValue(id: string, io?: HardwareIOTelemetry) {
  switch (id) {
    case "HDMI":
      return display(io?.hdmi);
    case "DP":
      return display(io?.dp);
    case "CONSOLE":
      return io?.console === "ttyS0" ? "ttyS0" : "—";
    case "HDD":
      return io?.diskActiveMBs != null ? rate(io.diskActiveMBs) + " MB/s" : "—";
    case "TF":
      return io?.tfCard?.inserted ? tr("已插卡 {0}G", Math.round(io.tfCard.sizeGb ?? 0)) : tr("未插卡");
    case "Power":
      return io ? tr("运行中") : "—";
    case "AT / ATX2":
      return "AT";
    case "RTC RST1":
      return tr("复位针孔");
    case "SIM-1":
      return "Micro-SIM";
    default: {
      const d = io?.usbDevices.find((d) => d.portLabel === id);
      const slots = io ? [...io.usb2Slots, ...io.usb3Slots] : [];
      const index = id.startsWith("USB") ? Number(id.match(/(\d+)/)?.[1] ?? "0") - 1 : -1;
      const slot = slots.find((s) => s.portLabel === id) ?? (index >= 0 ? slots[index] : undefined);
      return d ? usbSpeed(d.speedMbps) : slot?.state === "empty" ? tr("空闲") : "—";
    }
  }
}
// Crop the panel's actual SVG groups. Only the selection changes on press.
const frontLabels: Record<string,string> = {
  "AT / ATX2": tr("拨码"), "RTC RST1": "RTC", "SIM-1": "SIM", "CONSOLE": tr("串口"),
  Power: tr("电源"), HDD: tr("硬盘灯"), TF: tr("TF 卡槽"),
};
function frontBounds(id: string) {
  if (id.startsWith("USB")) return "-41 -18 82 36";
  if (id === "HDMI" || id === "DP") return "-47 -18 94 36";
  if (id === "CONSOLE") return "-46 -32 92 64";
  if (id === "HDD") return "-20 -16 40 32";
  if (id === "SIM-1") return "-33 -12 66 24";
  if (id === "AT / ATX2" || id === "RTC RST1") return "-20 -12 40 24";
  return "-23 -22 46 44";
}

/** Built-in micro-SD slot, drawn for the legend: landscape card with the write-protect notch. */
function TFLegendIcon() {
  return (
    <svg className="bk-io" viewBox="0 0 539 396" aria-hidden="true" fill="none"
      stroke="var(--u5-ink-3)" strokeWidth="16" strokeLinejoin="round" strokeLinecap="round">
      <path d="M44 14H495Q525 14 525 44V352Q525 382 495 382H352Q340 382 334 372L330 364Q326 358 316 358H296Q286 358 282 364L278 372Q272 382 260 382H242Q228 382 222 372L208 350Q202 340 188 340H44Q14 340 14 312V44Q14 14 44 14Z" />
      <path d="M52 70h74M52 110h74M52 150h74M52 190h74" />
    </svg>
  );
}

export function FrontPorts({active,select,io,artPrefix,spec,ports=[]}: {
  active: string; select: (id: string) => void; io?: HardwareIOTelemetry; artPrefix: string;
  spec?: ChassisSpec; ports?: EthernetPort[];
}) {
  const keys = frontKeysOf(spec);
  const legendButton = (id: string) => {
    const i = keys.indexOf(id);
    const label = frontLabels[id] ?? (spec ? id : id.replace(/^USB (\d)\.0 #/, "USB$1-"));
    const value = frontValue(id, io);
    const configured = spec?.front.find(p => p.id === id);
    return (
      <button key={id} type="button" aria-pressed={id === active}
        aria-label={`${id} / ${value}`} title={`${id} / ${value}`} onClick={() => select(id)}>
        {configured ? (
          <SpecPortIcon p={configured} ports={ports} io={io} online />
        ) : (
          <svg className="bk-io" viewBox={frontBounds(id)} aria-hidden="true" fill="#f4f5f6">
            <use href={`#${artPrefix}-${i}`} />
          </svg>
        )}
        <strong>{label}</strong>
      </button>
    );
  };
  // The panel legend reads in two rows: the four front USB ports, then power, drive
  // light, microphone and the card reader.
  const otherRank: Record<string, number> = { Power: 0, HDD: 1, MIC: 2, CONSOLE: 3 };
  const otherKeys = keys.filter(id => !id.startsWith("USB"))
    .sort((a, b) => (otherRank[a] ?? 9) - (otherRank[b] ?? 9));
  return (
    <div className="bk-front" role="group" aria-label={tr("正面接口")}>
      <div className="bk-front-row">{keys.filter(id => id.startsWith("USB")).map(legendButton)}</div>
      <div className="bk-front-row">
        {otherKeys.map(legendButton)}
        <button type="button" aria-pressed={"TF" === active} aria-label={`TF / ${frontValue("TF", io)}`}
          title={`TF / ${frontValue("TF", io)}`} onClick={() => select("TF")}>
          <TFLegendIcon />
          <strong>{tr("TF 卡槽")}</strong>
        </button>
      </div>
    </div>
  );
}

export function FrontInspector({ id, io }: { id: string; io?: HardwareIOTelemetry }) {
  const info: Record<string, string> = {
    Power: tr("电源"),
    HDD: tr("磁盘总读写"),
    "AT / ATX2": "AT / ATX2",
    "RTC RST1": "RTC RST1",
    "SIM-1": "Micro-SIM",
    HDMI: "HDMI",
    DP: "DisplayPort",
    CONSOLE: tr("RJ45 串口"),
    MIC: tr("麦克风"),
    TF: tr("TF 卡槽"),
  };
  const extra: Record<string, string> = {
    HDD: "",
    "AT / ATX2": tr("照片记录"),
    HDMI: "HDMI-A-1",
    DP: "DP-1",
    CONSOLE: io?.consoleActive == null ? "" : io.consoleActive ? tr("内核控制台") : tr("未用作内核控制台"),
    TF: io?.tfCard?.block ?? "",
  };
  return (
    <div className="bk-inspector">
      <div className="bk-line bk-io-detail">
        <strong>{info[id] ?? id}</strong>
        <span title={id.startsWith("USB") ? tr("按协商速率分组，编号为逻辑顺序") : id === "AT / ATX2" ? tr("AT 来电自动开机，位置无法远程读取") : undefined}>
          {extra[id] ?? (id.startsWith("USB") ? tr("逻辑端口") : "")}
        </span>
        <span>{id === "SIM-1" ? tr("不可检测") : frontValue(id, io)}</span>
      </div>
      {id.startsWith("USB") && (
        <>
          {io?.usbDevices
            .filter((d) => d.portLabel === id)
            .map((d) => (
              <div className="bk-device" key={d.bus + "-" + d.devPath}>
                <strong>{d.name || d.vendorId + ":" + d.productId}</strong>
                <div className="bk-detail">
                  {d.deviceClass} / {d.bus}-{d.devPath} / {d.vendorId}:{d.productId} / {usbSpeed(d.speedMbps)}
                  {d.maxPowerMa != null && <span>{tr("声明上限 {0} mA", d.maxPowerMa)}</span>}
                </div>
                {d.blockDevice && (
                  <div className="bk-detail">
                    {d.blockDevice}
                    <span className="bk-rx">{tr("读 {0}", d.readMBs == null ? "—" : rate(d.readMBs))}</span>
                    <span className="bk-tx">{tr("写 {0}", d.writeMBs == null ? "—" : rate(d.writeMBs))}</span> MB/s
                  </div>
                )}
              </div>
            ))}
        </>
      )}
    </div>
  );
}

export function N150ChassisTwin({ snap, feed }: { snap: NetworkSnapshot; feed: "live" | "offline" | "paused" }) {
  const [{view, manual}, setCamera] = useState<{view: TwinView; manual: boolean}>({view: "rear", manual: false});
  const [rear, setRear] = useState("ETH0");
  const artPrefix = useId().replace(/:/g, "");
  const spec = snap.router.chassis;
  const [front, setFront] = useState("HDD");
  function pickSocket(id: string) {
    const side = rearKeysOf(spec).includes(id) ? "rear" : "front";
    setCamera(current => current.view === side ? current : {view: side, manual: true});
    if (side === "rear") setRear(id);
    else setFront(id);
  }
  const [exploded, setExploded] = useState(true);
  const [layer, setLayer] = useState<ExplodedLayer>("board");
  const [frames, setFrames] = useState<Frame[]>([]);
  const [expired, setExpired] = useState(false);
  const { router, sampledAt } = snap;
  useEffect(() => {
    setExpired(false);
    const timeout = window.setTimeout(() => setExpired(true), 7500);
    return () => window.clearTimeout(timeout);
  }, [sampledAt]);
  const status =
    feed === "paused" ? tr("已暂停") : feed === "offline" || expired ? tr("数据已过期") : !sampledAt ? tr("等待采样") : "";
  const ports = status ? [] : snap.ports;
  const io = status ? undefined : router.hardwareIo;
  const fan = !status && router.fan?.available ? router.fan : undefined;
  const watts = !status && router.cpuPowerW != null ? `${router.cpuPowerW.toFixed(1)} W` : "—";
  useEffect(() => {
    if (status || !snap.ports.length) return;
    setFrames((prev) =>
      prev.at(-1)?.at === sampledAt ? prev : [...prev.slice(-119), { at: sampledAt, ports: snap.ports }],
    );
  }, [sampledAt, snap.ports, status]);
  const active = ports.find((p) => p.id === rear);
  const downstream = useMemo(() => {
    if (!io?.lanPorts) return undefined;
    const out: Record<string, NetworkSnapshot["clients"]> = {};
    for (const c of snap.clients) {
      const port = c.online ? io.lanPorts[c.mac.toLowerCase()] : undefined;
      if (port) (out[port] ??= []).push(c);
    }
    for (const list of Object.values(out)) list.sort((a, b) => (b.rxMbps ?? 0) + (b.txMbps ?? 0) - (a.rxMbps ?? 0) - (a.txMbps ?? 0));
    return out;
  }, [io?.lanPorts, snap.clients]);
  const clients =
    active && io?.lanPorts
      ? snap.clients.filter((c) => c.online && io.lanPorts?.[c.mac.toLowerCase()] === active.id)
      : [];
  const fanState = fan ? (fan.rpm > 0 ? tr("风扇运行中") : fan.mode === "auto" ? tr("智能停转") : tr("风扇停转")) : tr("暂无转速");
  const { nvme, sata } = findPrimaryDrives(snap.storage);
  const upPortCount = ports.filter((p) => isUp(p)).length;
  const layerCards: Array<[ExplodedLayer, string, string]> = [
    ["cooling", tr("顶盖散热"), !status && fan ? `${fan.rpm} RPM` : "—"],
    [
      "board",
      tr("核心主板"),
      !status
        ? `${typeof (fan?.cpuPeciC ?? router.tempC) === "number" ? `${Math.round((fan?.cpuPeciC ?? router.tempC)!)}°C` : "—"} / ${typeof router.memUsedGb === "number" ? `${router.memUsedGb.toFixed(1)}G` : "—"}`
        : "—",
    ],
    [
      "storage",
      tr("双盘存储"),
      !status
        ? `${nvme && typeof nvme.tempC === "number" && nvme.tempC > 0 ? `${Math.round(nvme.tempC)}°C` : "—"} / ${sata?.state === "standby" ? tr("休眠") : sata && typeof sata.tempC === "number" && sata.tempC > 0 ? `${Math.round(sata.tempC)}°C` : "—"}`
        : "—",
    ],
    ["chassis", tr("底壳 I/O"), !status ? tr("{0}/6 网口", upPortCount) : "—"],
  ];
  return (
    <div className="bk-twin">
      <section className="ui-panel bk-model">
        <div className="bk-heading">
          <h3>
            <Cpu size={16} />
            BKHD H31XF-N150
          </h3>
          <span className={status ? "" : "bk-wide"}>{status || "Intel i226-V"}</span>
          {view === "rear" && !status && (
            <button type="button" className="bk-power" aria-label={tr("DC-12V 电源与 CPU 功耗")}
              aria-pressed={rear === "DC-12V"} onClick={() => setRear("DC-12V")}>
              <Zap size={12} />CPU {watts}
            </button>
          )}
          {view !== "exploded" && (view !== "rear" || manual) && (
            <button type="button" className="bk-restore" aria-label={tr("视角回正")} title={tr("视角回正")}
              onClick={() => setCamera({view: "rear", manual: false})}>
              <RotateCcw size={14} />
            </button>
          )}
          <button type="button" className="bk-interior"
            title={view === "exploded" ? tr("返回整机") : tr("查看内部")}
            aria-label={view === "exploded" ? tr("返回整机") : tr("查看内部")}
            onClick={() => setCamera({view: view === "exploded" ? "rear" : "exploded", manual: false})}>
            {view === "exploded" ? <Box size={14} /> : <Layers size={14} />}
            <span>{view === "exploded" ? tr("整机") : tr("内部")}</span>
          </button>
        </div>
        <div className={`bk-stage ${view === "exploded" ? "bk-stage-exploded" : ""}`}>
          {view === "exploded" ? (
            <>
              <button
                type="button"
                className="bk-explode-toggle"
                aria-pressed={exploded}
                onClick={() => setExploded((v) => !v)}
              >
                <Layers size={13} />
                {exploded ? tr("合拢整机") : tr("展开爆炸层")}
              </button>
              <N150ExplodedView
                router={router}
                storage={status ? [] : snap.storage}
                ports={ports}
                fan={fan}
                io={io}
                online={!status}
                exploded={exploded}
                selected={layer}
                onSelect={setLayer}
              />
            </>
          ) : (
            <N150Chassis
              view={view}
              rpm={fan?.rpm}
              online={!status}
              ports={ports}
              io={io}
              manual={manual}
              onCamera={(view, manual) => setCamera({view, manual})}
              artPrefix={artPrefix}
              chassis={spec}
              select={pickSocket}
            />
          )}
        </div>
        {view === "rear" ? (
          <>
            <RearPorts ports={ports} active={rear} select={setRear} downstream={downstream} spec={spec} />
            {rear === "DC-12V" ? (
              <div className="bk-inspector">
                <div className="bk-line">
                  <strong>DC-12V</strong>
                  <span>CPU {watts}</span>
                </div>
              </div>
            ) : active || frames.length ? (
              <PortInspector key={rear} id={rear} port={active} frames={frames} clients={clients} />
            ) : (
              <div className="bk-inspector">{status || tr("暂无端口数据")}</div>
            )}
          </>
        ) : view === "front" ? (
          <>
            <FrontPorts active={front} select={setFront} io={io} artPrefix={artPrefix} spec={spec} ports={ports} />
            <FrontInspector id={front} io={io} />
          </>
        ) : view === "top" ? (
          <div className="bk-inspector">
            <div className="bk-line">
              <strong>
                {fanState}
                {fan && ` (${fan.rpm} RPM)`}
              </strong>
              <span>{fan && `CPU PECI ${fan.cpuPeciC}°C`}</span>
            </div>
            {fan && (
              <div className="bk-detail">
                {fan.mode === "auto" ? (
                  <>
                    {tr("停转 {0}°C / 启转 {1}°C / 满速 {2}°C", fan.autoStopC, fan.autoStartC, fan.autoFullC)}
                  </>
                ) : (
                  `PWM ${fan.dutyPct}%`
                )}
              </div>
            )}
          </div>
        ) : (
          <>
            <div className="bk-layers" role="group" aria-label={tr("内部硬件层级")}>
              {layerCards.map(([id, label, value]) => (
                <button key={id} type="button" aria-pressed={layer === id} onClick={() => setLayer(id)}>
                  <strong>{label}</strong>
                  <span>{value}</span>
                </button>
              ))}
            </div>
            <ExplodedInspector
              layer={layer}
              router={router}
              storage={status ? [] : snap.storage}
              ports={ports}
              fan={fan}
              io={io}
              online={!status}
              status={status}
            />
          </>
        )}
      </section>
      <FanControlCard fan={fan} status={status} />
    </div>
  );
}
