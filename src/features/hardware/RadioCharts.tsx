import { tr } from "../../i18n/index.ts";
import { useLayoutEffect, useRef, useState } from "react";
import type { LiveRadioStat } from "../../engine/liveAdapter";

export function fmtFreqGhz(freq?: string | number): string {
  const s = String(freq ?? "").trim();
  if (!s) return "—";
  return /ghz/i.test(s) ? s : `${s} GHz`;
}

const SPECTRUM_H = 176;

function SpectrumPlaceholder({ text }: { text: string }) {
  return (
    <div className="flex h-[176px] items-center justify-center rounded-[var(--u5-r-panel)] bg-[var(--u5-subtle)] text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
      {text}
    </div>
  );
}

/**
 * 2.4 GHz neighbourhood histogram.
 *
 * Bar height is how many neighbouring APs sit on that channel; bar colour is the
 * strongest reading the AP reported for that channel on its own 0..100 relative
 * scale. The scale is deliberately not converted to dBm: this firmware exposes no
 * dBm for scanned APs, and the two plausible conversions disagree by ~19 dB.
 * Our own channel is not plotted because the AP is set to choose it automatically
 * and reports no operating channel at all.
 */
export function ChannelHistogramSvg({ radio, compact = false }: { radio?: LiveRadioStat; compact?: boolean }) {
  const wrapRef = useRef<HTMLDivElement>(null);
  const [measuredW, setMeasuredW] = useState(compact ? 340 : 680);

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

  if (!radio) return <SpectrumPlaceholder text={tr("暂无 {0} 实测射频扫描数据", "2.4 GHz")} />;
  if (radio.neighborsScanned !== true) {
    return <SpectrumPlaceholder text={tr("本轮未取到 2.4 GHz 扫描结果，不做频谱")} />;
  }
  const total = Math.max(0, radio.neighborTotal ?? 0);
  if (total === 0) return <SpectrumPlaceholder text={tr("未发现周边 2.4 GHz 信号")} />;

  const byChannel = new Map<number, { count: number; strongest: number }>();
  for (const entry of radio.neighborByChannel ?? []) {
    if (entry.channel < 1 || entry.channel > 13) continue;
    byChannel.set(entry.channel, { count: entry.count, strongest: entry.strongest });
  }
  const channels = Array.from({ length: 13 }, (_, i) => i + 1);
  const counts = channels.map((ch) => byChannel.get(ch)?.count ?? 0);
  const rawMax = Math.max(...counts, 1);
  const yMax = rawMax <= 2 ? 2 : rawMax % 2 === 0 ? rawMax : rawMax + 1;
  const yTicks = Array.from(new Set([0, Math.round(yMax / 2), yMax])).sort((a, b) => a - b);

  const W = measuredW;
  const padL = compact ? 20 : 26;
  const padR = 8;
  const padT = 16;
  const padB = 24;
  const plotW = Math.max(80, W - padL - padR);
  const plotH = SPECTRUM_H - padT - padB;
  const baseY = padT + plotH;
  const step = plotW / channels.length;
  const barW = Math.max(4, Math.min(22, Math.floor(step * 0.62)));

  const tickChannels = compact ? [1, 6, 11] : [1, 3, 6, 9, 11, 13];

  const strengthNote = radio.neighborStrength ? tr(" / 最强读数 {0}", radio.neighborStrength) : "";

  return (
    <div className="w-full">
      <div ref={wrapRef} className="w-full">
        <svg
          viewBox={`0 0 ${W} ${SPECTRUM_H}`}
          width="100%"
          height={SPECTRUM_H}
          preserveAspectRatio="xMidYMid meet"
          className="block w-full"
        >
          {yTicks.map((tick) => {
            const yy = baseY - (tick / yMax) * plotH;
            return (
              <g key={tick}>
                <line
                  x1={padL}
                  y1={yy}
                  x2={W - padR}
                  y2={yy}
                  stroke={tick === 0 ? "var(--u5-border)" : "var(--u5-hairline)"}
                  strokeDasharray={tick === 0 ? undefined : "3 4"}
                />
                <text
                  x={padL - 5}
                  y={yy + 3.5}
                  textAnchor="end"
                  fontSize="11"
                  fill="var(--u5-ink-3)"
                  fontFamily="ui-monospace, monospace"
                >
                  {tick}
                </text>
              </g>
            );
          })}

          {channels.map((ch, idx) => {
            const entry = byChannel.get(ch);
            if (!entry || entry.count <= 0) return null;
            const xCenter = padL + (idx + 0.5) * step;
            const h = Math.max(2, (entry.count / yMax) * plotH);
            const busy = entry.strongest >= 50;
            return (
              <rect
                key={ch}
                x={Number((xCenter - barW / 2).toFixed(1))}
                y={Number((baseY - h).toFixed(1))}
                width={barW}
                height={Number(h.toFixed(1))}
                rx={1.5}
                fill={busy ? "var(--u5-warn)" : "var(--u5-blue)"}
                fillOpacity={busy ? 0.9 : 0.72}
              >
                <title>{tr("CH {0}：{1} 个邻居，最强读数 {2}/100", ch, entry.count, entry.strongest)}</title>
              </rect>
            );
          })}

          {tickChannels.map((ch, idx) => (
            <text
              key={ch}
              x={padL + (ch - 0.5) * step}
              y={SPECTRUM_H - 6}
              textAnchor={idx === 0 ? "start" : idx === tickChannels.length - 1 ? "end" : "middle"}
              fontSize="11"
              fill="var(--u5-ink-3)"
              fontFamily="ui-monospace, monospace"
            >
              {`CH ${ch}`}
            </text>
          ))}
        </svg>
      </div>

      <p className="u5-mono mt-2 text-[length:var(--u5-fs-xs)] leading-relaxed text-[var(--u5-ink-3)]">
        {radio.iface ? `${radio.iface} · ` : ""}
        {tr("周边 {0} 个邻居{1}（0~100 相对强度，非 dBm）", total, strengthNote)}
        <br />
        {tr("本机信道：自动（固件不回报工作信道，图中不画自身）")}
      </p>
    </div>
  );
}

