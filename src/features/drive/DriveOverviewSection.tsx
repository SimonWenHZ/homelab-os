import { tr } from "../../i18n/index.ts";
import type { StorageDrive } from "../../types/network";
import { fmtBytes, fmtDiskRate, fmtGb, isValidNum } from "../../lib/format";
export { fmtDiskRate };
import { IconFolderOpen as FolderOpen } from "../../components/v5/KubaiIcons";
import { DriveActivityLeds } from "../../components/v5/UniFiPrimitives";
import { driveHealthPct, type SmartHealthMap } from "./useDriveSmart";

export interface HdIdleSummary {
  available?: boolean;
  enabled?: boolean;
  idleMinutes?: number;
  disk?: string;
}

/** Physical shape of a drive: operator-written form factor first, then the bus it really uses. */
export function driveFormFactor(d: StorageDrive): string {
  const written = (d.formFactor || "").trim();
  if (written) return written;
  const iface = (d.interface || "").toLowerCase();
  if (iface.includes("nvme")) return "M.2 NVMe";
  if (iface.includes("usb")) return "USB";
  if (iface.includes("sata")) return "SATA SSD";
  return d.interface || "—";
}

/** Only an M.2 module is drawn as a stick; everything else is drawn as a 2.5" drive. */
export function isM2Drive(d: StorageDrive): boolean {
  const written = (d.formFactor || "").toLowerCase();
  if (written) return written.includes("m.2");
  return (d.interface || "").toLowerCase().includes("nvme");
}

export function driveSlotLabel(d: StorageDrive, idx: number): string {
  return tr("槽位 {0} / {1}", idx + 1, driveFormFactor(d));
}

export function isSystemOverlayDrive(d: StorageDrive): boolean {
  const hay = `${d.id} ${d.name} ${d.mountPoint}`.toLowerCase();
  return hay.includes("overlay") || hay.includes("系统") || d.mountPoint === "/" || d.mountPoint === "/overlay";
}

/** Root id a drive is browsed by. Only these two keys exist in site.json driveRoots. */
export function getDriveRootKey(d: StorageDrive): string {
  const isSata = d.interface.toLowerCase().includes("sata") || d.mountPoint.includes("sata");
  return isSata ? "sata" : "nvme";
}

export function fmtDiskPeak(mbs: number | undefined | null): string {
  if (!isValidNum(mbs) || mbs < 0.0005) return "";
  return `${fmtBytes(mbs * 1024 * 1024)}/s`;
}

