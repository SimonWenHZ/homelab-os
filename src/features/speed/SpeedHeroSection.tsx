import { tr } from "../../i18n/index.ts";
import React, { useEffect, useId, useRef, useState } from "react";
import {
  IconServer as Server,
  IconSquare as Square,
} from "../../components/v5/KubaiIcons";
import type { SpeedSample } from "../../engine/liveAdapter";
import { measuredPeak } from "./speedCurve";
import { ProxyNodeTreeSelect, type ProxyNodeTreeGroup } from "./SpeedNodeSelector";
import { type SpeedMode, type TestStage } from "./useSpeedTestRunner";

function fmtSpeedDigits(mbps: number | null | undefined): string {
  if (mbps == null || !Number.isFinite(mbps)) return "--";
  return Math.max(0, mbps).toFixed(2);
}

function prefersReducedMotion(): boolean {
  return typeof window !== "undefined" && typeof window.matchMedia === "function"
    ? window.matchMedia("(prefers-reduced-motion: reduce)").matches
    : false;
}

function useReducedMotion(): boolean {
  const [reduced, setReduced] = useState(prefersReducedMotion);
  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
    setReduced(mq.matches);
    const onChange = (e: MediaQueryListEvent) => setReduced(e.matches);
    if (typeof mq.addEventListener === "function") {
      mq.addEventListener("change", onChange);
      return () => mq.removeEventListener("change", onChange);
    }
    return undefined;
  }, []);
  return reduced;
}

/**
 * Pure exponential-damping interpolation toward real incoming samples at display refresh rate.
 * Keeps the gauge arc, halo, needle, and 2-decimal readout locked in step between ~200 ms SSE ticks
 * without inventing noise, overshooting, or burning CPU once converged.
 */
function useSmoothedRate(target: number | null, active: boolean, resetKey: string): number | null {
  const safeTarget = target != null && Number.isFinite(target) ? Math.max(0, target) : null;
  const reduced = useReducedMotion();
  const [state, setState] = useState<{ key: string; value: number | null }>(() => ({
    key: resetKey,
    value: safeTarget,
  }));
  const currentRef = useRef<number | null>(safeTarget);
  const targetRef = useRef<number | null>(safeTarget);
  const keyRef = useRef(resetKey);
  const rafRef = useRef<number | null>(null);
  const lastTsRef = useRef<number | null>(null);
  const startTsRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (rafRef.current != null) {
        cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
      lastTsRef.current = null;
      startTsRef.current = null;
    };
  }, []);

  useEffect(() => {
    const keyChanged = keyRef.current !== resetKey;
    keyRef.current = resetKey;
    targetRef.current = safeTarget;

    const stopRaf = () => {
      if (rafRef.current != null) {
        cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
      lastTsRef.current = null;
      startTsRef.current = null;
    };

    const syncState = (value: number | null) => {
      setState((prev) => (prev.key === resetKey && prev.value === value ? prev : { key: resetKey, value }));
    };

    if (!active || safeTarget == null || reduced) {
      stopRaf();
      currentRef.current = safeTarget;
      syncState(safeTarget);
      return;
    }

    if (keyChanged || currentRef.current == null) {
      stopRaf();
      // Starting a new phase (even after an initial null tick): glide cleanly from 0 instead of jumping or sweeping backward.
      currentRef.current = 0;
      syncState(0);
    }

    if (Math.abs(safeTarget - currentRef.current) < 0.005) {
      stopRaf();
      currentRef.current = safeTarget;
      syncState(safeTarget);
      return;
    }

    if (rafRef.current != null) return;

    startTsRef.current =
      typeof performance !== "undefined" && typeof performance.now === "function" ? performance.now() : null;
    const TAU_MS = 140;
    const step = (now: number) => {
      let dt: number;
      if (lastTsRef.current != null) {
        dt = Math.min(64, Math.max(1, now - lastTsRef.current));
      } else if (startTsRef.current != null && now > startTsRef.current && now - startTsRef.current <= 64) {
        dt = Math.max(1, now - startTsRef.current);
      } else {
        dt = 16;
      }
      lastTsRef.current = now;
      startTsRef.current = null;
      const cur = currentRef.current ?? 0;
      const goal = targetRef.current;
      if (goal == null) {
        rafRef.current = null;
        lastTsRef.current = null;
        return;
      }
      const alpha = 1 - Math.exp(-dt / TAU_MS);
      const next = cur + (goal - cur) * alpha;
      if (Math.abs(goal - next) < 0.005) {
        currentRef.current = goal;
        setState({ key: keyRef.current, value: goal });
        rafRef.current = null;
        lastTsRef.current = null;
        return;
      }
      currentRef.current = next;
      setState({ key: keyRef.current, value: next });
      rafRef.current = requestAnimationFrame(step);
    };

    rafRef.current = requestAnimationFrame(step);
  }, [safeTarget, active, resetKey, reduced]);

  if (!active || safeTarget == null || reduced) return safeTarget;
  if (state.key !== resetKey) return 0;
  return state.value ?? 0;
}