export function RadioInterferenceBarChart({
  values,
  xLabels,
  height = 112,
}: {
  values: number[];
  xLabels: string[];
  height?: number;
}) {
  const wrapRef = useRef<HTMLDivElement>(null);
  const [measuredW, setMeasuredW] = useState(340);

  useLayoutEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const sync = () => {
      const w = Math.round(el.getBoundingClientRect().width);
      if (w > 80) setMeasuredW(w);
    };
    sync();
    const ro = new ResizeObserver(sync);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const clean = values.map((v) => (Number.isFinite(v) && v >= 0 ? Math.round(v) : 0));
  const rawMax = clean.length > 0 ? Math.max(...clean) : 0;
  const yMax = Math.max(2, rawMax % 2 === 0 ? rawMax : rawMax + 1);
  const yTicks = Array.from(new Set([0, Math.round(yMax / 2), yMax])).sort((a, b) => a - b);

  const W = measuredW;
  const svgH = Math.max(64, height - 18);
  const padL = 22;
  const padR = 4;
  const padT = 8;
  const padB = 4;
  const plotW = Math.max(40, W - padL - padR);
  const plotH = Math.max(24, svgH - padT - padB);
  const baseY = padT + plotH;

  const yPos = (v: number) => baseY - (Math.max(0, Math.min(yMax, v)) / yMax) * plotH;
  const count = Math.max(1, clean.length);
  const step = plotW / count;
  const barW = Math.max(2, Math.min(10, Math.floor(step * 0.68)));

  return (
    <div className="flex w-full select-none flex-col">
      <div ref={wrapRef} className="w-full" style={{ height: svgH }}>
        <svg viewBox={`0 0 ${W} ${svgH}`} width="100%" height={svgH} preserveAspectRatio="xMidYMid meet" className="block w-full">
          {yTicks.map((t) => {
            const yy = yPos(t);
            return (
              <g key={t}>
                <line
                  x1={padL}
                  y1={yy}
                  x2={W - padR}
                  y2={yy}
                  stroke={t === 0 ? "var(--u5-border)" : "var(--u5-hairline)"}
                  strokeDasharray={t === 0 ? undefined : "3 4"}
                />
                <text
                  x={padL - 5}
                  y={yy + 3.5}
                  textAnchor="end"
                  fontSize="11"
                  fill="var(--u5-ink-3)"
                  fontFamily="ui-monospace, monospace"
                >
                  {t}
                </text>
              </g>
            );
          })}

          {clean.map((val, idx) => {
            if (val <= 0) return null;
            const xCenter = padL + (idx + 0.5) * step;
            const h = Math.max(2, (val / yMax) * plotH);
            return (
              <rect
                key={idx}
                x={Number((xCenter - barW / 2).toFixed(1))}
                y={Number((baseY - h).toFixed(1))}
                width={barW}
                height={Number(h.toFixed(1))}
                rx={1}
                fill="var(--u5-warn)"
                fillOpacity="0.86"
              />
            );
          })}
        </svg>
      </div>

      {xLabels.length > 0 && (
        <div className="u5-mono mt-1 flex items-center justify-between gap-1 pl-[22px] text-[length:var(--u5-fs-xs)] leading-none text-[var(--u5-ink-3)]">
          {xLabels.map((lbl, i) => (
            <span key={i}>{lbl}</span>
          ))}
        </div>
      )}
    </div>
  );
}
