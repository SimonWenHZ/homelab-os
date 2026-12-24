import { tr } from "../../i18n/index.ts";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { controlFan } from "../../engine/liveAdapter";
import type { FanCommand, FanTelemetry, NetworkSnapshot, StorageDrive } from "../../types/network";
import { CpuFreqRow } from "../../components/control/CpuFreqRow";
import { CapsuleSeg, OutlineSeg } from "../../components/v5/UniFiPrimitives";

export function PwmFanCurveSvg({ fan, cpuTemp, compact = false }: { fan?: FanTelemetry; cpuTemp?: number; compact?: boolean }) {
  const wrapRef = useRef<HTMLDivElement>(null);
  const [measuredW, setMeasuredW] = useState(compact ? 340 : 640);

  useLayoutEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const sync = () => {
      const w = Math.round(el.getBoundingClientRect().width);
      if (w > 120) setMeasuredW(w);
    };
    sync();
    const ro = new ResizeObserver(sync);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const start = fan?.autoStartC ?? 40;
  const stop = fan?.autoStopC ?? Math.max(25, start - 3);
  const ramp = fan?.autoRampC ?? 45;
  const full = fan?.autoFullC ?? 75;
  const startPct = fan?.autoStartPct ?? 47;
  const usingPeci = typeof fan?.cpuPeciC === "number" && fan.cpuPeciC > 0;
  const cur = usingPeci ? fan.cpuPeciC : typeof cpuTemp === "number" && cpuTemp > 0 ? cpuTemp : undefined;

  const low = 25;
  const high = 80;
  const W = measuredW;
  const H = 126;
  const padL = compact ? 6 : 36;
  const padR = compact ? 6 : 10;
  const padT = 20;
  const padB = 22;
  const plotW = Math.max(80, W - padL - padR);
  const plotH = H - padT - padB;

  const x = (t: number) => padL + Math.max(0, Math.min(1, (t - low) / (high - low))) * plotW;
  const y = (p: number) => padT + plotH - (Math.max(0, Math.min(100, p)) / 100) * plotH;

  const dutyAt = (t: number) => {
    if (fan?.mode === "full") return 100;
    if (fan?.mode === "manual") return fan.dutyPct;
    if (t < start) return 0;
    if (t <= ramp) return startPct;
    if (t >= full) return 100;
    return startPct + ((100 - startPct) * (t - ramp)) / Math.max(1, full - ramp);
  };

  const liveDuty =
    fan && Number.isFinite(fan.rpm)
      ? fan.rpm > 0
        ? Math.max(fan.dutyPct || startPct, 1)
        : 0
      : cur != null
        ? dutyAt(cur)
        : undefined;
  const inHysteresisHold =
    cur != null && fan?.mode === "auto" && typeof fan.rpm === "number" && fan.rpm > 0 && cur < start && cur >= stop - 1;

  const xStop = x(stop);
  const xStart = x(start);
  const xRamp = x(ramp);
  const xFull = x(full);
  const y0 = y(0);
  const yStart = y(startPct);
  const y100 = y(100);

  const lineD =
    fan?.mode === "full"
      ? `M ${padL} ${y100} L ${W - padR} ${y100}`
      : fan?.mode === "manual"
        ? `M ${padL} ${y(fan.dutyPct)} L ${W - padR} ${y(fan.dutyPct)}`
        : `M ${padL} ${y0} L ${xStart} ${y0} L ${xStart} ${yStart} L ${xRamp} ${yStart} C ${(xRamp + xFull) / 2} ${yStart}, ${(xRamp + xFull) / 2} ${y100 + 8}, ${xFull} ${y100} L ${W - padR} ${y100}`;

  const areaD = `${lineD} L ${W - padR} ${y0} L ${padL} ${y0} Z`;
  const dotColor = liveDuty != null && liveDuty > 0 ? "var(--u5-blue)" : "var(--u5-ok)";
  const probeLabel = usingPeci ? "PECI" : "CPU";
  const statusText =
    cur == null || liveDuty == null
      ? `${probeLabel} —`
      : inHysteresisHold
        ? tr("{0} {1}°C / 回差保持 {2}%", probeLabel, cur.toFixed(0), Math.round(liveDuty))
        : liveDuty > 0
          ? `${probeLabel} ${cur.toFixed(0)}°C / ${Math.round(liveDuty)}%`
          : tr("{0} {1}°C / 停转", probeLabel, cur.toFixed(0));

  return (
    <div ref={wrapRef} className="w-full">
      <svg viewBox={`0 0 ${W} ${H}`} width="100%" height={H} preserveAspectRatio="xMidYMid meet" className="block w-full">
        <defs>
          <linearGradient id="u5-pwm-grad" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--u5-blue)" stopOpacity="0.16" />
            <stop offset="100%" stopColor="var(--u5-blue)" stopOpacity="0.01" />
          </linearGradient>
        </defs>
        {[0, 50, 100].map((pct) => (
          <g key={pct}>
            <line
              x1={padL}
              y1={y(pct)}
              x2={W - padR}
              y2={y(pct)}
              stroke="var(--u5-border)"
              strokeDasharray={pct === 0 ? undefined : "2 3"}
            />
            {!compact && (
              <text x={padL - 6} y={y(pct) + 4} textAnchor="end" fontSize="11" fill="var(--u5-ink-3)" fontFamily="ui-monospace, monospace">
                {pct}%
              </text>
            )}
          </g>
        ))}
        {compact && (
          <text x={W - padR} y={y(100) - 5} textAnchor="end" fontSize="11" fill="var(--u5-ink-3)" fontFamily="ui-monospace, monospace">
            100%
          </text>
        )}
        <path d={areaD} fill="url(#u5-pwm-grad)" />
        {(!fan || fan.mode === "auto") && stop < start && (
          <path
            d={`M ${xStop} ${y0} L ${xStop} ${yStart} L ${xStart} ${yStart}`}
            fill="none"
            stroke="var(--u5-blue)"
            strokeOpacity="0.45"
            strokeWidth="1.5"
            strokeDasharray="3 3"
          />
        )}
        <path d={lineD} fill="none" stroke="var(--u5-blue)" strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round" />

        {cur != null && liveDuty != null ? (
          <>
            <circle cx={x(cur)} cy={y(liveDuty)} r="4.5" fill={dotColor} stroke="var(--u5-surface)" strokeWidth="2" />
            <text
              x={
                liveDuty === 0 && cur <= start
                  ? Math.max(padL + 66, Math.min(xStop - 10, x(cur) - 10))
                  : Math.min(W - 84, Math.max(padL + 66, x(cur)))
              }
              y={Math.max(13, y(liveDuty) - 10)}
              textAnchor={liveDuty === 0 && cur <= start ? "end" : "middle"}
              fontSize="11"
              fontWeight="600"
              fill={dotColor}
              stroke="var(--u5-surface)"
              strokeWidth="4"
              strokeLinejoin="round"
              paintOrder="stroke"
              fontFamily="ui-monospace, monospace"
            >
              {statusText}
            </text>
          </>
        ) : (
          <text
            x={padL + plotW / 2}
            y={13}
            textAnchor="middle"
            fontSize="11"
            fontWeight="600"
            fill="var(--u5-ink-3)"
            fontFamily="ui-monospace, monospace"
          >
            {statusText}
          </text>
        )}

        <text x={padL} y={H - 5} fontSize="11" fill="var(--u5-ink-3)" fontFamily="ui-monospace, monospace">25°C</text>
        <text x={(xStop + xStart) / 2} y={H - 5} textAnchor="middle" fontSize="11" fill="var(--u5-ink-3)" fontFamily="ui-monospace, monospace">
          {stop < start ? tr("{0}°C 停转 / {1}°C 起转", stop, start) : tr("{0}°C 起转", start)}
        </text>
        <text x={W - padR} y={H - 5} textAnchor="end" fontSize="11" fill="var(--u5-ink-3)" fontFamily="ui-monospace, monospace">
          {tr("{0}°C 满速", full)}
        </text>
      </svg>
    </div>
  );
}