export function UniFiSpeedGauge({
  valueMbps,
  mode,
  stage,
  statusText,
}: {
  valueMbps: number | null;
  mode: SpeedMode;
  stage: TestStage;
  statusText: string;
}) {
  const uid = useId().replace(/:/g, "");
  const stops =
    mode === "lan"
      ? [0, 50, 100, 250, 500, 1000, 1500, 2000, 2500]
      : [0, 5, 10, 50, 100, 250, 500, 750, 1000];

  const safeVal = valueMbps != null && Number.isFinite(valueMbps) ? Math.max(0, valueMbps) : null;
  const val = safeVal ?? 0;

  const ratio = (() => {
    const lastIdx = stops.length - 1;
    if (val <= 0) return 0;
    if (val >= stops[lastIdx]) return 1;
    for (let i = 0; i < lastIdx; i++) {
      if (val >= stops[i] && val <= stops[i + 1]) {
        const seg = (val - stops[i]) / Math.max(1, stops[i + 1] - stops[i]);
        return (i + seg) / lastIdx;
      }
    }
    return 0;
  })();

  const cx = 170;
  const cy = 128;
  const arcR = 112;
  const haloR = 97;
  const labelR = 86;
  const startAngle = -210;
  const sweep = 240;
  const currentAngle = startAngle + ratio * sweep;

  const toRad = (deg: number) => (deg * Math.PI) / 180;
  const polar = (deg: number, rad: number) => ({
    x: cx + rad * Math.cos(toRad(deg)),
    y: cy + rad * Math.sin(toRad(deg)),
  });

  const arcPath = (a1: number, a2: number, rad: number) => {
    const p1 = polar(a1, rad);
    const p2 = polar(a2, rad);
    const large = Math.abs(a2 - a1) > 180 ? 1 : 0;
    return `M ${p1.x.toFixed(2)} ${p1.y.toFixed(2)} A ${rad} ${rad} 0 ${large} 1 ${p2.x.toFixed(2)} ${p2.y.toFixed(2)}`;
  };

  const scaleLabels = stops.map((stop, idx) => {
    const frac = idx / (stops.length - 1);
    const deg = startAngle + frac * sweep;
    const pos = polar(deg, labelR);
    const text = String(stop);
    const passed = val > 0 && frac <= ratio + 0.015;
    return { stop, text, x: pos.x, y: pos.y, passed };
  });

  const isUp = stage === "up";
  const isDown = stage === "down";
  const strokeColor = isUp ? "var(--rate-up)" : "var(--rate-down)";
  const arcGradId = `u5-arc-${uid}`;
  const haloGradId = `u5-halo-${uid}`;
  const needleGradId = `u5-needle-${uid}`;
  const readoutText = safeVal != null ? fmtSpeedDigits(safeVal) : "0.00";
  const readoutSize = 31;
  const unitLabel = isUp ? "↑ Mbps" : isDown ? "↓ Mbps" : statusText;

  return (
    <div className="relative mx-auto flex flex-col items-center">
      <svg viewBox="0 0 340 226" className="w-full max-w-[308px] overflow-visible">
        <defs>
          <linearGradient id={arcGradId} x1="12%" y1="90%" x2="88%" y2="10%">
            <stop offset="0%" stopColor={strokeColor} stopOpacity="0.24" />
            <stop offset="65%" stopColor={strokeColor} stopOpacity="0.52" />
            <stop offset="100%" stopColor={strokeColor} stopOpacity="0.72" />
          </linearGradient>
          <linearGradient id={haloGradId} x1="12%" y1="90%" x2="88%" y2="10%">
            <stop offset="0%" stopColor={strokeColor} stopOpacity="0.015" />
            <stop offset="100%" stopColor={strokeColor} stopOpacity="0.075" />
          </linearGradient>
          <linearGradient id={needleGradId} x1="0%" y1="50%" x2="100%" y2="50%">
            <stop offset="0%" stopColor="var(--u5-ink)" stopOpacity="0" />
            <stop offset="38%" stopColor="var(--u5-ink)" stopOpacity="0.22" />
            <stop offset="100%" stopColor="var(--u5-ink)" stopOpacity="0.72" />
          </linearGradient>
        </defs>

        <path
          d={arcPath(startAngle, startAngle + sweep, arcR)}
          fill="none"
          stroke="var(--u5-border)"
          strokeWidth="13"
          strokeLinecap="butt"
          opacity="0.52"
        />

        {ratio > 0.004 && (
          <>
            <path
              d={arcPath(startAngle, currentAngle, haloR)}
              fill="none"
              stroke={`url(#${haloGradId})`}
              strokeWidth="24"
              strokeLinecap="butt"
            />
            <path
              d={arcPath(startAngle, currentAngle, arcR)}
              fill="none"
              stroke={`url(#${arcGradId})`}
              strokeWidth="13"
              strokeLinecap="butt"
            />
          </>
        )}

        {scaleLabels.map((l) => (
          <text
            key={l.stop}
            x={l.x.toFixed(1)}
            y={l.y.toFixed(1)}
            textAnchor="middle"
            dominantBaseline="middle"
            fontSize="11"
            fontWeight="500"
            fill={l.passed ? "var(--u5-ink)" : "var(--u5-ink-3)"}
            fontFamily="ui-monospace, SFMono-Regular, monospace"
          >
            {l.text}
          </text>
        ))}

        <g transform={`translate(${cx} ${cy}) rotate(${currentAngle.toFixed(2)})`}>
          <polygon points="8,-5.5 58,-2.8 58,2.8 8,5.5" fill={`url(#${needleGradId})`} />
        </g>

        <text
          x={cx}
          y={198}
          textAnchor="middle"
          fontSize={readoutSize}
          fontWeight="300"
          letterSpacing="-0.03em"
          fill="var(--u5-ink)"
          style={{ fontVariantNumeric: "tabular-nums" }}
        >
          {readoutText}
        </text>
        <text
          x={cx}
          y={219}
          textAnchor="middle"
          fontSize="12"
          fontWeight="500"
          fill="var(--u5-ink-3)"
        >
          {isUp ? (
            <>
              <tspan fill="var(--rate-up)" opacity="0.85">↑ </tspan>
              Mbps
            </>
          ) : isDown ? (
            <>
              <tspan fill="var(--rate-down)" opacity="0.85">↓ </tspan>
              Mbps
            </>
          ) : (
            unitLabel
          )}
        </text>
      </svg>
    </div>
  );
}