function shortenDriveModel(model?: string): string {
  if (!model) return "";
  const compact = model
    .replace(/\b(?:Solid State Drive|SSD|NVMe|M\.2|PCIe|2\.5(?:"|in)?)\b/gi, "")
    .replace(/\s+/g, " ")
    .trim();
  return compact || model.trim();
}

export function DriveIoSparkline({
  readSeries,
  writeSeries,
  standby,
}: {
  readSeries: Array<number | undefined>;
  writeSeries: Array<number | undefined>;
  standby: boolean;
}) {
  const W = 402;
  const H = 30;
  const mid = 15;
  const pitch = 3;
  const slots = Math.floor((W + 1) / pitch);
  const rPts: Array<number | undefined> =
    readSeries.length >= 2
      ? readSeries
      : [undefined, readSeries.length === 1 && isValidNum(readSeries[0]) ? readSeries[0] : undefined];
  const wPts: Array<number | undefined> =
    writeSeries.length >= 2
      ? writeSeries
      : [undefined, writeSeries.length === 1 && isValidNum(writeSeries[0]) ? writeSeries[0] : undefined];
  let peakVal = 0;
  for (const v of rPts) if (isValidNum(v) && v > peakVal) peakVal = v;
  for (const v of wPts) if (isValidNum(v) && v > peakVal) peakVal = v;
  const scaleMax = Math.max(0.05, peakVal);

  const sample = (arr: Array<number | undefined>, i: number): number | undefined => {
    const pos = (i / Math.max(1, slots - 1)) * (arr.length - 1);
    const lo = Math.floor(pos);
    const hi = Math.min(arr.length - 1, lo + 1);
    const t = pos - lo;
    const a = arr[lo];
    const b = arr[hi];
    const aOk = isValidNum(a);
    const bOk = isValidNum(b);
    if (!aOk && !bOk) return undefined;
    if (!aOk) return t >= 0.5 ? b : undefined;
    if (!bOk) return t <= 0.5 ? a : undefined;
    return a * (1 - t) + b * t;
  };

  const rBars = !standby
    ? Array.from({ length: slots }, (_, i) => {
        const v = sample(rPts, i);
        if (v === undefined || v < 0.0005) return "";
        const h = Math.max(2, Math.sqrt(Math.min(1, v / scaleMax)) * (mid - 2.5));
        return `M${i * pitch + 1} ${mid - 1}v${(-h).toFixed(1)}`;
      }).join("")
    : "";

  const wBars = !standby
    ? Array.from({ length: slots }, (_, i) => {
        const v = sample(wPts, i);
        if (v === undefined || v < 0.0005) return "";
        const h = Math.max(2, Math.sqrt(Math.min(1, v / scaleMax)) * (mid - 2.5));
        return `M${i * pitch + 1} ${mid + 1}v${h.toFixed(1)}`;
      }).join("")
    : "";

  return (
    <div className="flex flex-col">
      <svg
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        className="block h-[30px] w-full overflow-visible"
        aria-hidden="true"
      >
        <line x1={0} y1={mid} x2={W} y2={mid} stroke="var(--u5-border)" strokeWidth={1} vectorEffect="non-scaling-stroke" />
        {standby ? (
          <line
            x1={0}
            y1={mid}
            x2={W}
            y2={mid}
            stroke="var(--u5-ink-3)"
            strokeOpacity={0.45}
            strokeWidth={1.6}
            vectorEffect="non-scaling-stroke"
          />
        ) : (
          <>
            {rBars && (
              <path
                d={rBars}
                stroke="var(--u5-ok)"
                strokeWidth={2}
                strokeLinecap="butt"
                shapeRendering="crispEdges"
                vectorEffect="non-scaling-stroke"
              />
            )}
            {wBars && (
              <path
                d={wBars}
                stroke="var(--u5-blue)"
                strokeWidth={2}
                strokeLinecap="butt"
                shapeRendering="crispEdges"
                vectorEffect="non-scaling-stroke"
              />
            )}
          </>
        )}
      </svg>
      <div className="u5-mono mt-0.5 flex items-center justify-between text-[length:var(--u5-fs-xs)] leading-none text-[var(--u5-ink-3)]">
        <span>{tr("早期")}</span>
        <span>{standby ? tr("休眠") : peakVal >= 0.0005 ? tr("峰值 {0}", fmtDiskPeak(peakVal)) : tr("近期")}</span>
        <span>{tr("现在")}</span>
      </div>
    </div>
  );
}

export function NvmeM2CadWireframe() {
  const shortPins = [5.2, 7.6, 10.0, 12.4, 14.2];
  const longPins = Array.from({ length: 14 }, (_, i) => +(21.8 + i * 3.0).toFixed(1));
  return (
    <svg viewBox="0 0 242 68" className="h-full w-full text-[var(--u5-ink-2)]" fill="none" aria-hidden="true">
      <g transform="translate(1,1)">
        <path
          d="M12 1 H237 C238.7 1 240 2.3 240 4 V27.7 A5.3 5.3 0 0 0 240 38.3 V62 C240 63.7 238.7 65 237 65 H12 V63 H2 C0.9 63 0 62.1 0 61 V20.4 C0 19.6 0.6 19.2 1.4 19.2 H12 V15.6 H1.4 C0.6 15.6 0 15.1 0 14.3 V4.2 C0 3.3 0.8 2.8 1.8 2.8 H12 V1 Z"
          stroke="currentColor"
          strokeOpacity={0.55}
          strokeWidth={1.45}
          fill="currentColor"
          fillOpacity={0.035}
        />
        <line x1={12} y1={3} x2={12} y2={63} stroke="currentColor" strokeOpacity={0.32} strokeWidth={1} strokeDasharray="2 2" />
        {shortPins.map((y) => (
          <line key={`s-${y}`} x1={1.8} y1={y} x2={10.2} y2={y} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.15} />
        ))}
        {longPins.map((y) => (
          <line key={`l-${y}`} x1={1.8} y1={y} x2={10.2} y2={y} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.15} />
        ))}
        <rect x={20} y={10} width={12} height={14} rx={1.5} stroke="currentColor" strokeOpacity={0.34} strokeWidth={1.1} />
        <rect x={20} y={42} width={12} height={14} rx={1.5} stroke="currentColor" strokeOpacity={0.34} strokeWidth={1.1} />
        <rect x={42} y={15} width={36} height={36} rx={2.5} stroke="currentColor" strokeOpacity={0.46} strokeWidth={1.25} />
        <rect x={47} y={20} width={26} height={26} rx={1.5} stroke="currentColor" strokeOpacity={0.3} strokeWidth={1} />
        <circle cx={46} cy={19} r={1.4} fill="currentColor" fillOpacity={0.52} />
        <rect x={88} y={18} width={24} height={30} rx={2} stroke="currentColor" strokeOpacity={0.34} strokeWidth={1.1} />
        <rect x={122} y={8} width={46} height={50} rx={2.5} stroke="currentColor" strokeOpacity={0.46} strokeWidth={1.25} />
        <rect x={176} y={8} width={46} height={50} rx={2.5} stroke="currentColor" strokeOpacity={0.46} strokeWidth={1.25} />
        <path d="M78 24 H88 M78 33 H88 M78 42 H88 M112 27 H122 M112 39 H122 M168 33 H176" stroke="currentColor" strokeOpacity={0.3} strokeWidth={1} />
        <path d="M240 24.5 A8.5 8.5 0 0 0 240 41.5" stroke="currentColor" strokeOpacity={0.48} strokeWidth={1.2} strokeDasharray="2 1.8" />
      </g>
    </svg>
  );
}

export function Sata25HddCadWireframe({ awake }: { awake: boolean }) {
  return (
    <svg viewBox="0 0 202 142" className="h-full w-full text-[var(--u5-ink-2)]" fill="none" aria-hidden="true">
      <g transform="translate(1,1)">
        <rect
          x={1}
          y={1}
          width={198}
          height={138}
          rx={9}
          stroke="currentColor"
          strokeOpacity={0.55}
          strokeWidth={1.55}
          fill="currentColor"
          fillOpacity={0.035}
        />
        <rect x={7} y={7} width={182} height={126} rx={5.5} stroke="currentColor" strokeOpacity={0.32} strokeWidth={1.05} />
        <circle cx={72} cy={70} r={56} stroke="currentColor" strokeOpacity={0.48} strokeWidth={1.35} />
        <circle cx={72} cy={70} r={44} stroke="currentColor" strokeOpacity={0.32} strokeWidth={1} strokeDasharray={awake ? "10 6" : "3 4"} />
        <circle cx={72} cy={70} r={31} stroke="currentColor" strokeOpacity={0.28} strokeWidth={0.95} />
        <circle cx={72} cy={70} r={16} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.25} />
        <circle cx={72} cy={70} r={6} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.15} />
        <circle cx={72} cy={59} r={1.5} fill="currentColor" fillOpacity={0.48} />
        <circle cx={81.5} cy={64.5} r={1.5} fill="currentColor" fillOpacity={0.48} />
        <circle cx={81.5} cy={75.5} r={1.5} fill="currentColor" fillOpacity={0.48} />
        <circle cx={72} cy={81} r={1.5} fill="currentColor" fillOpacity={0.48} />
        <circle cx={62.5} cy={75.5} r={1.5} fill="currentColor" fillOpacity={0.48} />
        <circle cx={62.5} cy={64.5} r={1.5} fill="currentColor" fillOpacity={0.48} />
        <path d="M148 96 C156 106 168 112 178 108 C182 95 180 80 172 72 L159 82 Z" stroke="currentColor" strokeOpacity={0.34} strokeWidth={1.15} />
        <circle cx={150} cy={86} r={10.5} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.3} />
        <circle cx={150} cy={86} r={4} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.1} />
        <path d="M142 80 L98 54 L103 48 L149 76" stroke="currentColor" strokeOpacity={0.52} strokeWidth={1.3} strokeLinejoin="round" />
        <circle cx={100} cy={51} r={2.2} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.1} />
        <circle cx={16} cy={16} r={3.4} stroke="currentColor" strokeOpacity={0.38} strokeWidth={1.1} />
        <circle cx={16} cy={124} r={3.4} stroke="currentColor" strokeOpacity={0.38} strokeWidth={1.1} />
        <circle cx={134} cy={16} r={3.2} stroke="currentColor" strokeOpacity={0.38} strokeWidth={1.1} />
        <circle cx={134} cy={124} r={3.2} stroke="currentColor" strokeOpacity={0.38} strokeWidth={1.1} />
        <circle cx={180} cy={16} r={3.4} stroke="currentColor" strokeOpacity={0.38} strokeWidth={1.1} />
        <circle cx={180} cy={124} r={3.4} stroke="currentColor" strokeOpacity={0.38} strokeWidth={1.1} />
        <rect x={193} y={26} width={5.5} height={28} rx={1} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.25} />
        <rect x={193} y={60} width={5.5} height={48} rx={1} stroke="currentColor" strokeOpacity={0.5} strokeWidth={1.25} />
      </g>
    </svg>
  );
}