export function HardwareThermalSection({
  snap,
  fan,
  nvmeDrive,
  compact,
}: {
  snap: NetworkSnapshot;
  fan: FanTelemetry | undefined;
  nvmeDrive: StorageDrive | undefined;
  compact: boolean;
}) {
  const [fanBusy, setFanBusy] = useState(false);
  const [fanMsg, setFanMsg] = useState<string | null>(null);
  useDeferPageUpdate(fanBusy);

  useEffect(() => {
    if (!fanMsg) return;
    const t = window.setTimeout(() => setFanMsg(null), 4000);
    return () => window.clearTimeout(t);
  }, [fanMsg]);

  const fanPresetKey = useMemo<"auto" | "quiet" | "full">(() => {
    if (!fan) return "auto";
    if (fan.mode === "full") return "full";
    if (fan.mode === "manual" && fan.dutyPct <= 50) return "quiet";
    if (fan.autoStartC >= 40) return "quiet";
    return "auto";
  }, [fan]);

  const applyFanMode = async (mode: "auto" | "quiet" | "full") => {
    if (fanBusy) return;
    setFanBusy(true);
    setFanMsg(null);
    const cmd: FanCommand =
      mode === "full"
        ? { mode: "full" }
        : mode === "quiet"
          ? { mode: "auto", autoStartC: 42, autoRampC: 48, autoFullC: 76, autoStartPct: 45 }
          : { mode: "auto", autoStartC: 36, autoRampC: 42, autoFullC: 70, autoStartPct: 48 };
    try {
      const res = await controlFan(cmd);
      setFanMsg(res ? tr("温控策略已更新") : tr("风扇控制不可用"));
    } catch (err) {
      console.warn("[HardwareThermalSection] controlFan failed:", err);
      setFanMsg(tr("风扇控制下发失败"));
    } finally {
      setFanBusy(false);
    }
  };

  return (
    <section className="u5-m-card flex flex-col gap-3 p-4 lg:!rounded-none lg:!border-0 lg:!bg-transparent lg:p-0 lg:!shadow-none">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="u5-sec-title">{tr("散热与风扇")}</span>
        <div className="flex flex-wrap items-center gap-2.5">
          {!compact && (
            <div className="[&>div]:!space-y-0 [&>div]:!border-t-0 [&>div]:!pt-0 [&>div]:border-r [&>div]:border-[var(--u5-hairline)] [&>div]:pr-2.5 [&_.u5-capsule-seg>button]:!px-2.5">
              <CpuFreqRow />
            </div>
          )}
          {compact ? (
            <div className="w-[186px]">
              <OutlineSeg
                ariaLabel={tr("风扇模式")}
                value={fanPresetKey}
                onChange={(m) => void applyFanMode(m)}
                options={[
                  { id: "auto", label: tr("智能") },
                  { id: "quiet", label: tr("静音") },
                  { id: "full", label: tr("满速") },
                ]}
              />
            </div>
          ) : (
            <CapsuleSeg
              value={fanPresetKey}
              onChange={(m) => void applyFanMode(m)}
              options={[
                { id: "auto", label: tr("智能") },
                { id: "quiet", label: tr("静音") },
                { id: "full", label: tr("满速") },
              ]}
            />
          )}
        </div>
      </div>

      <div className="grid grid-cols-4 divide-x divide-[var(--u5-border)] py-1 text-center">
        <div className="px-1">
          <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">CPU</div>
          <div
            className={`u5-mono mt-0.5 whitespace-nowrap text-[length:var(--u5-fs-md)] font-semibold sm:text-[length:var(--u5-fs-lg)] ${
              typeof snap.router.tempC !== "number"
                ? "text-[var(--u5-ink-3)]"
                : snap.router.tempC >= 82
                  ? "text-[var(--u5-bad)]"
                  : snap.router.tempC >= 70
                    ? "text-[var(--u5-warn)]"
                    : "text-[var(--u5-ok)]"
            }`}
          >
            {typeof snap.router.tempC === "number" ? `${snap.router.tempC}°C` : "—"}
          </div>
        </div>
        <div className="px-1">
          <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("固态")}</div>
          <div
            className={`u5-mono mt-0.5 whitespace-nowrap text-[length:var(--u5-fs-md)] font-semibold sm:text-[length:var(--u5-fs-lg)] ${
              !nvmeDrive?.tempC
                ? "text-[var(--u5-ink-3)]"
                : nvmeDrive.tempC >= 68
                  ? "text-[var(--u5-bad)]"
                  : nvmeDrive.tempC >= 55
                    ? "text-[var(--u5-warn)]"
                    : "text-[var(--u5-ok)]"
            }`}
          >
            {nvmeDrive?.tempC ? `${nvmeDrive.tempC}°C` : "—"}
          </div>
        </div>
        <div className="px-1">
          <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("功耗")}</div>
          <div className="u5-mono mt-0.5 whitespace-nowrap text-[length:var(--u5-fs-md)] font-semibold text-[var(--u5-ink)] sm:text-[length:var(--u5-fs-lg)]">
            {typeof (snap.router.cpuPowerW ?? snap.router.powerWatts) === "number"
              ? `${(snap.router.cpuPowerW ?? snap.router.powerWatts)!.toFixed(1)}W`
              : "—"}
          </div>
        </div>
        <div className="px-1">
          <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("风扇")}</div>
          <div className="u5-mono mt-0.5 whitespace-nowrap text-[length:var(--u5-fs-md)] font-semibold text-[var(--u5-blue)] sm:text-[length:var(--u5-fs-lg)]">
            {typeof (fan?.rpm ?? snap.router.fanRpm) === "number" ? (
              <>
                {fan?.rpm ?? snap.router.fanRpm}
                <span className="ml-0.5 text-[length:var(--u5-fs-xs)] font-medium opacity-80 sm:text-[length:var(--u5-fs-sm)]">RPM</span>
              </>
            ) : (
              "—"
            )}
          </div>
        </div>
      </div>

      <PwmFanCurveSvg fan={fan} cpuTemp={snap.router.tempC} compact={compact} />
      {fanMsg && <div className="text-[length:var(--u5-fs-sm)] text-[var(--u5-blue)]">{fanMsg}</div>}

      {compact && (
        <div className="pt-1">
          <CpuFreqRow />
        </div>
      )}
    </section>
  );
}