/** Monotone cubic SVG path: passes every point cleanly without overshooting peaks or dropping below 0. */
function buildMonotonePath(pts: Array<[number, number]>): string {
  const n = pts.length;
  if (n < 2) return "";
  const slope: number[] = [];
  for (let i = 0; i < n - 1; i++) {
    const dx = pts[i + 1][0] - pts[i][0];
    slope.push(dx !== 0 ? (pts[i + 1][1] - pts[i][1]) / dx : 0);
  }
  const m = pts.map((_, i) => {
    if (i === 0) return slope[0];
    if (i === n - 1) return slope[n - 2];
    const a = slope[i - 1];
    const b = slope[i];
    return a * b <= 0 ? 0 : (2 * a * b) / (a + b);
  });
  let d = `M${pts[0][0].toFixed(1)} ${pts[0][1].toFixed(1)}`;
  for (let i = 0; i < n - 1; i++) {
    const h = (pts[i + 1][0] - pts[i][0]) / 3;
    d += ` C${(pts[i][0] + h).toFixed(1)} ${(pts[i][1] + m[i] * h).toFixed(1)} ${(pts[i + 1][0] - h).toFixed(1)} ${(pts[i + 1][1] - m[i + 1] * h).toFixed(1)} ${pts[i + 1][0].toFixed(1)} ${pts[i + 1][1].toFixed(1)}`;
  }
  return d;
}

/**
 * Unified dual-trend process curve (no center divider): both Upload (blue) and Download (green)
 * rise upward in one shared plot, each independently normalized to its own scale so trends can
 * naturally sit together or cross without pretending to share a single vertical axis.
 */