export function MobileDriveSelector({
  drives,
  activeRoot,
  onSelect,
  onDoubleOpen,
}: {
  drives: StorageDrive[];
  activeRoot: string;
  onSelect: (root: string) => void;
  onDoubleOpen?: (d: StorageDrive) => void;
}) {
  return (
    <div className="grid grid-cols-2 gap-2.5 md:hidden">
      {drives.map((d) => {
        const pct = d.totalGb > 0 ? Math.min(100, +((d.usedGb / d.totalGb) * 100).toFixed(1)) : 0;
        const isStandby = d.state === "standby";
        const rootKey = getDriveRootKey(d);
        const isSelected = activeRoot === rootKey;
        const isNvme = isM2Drive(d);
        const shortUsed = fmtGb(d.usedGb);
        const shortTotal = fmtGb(d.totalGb);
        const shortModel = shortenDriveModel(d.model) || d.mountPoint || d.interface;
        return (
          <button
            key={d.id}
            type="button"
            onClick={() => onSelect(rootKey)}
            onDoubleClick={onDoubleOpen ? () => onDoubleOpen(d) : undefined}
            aria-pressed={isSelected}
            className={`flex min-w-0 flex-col gap-2 rounded-[var(--u5-r-panel)] border bg-[var(--u5-surface)] p-3 text-left transition ${
              isSelected
                ? "border-[var(--u5-blue)]"
                : "border-[var(--u5-border)]"
            }`}
          >
            <div className="flex h-[24px] items-center justify-between gap-1.5">
              {isNvme ? (
                <div className="h-[16px] w-[58px] shrink-0">
                  <NvmeM2CadWireframe />
                </div>
              ) : (
                <div className="h-[22px] w-[31px] shrink-0">
                  <Sata25HddCadWireframe awake={!isStandby} />
                </div>
              )}
              <div className="flex items-center gap-1.5">
                <span
                  className={`u5-mono text-[length:var(--u5-fs-xs)] font-semibold ${
                    isStandby
                      ? "font-medium text-[var(--u5-ink-3)]"
                      : !isValidNum(d.tempC) || d.tempC <= 0
                        ? "text-[var(--u5-ink-3)]"
                        : d.tempC >= 55
                          ? "text-[var(--u5-warn)]"
                          : "text-[var(--u5-ok)]"
                  }`}
                >
                  {isStandby ? tr("休眠") : isValidNum(d.tempC) && d.tempC > 0 ? `${Math.round(d.tempC)}°C` : "—"}
                </span>
                <DriveActivityLeds readMBs={d.readMBs} writeMBs={d.writeMBs} sleeping={isStandby} />
              </div>
            </div>

            <div className="min-w-0">
              <div className={`truncate text-[length:var(--u5-fs-base)] font-semibold leading-tight ${isSelected ? "text-[var(--u5-blue)]" : "text-[var(--u5-ink)]"}`}>
                {driveFormFactor(d)}
              </div>
              <div className="u5-mono mt-0.5 truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]" title={d.model || d.mountPoint || d.interface}>
                {shortModel}
              </div>
            </div>

            <div className="flex flex-col gap-1">
              <div className="u5-mono flex items-baseline justify-between text-[length:var(--u5-fs-xs)]">
                <span className="truncate font-medium text-[var(--u5-ink)]">
                  {shortUsed} / {shortTotal}
                </span>
                <span className="shrink-0 font-semibold text-[var(--u5-blue)]">{pct}%</span>
              </div>
              <div className="h-[4px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
                <div
                  className={`h-full rounded-full ${pct > 85 ? "bg-[var(--u5-warn)]" : "bg-[var(--u5-blue)]"}`}
                  style={{ width: `${Math.max(3, pct)}%` }}
                />
              </div>
            </div>

            <div className="u5-mono truncate text-[length:var(--u5-fs-xs)] leading-none text-[var(--u5-ink-3)]">
              {isStandby ? (
                <span>{tr("停转待机")}</span>
              ) : (
                <>
                  <span className="text-[var(--u5-ok)]">R {fmtDiskRate(d.readMBs)}</span>{" "}
                  <span className="text-[var(--u5-blue)]">W {fmtDiskRate(d.writeMBs)}</span>
                </>
              )}
            </div>
          </button>
        );
      })}
    </div>
  );
}