export function SpeedProcessCurve({
  downSeries,
  upSeries,
  peakDown,
  peakUp,
  height = 98,
}: {
  downSeries: number[];
  upSeries: number[];
  peakDown?: number | null;
  peakUp?: number | null;
  height?: number;
}) {
  const uid = useId().replace(/:/g, "");
  const clean = (arr: number[]) => arr.filter((v) => Number.isFinite(v) && v >= 0);
  const down = clean(downSeries);
  const up = clean(upSeries);
  const hasData = down.length >= 2 || up.length >= 2;

  const W = 860;
  const H = Math.max(64, height - 24);
  const padTop = 6;
  const padBottom = 5;
  const usableH = H - padTop - padBottom;

  const toSeriesPaths = (arr: number[]) => {
    if (arr.length < 2) return { stroke: "", area: "" };
    const maxVal = Math.max(...arr);
    const step = W / (arr.length - 1);
    const pts: Array<[number, number]> = arr.map((v, i) => {
      // Divide before adding headroom so extreme values near Number.MAX_VALUE never overflow to Infinity.
      const norm = maxVal > 0 ? Math.min(1, v / maxVal) / 1.06 : 0;
      return [i * step, padTop + (1 - norm) * usableH];
    });
    const stroke = buildMonotonePath(pts);
    const area = `${stroke} L${W} ${H} L0 ${H} Z`;
    return { stroke, area };
  };

  const upPaths = toSeriesPaths(up);
  const downPaths = toSeriesPaths(down);
  const upFillId = `u5-up-fill-${uid}`;
  const downFillId = `u5-down-fill-${uid}`;
  const fmtPeak = (v: number) => (v >= 1000 ? `${(v / 1000).toFixed(2)} Gbps` : `${v.toFixed(v >= 100 ? 0 : 1)} Mbps`);

  return (
    <div className="flex w-full flex-col">
      <svg
        role="img"
        aria-label={tr("测速过程趋势曲线，蓝色上传，绿色下载")}
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        className="block w-full"
        style={{ height: H }}
      >
        <defs>
          <linearGradient id={downFillId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--rate-down)" stopOpacity="0.075" />
            <stop offset="100%" stopColor="var(--rate-down)" stopOpacity="0" />
          </linearGradient>
          <linearGradient id={upFillId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--rate-up)" stopOpacity="0.075" />
            <stop offset="100%" stopColor="var(--rate-up)" stopOpacity="0" />
          </linearGradient>
        </defs>
        {downPaths.area && <path d={downPaths.area} fill={`url(#${downFillId})`} />}
        {upPaths.area && <path d={upPaths.area} fill={`url(#${upFillId})`} />}
        {downPaths.stroke && (
          <path d={downPaths.stroke} fill="none" stroke="var(--rate-down)" strokeWidth="1.75" strokeOpacity="0.74" vectorEffect="non-scaling-stroke" strokeLinecap="round" />
        )}
        {upPaths.stroke && (
          <path d={upPaths.stroke} fill="none" stroke="var(--rate-up)" strokeWidth="1.75" strokeOpacity="0.74" vectorEffect="non-scaling-stroke" strokeLinecap="round" />
        )}
      </svg>
      <div className="u5-mono mt-2 flex items-center justify-between gap-2 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
        <span>0s</span>
        <span className="inline-flex flex-wrap items-center justify-center gap-x-4 gap-y-0.5">
          {peakUp != null && (
            <span className="whitespace-nowrap text-[var(--u5-ink-2)]">
              <span className="mr-1 text-[var(--rate-up)] opacity-80">↑</span>{tr("上传峰值 {0}", fmtPeak(peakUp))}
            </span>
          )}
          {peakDown != null && (
            <span className="whitespace-nowrap text-[var(--u5-ink-2)]">
              <span className="mr-1 text-[var(--rate-down)] opacity-80">↓</span>{tr("下载峰值 {0}", fmtPeak(peakDown))}
            </span>
          )}
          {!hasData && <span>{tr("测速过程趋势")}</span>}
        </span>
        <span className="shrink-0">{tr("结束")}</span>
      </div>
    </div>
  );
}

function gradeTone(grade?: string | null) {
  const g = (grade ?? "").trim().toUpperCase();
  if (!g || g === "—" || g === "-") return "text-[var(--u5-ink-3)]";
  if (g.startsWith("A")) return "text-[var(--u5-ok)]";
  if (g.startsWith("B")) return "text-[var(--u5-blue)]";
  if (g.startsWith("C")) return "text-[var(--u5-warn)]";
  return "text-[var(--u5-bad)]";
}

export function SpeedHeroSection({
  mode,
  stage,
  running,
  compact,
  valueMbps,
  liveDown,
  liveUp,
  livePing,
  liveJitter,
  downSamples,
  upSamples,
  downLowerBound,
  phaseText,
  errorMsg,
  bufferbloatGrade,
  sourceMeta,
  targetMeta,
  proxyNodeTree,
  selectedProxyNode,
  onSelectProxyNode,
  onStart,
  onStop,
}: {
  mode: SpeedMode;
  stage: TestStage;
  running: boolean;
  compact: boolean;
  valueMbps: number | null;
  liveDown: number | null;
  liveUp: number | null;
  livePing: number | null;
  liveJitter: number | null;
  downSamples: SpeedSample[];
  upSamples: SpeedSample[];
  downLowerBound?: boolean;
  phaseText: string;
  errorMsg: string | null;
  bufferbloatGrade?: string;
  sourceMeta: { icon: React.ReactNode; label: string; title: string; subtitle: string };
  targetMeta: { title: string; subtitle: string };
  proxyNodeTree: ProxyNodeTreeGroup[];
  selectedProxyNode: string;
  onSelectProxyNode: (next: string) => void;
  onStart: () => void;
  onStop: () => void;
  onReset?: () => void;
}) {
  const isIdle = !running && stage === "idle";
  const isDone = !running && stage === "done";
  const isLivePhase = running && (stage === "down" || stage === "up");
  const activeRate = stage === "down" ? (liveDown ?? valueMbps) : stage === "up" ? (liveUp ?? valueMbps) : valueMbps;
  const smoothedActive = useSmoothedRate(activeRate, isLivePhase, `${mode}:${stage}`);
  const shownUp = isLivePhase && stage === "up" ? smoothedActive : liveUp;
  const shownDown = isLivePhase && stage === "down" ? smoothedActive : liveDown;
  const validCount = (arr: SpeedSample[]) => arr.filter((s) => Number.isFinite(s.mbps) && s.mbps >= 0).length;
  const hasCurveData = validCount(downSamples) >= 2 || validCount(upSamples) >= 2;
  const targetBarRef = useRef<HTMLDivElement>(null);
  // While running, liveDown / liveUp are rolling 1 s averages; only the finished values are full-run averages.
  const peakDown = measuredPeak(downSamples, isDone ? liveDown : null);
  const peakUp = measuredPeak(upSamples, isDone ? liveUp : null);
  const gaugeStatusText =
    stage === "down" ? tr("下载测速中…") : stage === "up" ? tr("上传测速中…") : stage === "ping" ? tr("探测延迟中…") : tr("准备中…");
  const resolvedMatch = phaseText.startsWith(tr("已完成")) ? phaseText.match(/\((.+)\)\s*$/) : null;
  const resolvedTargetLabel = resolvedMatch ? resolvedMatch[1].trim() : "";
  const resolvedLeafLabel = resolvedTargetLabel.includes("→")
    ? (resolvedTargetLabel.split("→").pop()?.trim() || resolvedTargetLabel)
    : resolvedTargetLabel;
  const rawPartialPhase = isDone && !phaseText.startsWith(tr("已完成")) ? phaseText.trim() : "";
  const rawDoneError = isDone ? (errorMsg ?? "").trim() : "";
  const hasUnsavedNotice = rawDoneError.includes(tr("未写入测速历史"));
  const strippedDoneError = rawDoneError.replace(tr("（未写入测速历史）"), "").trim();
  const partialHead = [rawPartialPhase, hasUnsavedNotice ? tr("未写入测速历史") : ""].filter(Boolean).join(tr("，"));
  const partialDoneText = isDone ? [partialHead, strippedDoneError].filter(Boolean).join(tr("：")) : "";
  const partialDoneTitle = isDone ? [rawPartialPhase, rawDoneError].filter(Boolean).join(tr("：")) : "";

  return (
    <section className="u5-m-card u5-speed-stage !overflow-visible flex flex-col items-center justify-between px-5 pb-6 pt-5 sm:px-0 sm:pb-5 sm:pt-4 lg:!rounded-none lg:!border-0 lg:!bg-transparent lg:!shadow-none">
      {/* Band 1: Fixed-height top readout slot — numbers & single-line meta each have locked height so big digits never shift */}
      <div className="flex h-[88px] w-full max-w-[540px] shrink-0 flex-col items-center justify-start sm:h-[88px]">
        {isIdle ? (
          errorMsg ? (
            <div className="flex h-full items-center justify-center text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-bad)]">
              {errorMsg}
            </div>
          ) : null
        ) : (
          <div className="flex w-full flex-col items-center">
            <div className="grid h-[58px] w-full max-w-[340px] grid-cols-2 items-center gap-6 text-center">
              <div className="flex flex-col items-center">
                <span className="text-[length:var(--u5-fs-xs)] font-medium text-[var(--u5-ink-3)]">
                  <span className="mr-1 text-[var(--rate-up)] opacity-85">↑</span>{tr("上传 Mbps")}
                </span>
                <span
                  className={`u5-mono mt-0.5 text-[26px] font-light leading-tight tracking-[-0.025em] text-[var(--u5-ink)] sm:text-[30px] ${
                    !isDone && shownUp == null ? "text-[var(--u5-ink-3)] opacity-50" : ""
                  }`}
                >
                  {fmtSpeedDigits(shownUp)}
                </span>
              </div>
              <div className="flex flex-col items-center">
                <span className="text-[length:var(--u5-fs-xs)] font-medium text-[var(--u5-ink-3)]">
                  <span className="mr-1 text-[var(--rate-down)] opacity-85">↓</span>{tr("下载 Mbps")}
                </span>
                <span
                  className={`u5-mono mt-0.5 text-[26px] font-light leading-tight tracking-[-0.025em] text-[var(--u5-ink)] sm:text-[30px] ${
                    !isDone && shownDown == null ? "text-[var(--u5-ink-3)] opacity-50" : ""
                  }`}
                >
                  {/* The downstream half is measured on one public-mirror stream, so it is a floor. */}
                  {isDone && downLowerBound && (
                    <span className="mr-0.5 align-top text-[length:var(--u5-fs-md)] font-normal text-[var(--u5-ink-3)]">≥</span>
                  )}
                  {fmtSpeedDigits(shownDown)}
                </span>
              </div>
            </div>
            <div className="u5-mono mt-1.5 flex h-5 w-full items-center justify-center gap-x-3 overflow-hidden whitespace-nowrap text-center text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
              {isDone ? (
                partialDoneText ? (
                  <>
                    <span className="shrink-0">{tr("延迟 {0}", livePing != null ? `${livePing.toFixed(1)} ms` : "—")}</span>
                    <span role="alert" className="min-w-0 truncate text-[var(--u5-bad)]" title={partialDoneTitle}>
                      {partialDoneText}
                    </span>
                  </>
                ) : (
                  <>
                    <span className="shrink-0">{tr("延迟 {0}", livePing != null ? `${livePing.toFixed(1)} ms` : "—")}</span>
                    {liveJitter != null && liveJitter > 0 && <span className="shrink-0">{tr("抖动 {0} ms", liveJitter.toFixed(1))}</span>}
                    {bufferbloatGrade && (
                      <span className="shrink-0">
                        {tr("缓冲膨胀")}{" "}<strong className={`font-semibold ${gradeTone(bufferbloatGrade)}`}>{bufferbloatGrade}</strong>
                      </span>
                    )}
                    {mode === "proxy" && resolvedLeafLabel && (
                      <span className="min-w-0 truncate text-[var(--u5-ink-2)]" title={resolvedTargetLabel}>
                        {resolvedLeafLabel}
                      </span>
                    )}
                  </>
                )
              ) : (
                <>
                  {livePing != null && <span className="shrink-0">{tr("延迟 {0} ms", livePing.toFixed(1))}</span>}
                  {phaseText && (
                    <span className="min-w-0 truncate" title={phaseText}>
                      {phaseText}
                    </span>
                  )}
                  {errorMsg && <span className="min-w-0 truncate text-[var(--u5-bad)]">{errorMsg}</span>}
                </>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Band 2: Fixed-height center visual slot (GO ring / ST Gauge / Centered GO + compact trend curve) */}
      <div className="flex h-[244px] w-full max-w-[540px] shrink-0 flex-col items-center justify-center sm:h-[268px]">
        {isIdle ? (
          <button
            type="button"
            onClick={onStart}
            aria-label={tr("开始测速")}
            className="u5-go-ring h-[168px] w-[168px] sm:h-[184px] sm:w-[184px]"
          >
            <span className="text-[length:var(--u5-fs-hero)] font-semibold leading-none tracking-[0.06em] text-[var(--u5-ink)] sm:text-[length:var(--u5-fs-hero-lg)]">
              GO
            </span>
            <span className="mt-2 text-[length:var(--u5-fs-sm)] font-normal text-[var(--u5-ink-3)]">{tr("开始测速")}</span>
          </button>
        ) : isDone ? (
          <div className="flex w-full flex-col items-center gap-5 sm:gap-6">
            <button
              type="button"
              onClick={onStart}
              aria-label={tr("开始测速")}
              className="u5-go-ring u5-go-ring-sm h-[84px] w-[84px] shrink-0 sm:h-[92px] sm:w-[92px]"
            >
              <span className="text-[20px] font-semibold leading-none tracking-[0.06em] text-[var(--u5-ink)] sm:text-[22px]">
                GO
              </span>
              <span className="mt-1 text-[length:var(--u5-fs-xs)] font-normal text-[var(--u5-ink-3)]">{tr("再测")}</span>
            </button>

            {hasCurveData ? (
              <div className="w-full max-w-[480px]">
                <SpeedProcessCurve
                  downSeries={downSamples.map((s) => s.mbps)}
                  upSeries={upSamples.map((s) => s.mbps)}
                  peakDown={peakDown}
                  peakUp={peakUp}
                  height={98}
                />
              </div>
            ) : (
              <div className="text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
                {resolvedTargetLabel || targetMeta.title}
              </div>
            )}
          </div>
        ) : (
          <div className="flex w-full flex-col items-center gap-2">
            <UniFiSpeedGauge valueMbps={isLivePhase ? smoothedActive : valueMbps} mode={mode} stage={stage} statusText={gaugeStatusText} />
            <button
              type="button"
              onClick={onStop}
              className="u5-btn u5-btn-secondary"
            >
              <Square size={10} variant="fill" className="text-[var(--u5-bad)] opacity-75" />
              <span>{tr("停止测速")}</span>
            </button>
          </div>
        )}
      </div>

      {/* Band 3: Fixed bottom route & selector bar (never shifts across Idle / Running / Done) */}
      <div
        ref={targetBarRef}
        className="relative grid h-[110px] w-full max-w-[540px] shrink-0 grid-cols-1 gap-3.5 sm:h-[52px] sm:grid-cols-[1fr_auto_1fr] sm:items-center sm:gap-5"
      >
        <div className="flex min-h-12 min-w-0 items-center gap-3 sm:flex-row-reverse sm:text-right">
          <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full border border-[var(--u5-border)] bg-[var(--u5-surface)] text-[var(--u5-ink-2)]">
            {sourceMeta.icon}
          </div>
          <div className="min-w-0 flex-1">
            <div className="truncate text-[length:var(--u5-fs-md)] font-medium text-[var(--u5-ink)]">{sourceMeta.title}</div>
            <div className="u5-mono mt-0.5 truncate text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{sourceMeta.subtitle}</div>
          </div>
        </div>

        <div aria-hidden="true" className="hidden h-7 w-px bg-[var(--u5-border)] sm:block" />

        <div className="flex min-h-12 min-w-0 items-center gap-3">
          {mode === "proxy" && proxyNodeTree.length > 0 ? (
            <ProxyNodeTreeSelect
              compact={compact}
              tree={proxyNodeTree}
              value={selectedProxyNode}
              onChange={onSelectProxyNode}
              disabled={running}
              icon={<Server size={17} variant="outline" />}
              centeredPopover
              popoverAnchorRef={targetBarRef}
            />
          ) : (
            <>
              <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full border border-[var(--u5-border)] bg-[var(--u5-surface)] text-[var(--u5-ink-2)]">
                <Server size={17} variant="outline" />
              </div>
              <div className="min-w-0 flex-1">
                <div className="truncate text-[length:var(--u5-fs-md)] font-medium text-[var(--u5-ink)]">
                  {isDone && resolvedTargetLabel ? resolvedTargetLabel : targetMeta.title}
                </div>
                <div className="u5-mono mt-0.5 truncate text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{targetMeta.subtitle}</div>
              </div>
            </>
          )}
        </div>
      </div>
    </section>
  );
}