export function DesktopDriveBayGrid({
  drives,
  usageRoot,
  diskIoHistory,
  hdIdle,
  smartHealth,
  onSelectUsageRoot,
  onOpenDriveFiles,
}: {
  drives: StorageDrive[];
  usageRoot: string;
  diskIoHistory: Record<string, { r: Array<number | undefined>; w: Array<number | undefined> }>;
  hdIdle: HdIdleSummary | null;
  smartHealth?: SmartHealthMap;
  onSelectUsageRoot: (root: string) => void;
  onOpenDriveFiles: (d: StorageDrive) => void;
}) {
  return (
    <div className="hidden grid-cols-2 gap-4 md:grid">
      {drives.map((d, idx) => {
        const pct = d.totalGb > 0 ? Math.min(100, +((d.usedGb / d.totalGb) * 100).toFixed(1)) : 0;
        const healthPct = driveHealthPct(d, smartHealth);
        const isStandby = d.state === "standby";
        const hist = diskIoHistory[d.id] ?? { r: [], w: [] };
        const rootKey = getDriveRootKey(d);
        const isActiveUsage = usageRoot === rootKey;
        const isNvme = isM2Drive(d);
        const slotLabel = driveSlotLabel(d, idx);
        return (
          <div
            key={d.id}
            onClick={() => onSelectUsageRoot(rootKey)}
            onDoubleClick={() => onOpenDriveFiles(d)}
            title={tr("单击切换空间分析，双击进入文件浏览")}
            className={`flex cursor-pointer select-none flex-col gap-2 rounded-[var(--u5-r-panel)] border bg-[var(--u5-surface)] px-4 py-3 transition ${
              isActiveUsage
                ? "border-[var(--u5-blue)]"
                : "border-[var(--u5-border)] hover:border-[var(--u5-ink-3)]/45"
            }`}
          >
            <div className="flex min-h-[44px] items-center justify-between gap-3">
              <div className="flex min-w-0 flex-1 flex-col gap-1">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                  <span className={`truncate text-[length:var(--u5-fs-base)] font-semibold ${isActiveUsage ? "text-[var(--u5-blue)]" : "text-[var(--u5-ink)]"}`}>
                    {slotLabel}
                  </span>
                  <DriveActivityLeds readMBs={d.readMBs} writeMBs={d.writeMBs} sleeping={isStandby} />
                  <span
                    className={`u5-mono text-[length:var(--u5-fs-sm)] font-semibold ${
                      isStandby
                        ? "font-medium text-[var(--u5-ink-3)]"
                        : !isValidNum(d.tempC) || d.tempC <= 0
                          ? "text-[var(--u5-ink-3)]"
                          : d.tempC >= 55
                            ? "text-[var(--u5-warn)]"
                            : "text-[var(--u5-ok)]"
                    }`}
                  >
                    {isStandby ? tr("休眠中") : isValidNum(d.tempC) && d.tempC > 0 ? `${Math.round(d.tempC)}°C` : "—"}
                  </span>
                </div>
                <div className="u5-mono flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
                  <span className="truncate">{d.model || d.name}</span>
                  <span className="whitespace-nowrap">
                    <span className={isStandby ? "text-[var(--u5-ink-3)]" : "text-[var(--u5-ok)]"}>
                      R {fmtDiskRate(d.readMBs)}
                    </span>{" "}
                    <span className={isStandby ? "text-[var(--u5-ink-3)]" : "text-[var(--u5-blue)]"}>
                      W {fmtDiskRate(d.writeMBs)}
                    </span>
                  </span>
                </div>
              </div>
              <div className="flex shrink-0 items-center justify-end">
                {isNvme ? (
                  <div className="h-[28px] w-[102px]">
                    <NvmeM2CadWireframe />
                  </div>
                ) : (
                  <div className="h-[44px] w-[63px]">
                    <Sata25HddCadWireframe awake={!isStandby} />
                  </div>
                )}
              </div>
            </div>

            <div>
              <div className="mb-1 flex items-baseline justify-between text-[length:var(--u5-fs-sm)]">
                <span className="u5-mono font-medium text-[var(--u5-ink)]">
                  {tr("已用 {0} / {1}", fmtGb(d.usedGb), fmtGb(d.totalGb))}
                </span>
                <span className="u5-mono font-medium text-[var(--u5-blue)]">{pct}%</span>
              </div>
              <div className="h-[4px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
                <div
                  className={`h-full rounded-full ${pct > 85 ? "bg-[var(--u5-warn)]" : "bg-[var(--u5-blue)]"}`}
                  style={{ width: `${Math.max(2, pct)}%` }}
                />
              </div>
            </div>

            <DriveIoSparkline
              readSeries={hist.r.length >= 2 ? hist.r : [undefined, isValidNum(d.readMBs) && d.readMBs >= 0 ? d.readMBs : undefined]}
              writeSeries={hist.w.length >= 2 ? hist.w : [undefined, isValidNum(d.writeMBs) && d.writeMBs >= 0 ? d.writeMBs : undefined]}
              standby={isStandby}
            />

            <div className="flex items-center justify-between gap-2 border-t border-[var(--u5-hairline)] pt-2 text-[length:var(--u5-fs-xs)]">
              <div className="u5-mono flex min-w-0 flex-wrap items-center gap-x-3 gap-y-0.5 text-[var(--u5-ink-3)]">
                <span>{typeof healthPct === "number" ? `SMART ${healthPct}%` : tr("SMART 未读取")}</span>
                {isStandby ? (
                  <span>
                    {tr("空闲停转 {0}", isValidNum(hdIdle?.idleMinutes) && hdIdle.idleMinutes > 0 ? tr("{0} 分钟", hdIdle.idleMinutes) : tr("未配置"))}
                  </span>
                ) : (
                  <span className="truncate">{d.mountPoint || d.interface}</span>
                )}
              </div>
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  onOpenDriveFiles(d);
                }}
                className="inline-flex shrink-0 items-center gap-1 font-medium text-[var(--u5-blue)] hover:underline"
              >
                <FolderOpen size={12} />
                {tr("文件浏览")}
              </button>
            </div>
          </div>
        );
      })}
    </div>
  );
}

export function DesktopDriveSlimSwitcher({
  drives,
  fileRoot,
  onSelectFileRoot,
}: {
  drives: StorageDrive[];
  fileRoot: string;
  onSelectFileRoot: (root: string) => void;
}) {
  return (
    <div className="hidden grid-cols-2 gap-3 md:grid">
      {drives.map((d, idx) => {
        const pct = d.totalGb > 0 ? Math.min(100, +((d.usedGb / d.totalGb) * 100).toFixed(1)) : 0;
        const isStandby = d.state === "standby";
        const rootKey = getDriveRootKey(d);
        const isSelected = fileRoot === rootKey;
        const isNvme = isM2Drive(d);
        return (
          <button
            key={d.id}
            type="button"
            onClick={() => onSelectFileRoot(rootKey)}
            aria-pressed={isSelected}
            className={`flex min-w-0 items-center justify-between gap-4 rounded-[var(--u5-r-panel)] border bg-[var(--u5-surface)] px-4 py-3 text-left transition ${
              isSelected
                ? "border-[var(--u5-blue)]"
                : "border-[var(--u5-border)] hover:border-[var(--u5-ink-3)]/45"
            }`}
          >
            <div className="flex min-w-0 items-center gap-3">
              <div className="flex shrink-0 items-center justify-center">
                {isNvme ? (
                  <div className="h-[18px] w-[66px]">
                    <NvmeM2CadWireframe />
                  </div>
                ) : (
                  <div className="h-[26px] w-[37px]">
                    <Sata25HddCadWireframe awake={!isStandby} />
                  </div>
                )}
              </div>
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <span className={`truncate text-[length:var(--u5-fs-base)] font-semibold ${isSelected ? "text-[var(--u5-blue)]" : "text-[var(--u5-ink)]"}`}>
                    {driveSlotLabel(d, idx)}
                  </span>
                  <DriveActivityLeds readMBs={d.readMBs} writeMBs={d.writeMBs} sleeping={isStandby} />
                  <span
                    className={`u5-mono text-[length:var(--u5-fs-xs)] font-medium ${
                      isStandby || !isValidNum(d.tempC) || d.tempC <= 0 ? "text-[var(--u5-ink-3)]" : "text-[var(--u5-ok)]"
                    }`}
                  >
                    {isStandby ? tr("休眠中") : isValidNum(d.tempC) && d.tempC > 0 ? `${Math.round(d.tempC)}°C` : "—"}
                  </span>
                </div>
                <div className="u5-mono mt-0.5 truncate text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
                  {d.mountPoint || d.model}
                </div>
              </div>
            </div>

            <div className="flex w-[144px] shrink-0 flex-col gap-1">
              <div className="u5-mono flex items-baseline justify-between text-[length:var(--u5-fs-xs)]">
                <span className="font-medium text-[var(--u5-ink)]">
                  {fmtGb(d.usedGb)} / {fmtGb(d.totalGb)}
                </span>
                <span className="font-semibold text-[var(--u5-blue)]">{pct}%</span>
              </div>
              <div className="h-[4px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
                <div
                  className={`h-full rounded-full ${pct > 85 ? "bg-[var(--u5-warn)]" : "bg-[var(--u5-blue)]"}`}
                  style={{ width: `${Math.max(3, pct)}%` }}
                />
              </div>
            </div>
          </button>
        );
      })}
    </div>
  );
}
