import { tr } from "../../../i18n/index.ts";
import React, { useEffect, useMemo, useRef, useState } from "react";
import type { ApRadioNode, ChassisSpec, EthernetPort } from "../../../types/network";
import type { FloorplanPresenceSensor, FloorplanSurveyRecord } from "../../../engine/liveAdapter";
import {
  computeDownlinkOffsetDb,
  pointInPolygon,
  type ApCoordsMap,
  type CalibratedBandField,
} from "../../../engine/rfCalibration";
import { StatusPulseDot } from "../../../components/ui/Primitives";
import { HardwareGlyph } from "../../../components/HardwareGlyph";
import { useCompactLayout } from "../../../hooks/useCompactLayout";
import {
  computeStageMetrics,
  formatApLabel,
  formatCompactApLabel,
  mmX,
  mmY,
  rssiGrade,
  rssiToRgba,
  toStageMm,
  type FloorplanLayoutConfig,
  type FloorplanStageMetrics,
  type FloorplanViewMode,
  type HeatBand,
} from "./floorplanCalc";

function FloorplanRoomsLayer({
  layout,
  metrics,
  presenceByRoom,
}: {
  layout: FloorplanLayoutConfig;
  metrics: FloorplanStageMetrics;
  presenceByRoom: Record<string, FloorplanPresenceSensor>;
}) {
  const outlinePts = layout.outline.map(([x, y]) => `${mmX(x, metrics)},${mmY(y, metrics)}`).join(" ");
  return (
    <svg viewBox={`0 0 ${metrics.vbW} ${metrics.vbH}`} className="h-full w-full">
      <defs>
        <pattern id="cad-grid-v2" width="21" height="21" patternUnits="userSpaceOnUse">
          <path d="M 21 0 L 0 0 0 21" fill="none" stroke="var(--u5-hairline)" strokeWidth="0.45" />
        </pattern>
      </defs>
      <rect width={metrics.vbW} height={metrics.vbH} rx="6" fill="url(#cad-grid-v2)" />
      <polygon points={outlinePts} fill="var(--u5-surface)" stroke="var(--u5-hairline)" strokeWidth="1" />

      {layout.rooms.map((r) => {
        const pts = r.poly.map(([x, y]) => `${mmX(x, metrics)},${mmY(y, metrics)}`).join(" ");
        const occ = presenceByRoom[r.id]?.occupied;
        const fill = occ
          ? "rgba(16, 185, 129, 0.20)"
          : r.tint === "wet"
            ? "rgba(56, 189, 248, 0.09)"
            : r.tint === "balcony"
              ? "rgba(148, 163, 184, 0.09)"
              : r.tint === "hall"
                ? "rgba(148, 163, 184, 0.06)"
                : "var(--u5-surface)";
        return (
          <polygon
            key={r.id}
            points={pts}
            fill={fill}
            stroke={occ ? "var(--u5-ok)" : "none"}
            strokeWidth={occ ? 1.4 : 0}
            strokeDasharray={occ ? "4 2" : undefined}
          />
        );
      })}
    </svg>
  );
}

function FloorplanWallsLayer({
  layout,
  metrics,
  presenceByRoom,
  compact,
}: {
  layout: FloorplanLayoutConfig;
  metrics: FloorplanStageMetrics;
  presenceByRoom: Record<string, FloorplanPresenceSensor>;
  compact: boolean;
}) {
  return (
    <svg viewBox={`0 0 ${metrics.vbW} ${metrics.vbH}`} className="pointer-events-none absolute inset-0 h-full w-full">
      {layout.walls
        .filter((w) => w.kind === "glass")
        .map((w, i) => (
          <g key={`g-${i}`}>
            <line
              x1={mmX(w.x1, metrics)}
              y1={mmY(w.y1, metrics)}
              x2={mmX(w.x2, metrics)}
              y2={mmY(w.y2, metrics)}
              stroke="var(--u5-surface)"
              strokeWidth={4.8}
              strokeLinecap="butt"
            />
            <line
              x1={mmX(w.x1, metrics)}
              y1={mmY(w.y1, metrics)}
              x2={mmX(w.x2, metrics)}
              y2={mmY(w.y2, metrics)}
              stroke="var(--u5-blue)"
              strokeOpacity="0.65"
              strokeWidth={2.2}
              strokeLinecap="butt"
            />
          </g>
        ))}

      {layout.walls
        .filter((w) => w.kind === "partition")
        .map((w, i) => (
          <line
            key={`p-${i}`}
            x1={mmX(w.x1, metrics)}
            y1={mmY(w.y1, metrics)}
            x2={mmX(w.x2, metrics)}
            y2={mmY(w.y2, metrics)}
            stroke="var(--u5-ink-3)"
            strokeWidth={3.2}
            strokeLinecap="square"
          />
        ))}

      {layout.walls
        .filter((w) => w.kind === "exterior")
        .map((w, i) => (
          <line
            key={`ext-${i}`}
            x1={mmX(w.x1, metrics)}
            y1={mmY(w.y1, metrics)}
            x2={mmX(w.x2, metrics)}
            y2={mmY(w.y2, metrics)}
            stroke="var(--u5-ink-2)"
            strokeWidth={7.2}
            strokeLinecap="square"
          />
        ))}

      {layout.walls
        .filter((w) => w.kind === "load-bearing")
        .map((w, i) => (
          <line
            key={`lb-${i}`}
            x1={mmX(w.x1, metrics)}
            y1={mmY(w.y1, metrics)}
            x2={mmX(w.x2, metrics)}
            y2={mmY(w.y2, metrics)}
            stroke="var(--u5-ink)"
            strokeWidth={7.2}
            strokeLinecap="square"
          />
        ))}

      {layout.rooms.map((r) => {
        const sensor = presenceByRoom[r.id];
        const lx = mmX(r.labelPos[0], metrics);
        const ly = mmY(r.labelPos[1], metrics);
        return (
          <g key={r.id}>
            <text
              x={lx}
              y={ly}
              textAnchor="middle"
              fill="var(--u5-ink)"
              stroke="var(--u5-surface)"
              strokeWidth={compact ? "2.1" : "1.8"}
              strokeLinejoin="round"
              paintOrder="stroke"
              fontSize={compact ? "17" : "13"}
              fontWeight="700"
            >
              {r.name}
            </text>
            {!compact && r.area && (
              <text
                x={lx}
                y={ly + 14}
                textAnchor="middle"
                fill="var(--u5-ink-2)"
                stroke="var(--u5-surface)"
                strokeWidth="1.5"
                strokeLinejoin="round"
                paintOrder="stroke"
                fontSize="11"
                fontFamily="JetBrains Mono, monospace"
              >
                {r.area}
              </text>
            )}
            {sensor &&
              (sensor.occupied ? (
                <g transform={`translate(${lx}, ${ly + (compact ? 20 : r.area ? 27 : 16)})`}>
                  <rect x="-22" y="-8.5" width="44" height="16" rx="8" fill="var(--u5-ok)" />
                  <circle cx="-12" cy="-0.5" r="2.4" fill="var(--u5-surface)" />
                  <text x="4" y="3.5" textAnchor="middle" fill="var(--u5-surface)" fontSize="11" fontWeight="700">
                    {tr("有人")}
                  </text>
                </g>
              ) : (
                <circle
                  cx={lx + (compact ? 24 : 18)}
                  cy={ly - 4}
                  r="2.6"
                  fill="var(--u5-ink-3)"
                  stroke="var(--u5-surface)"
                  strokeWidth="1.2"
                />
              ))}
          </g>
        );
      })}
    </svg>
  );
}

export function FloorplanSvgCanvas({
  layout,
  metrics,
  ports,
  chassis,
  apNodes,
  primaryApId,
  pins,
  heatBand,
  viewMode,
  field5g,
  field24g,
  presenceByRoom,
  activeSurveys,
  capturingAt,
  savedNotice,
  footer,
  onPinsChange,
  onPinsCommit,
  onCapturePoint,
  onRemoveSurvey,
}: {
  layout: FloorplanLayoutConfig;
  metrics: FloorplanStageMetrics;
  ports: EthernetPort[];
  chassis?: ChassisSpec;
  apNodes: ApRadioNode[];
  primaryApId?: string;
  pins: ApCoordsMap;
  heatBand: HeatBand;
  viewMode: FloorplanViewMode;
  field5g: CalibratedBandField;
  field24g: CalibratedBandField;
  presenceByRoom: Record<string, FloorplanPresenceSensor>;
  activeSurveys: FloorplanSurveyRecord[];
  capturingAt: { x: number; y: number } | null;
  savedNotice: string | null;
  footer?: React.ReactNode;
  onPinsChange: (next: ApCoordsMap) => void;
  onPinsCommit: (next: ApCoordsMap) => void;
  onCapturePoint: (pt: { x: number; y: number }) => void;
  onRemoveSurvey: (id: string, e: React.MouseEvent) => void;
}) {
  const compact = useCompactLayout();
  const stageRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const pinsRef = useRef(pins);
  pinsRef.current = pins;
  const [draggingApId, setDraggingApId] = useState<string | null>(null);
  const [probe, setProbe] = useState<{ x: number; y: number } | null>(null);

  const activeField = heatBand === "off" ? null : heatBand === "5g" ? field5g : field24g;

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext("2d");
    if (!ctx) return;

    const stageMetrics = computeStageMetrics(layout);
    const cw = 210;
    const ch = Math.max(80, Math.round((cw * stageMetrics.vbH) / stageMetrics.vbW));
    canvas.width = cw;
    canvas.height = ch;
    ctx.clearRect(0, 0, cw, ch);
    if (heatBand === "off" || !activeField || !activeField.evalPoint(0, 0, true).bestAp) return;

    const img = ctx.createImageData(cw, ch);
    const data = img.data;

    for (let gy = 0; gy < ch; gy++) {
      const yMm = ((gy / ch) * stageMetrics.vbH - stageMetrics.padY) / stageMetrics.scale;
      for (let gx = 0; gx < cw; gx++) {
        const xMm = ((gx / cw) * stageMetrics.vbW - stageMetrics.padX) / stageMetrics.scale;
        const sample = activeField.evalPoint(xMm, yMm, true);
        const [r, g, b, a] = rssiToRgba(sample.rssiDbm);
        const idx = (gy * cw + gx) * 4;
        data[idx] = r;
        data[idx + 1] = g;
        data[idx + 2] = b;
        data[idx + 3] = a;
      }
    }

    const off = document.createElement("canvas");
    off.width = cw;
    off.height = ch;
    const offCtx = off.getContext("2d");
    if (!offCtx) return;
    offCtx.putImageData(img, 0, 0);

    ctx.save();
    ctx.beginPath();
    layout.outline.forEach(([x, y], i) => {
      const px = (mmX(x, stageMetrics) / stageMetrics.vbW) * cw;
      const py = (mmY(y, stageMetrics) / stageMetrics.vbH) * ch;
      if (i === 0) ctx.moveTo(px, py);
      else ctx.lineTo(px, py);
    });
    ctx.closePath();
    ctx.clip();
    ctx.imageSmoothingEnabled = true;
    ctx.filter = "blur(3px)";
    ctx.drawImage(off, 0, 0);
    ctx.filter = "none";
    ctx.restore();
  }, [layout, heatBand, activeField]);

  const probeInfo = useMemo(() => {
    if (!probe || apNodes.length === 0) return null;
    return {
      s5: field5g.evalPoint(probe.x, probe.y, true),
      s24: field24g.evalPoint(probe.x, probe.y, true),
    };
  }, [probe, apNodes.length, field5g, field24g]);

  const handlePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const rect = stageRef.current?.getBoundingClientRect();
    if (!rect) return;
    const pt = toStageMm(rect, e.clientX, e.clientY, metrics);
    if (draggingApId) {
      e.preventDefault();
      const next: ApCoordsMap = { ...pinsRef.current, [draggingApId]: pt };
      pinsRef.current = next;
      onPinsChange(next);
    } else {
      setProbe(pt);
    }
  };

  const finishDrag = () => {
    if (!draggingApId) return;
    setDraggingApId(null);
    onPinsCommit(pinsRef.current);
  };

  const handleStageClick = (e: React.MouseEvent<HTMLDivElement>) => {
    if (viewMode !== "survey" || draggingApId || capturingAt) return;
    const rect = stageRef.current?.getBoundingClientRect();
    if (!rect) return;
    const pt = toStageMm(rect, e.clientX, e.clientY, metrics);
    if (!pointInPolygon(pt.x, pt.y, layout.outline)) return;
    onCapturePoint(pt);
  };

  return (
    <section className="ui-panel relative flex flex-col overflow-hidden lg:col-span-7 lg:self-start">
      {(probeInfo || savedNotice) && (
        <div className="pointer-events-none absolute right-3 top-3 z-10 flex items-center gap-1.5">
          {savedNotice && (
            <span className="rounded-full bg-[var(--u5-ok-soft)] px-2.5 py-0.5 text-[length:var(--u5-fs-xs)] font-medium text-[var(--u5-ok)] backdrop-blur-xs">
              {savedNotice}
            </span>
          )}
          {probeInfo && (
            <div className="inline-flex items-center gap-2 whitespace-nowrap rounded-full border border-[var(--u5-hairline)] bg-[var(--u5-surface)]/92 px-2.5 py-0.5 u5-mono text-[length:var(--u5-fs-xs)] shadow-xs backdrop-blur-xs">
              <span className={rssiGrade(probeInfo.s5.rssiDbm).cls}>5G {probeInfo.s5.rssiDbm}</span>
              <span className="text-[var(--u5-ink-3)]">/</span>
              <span className={rssiGrade(probeInfo.s24.rssiDbm).cls}>2.4G {probeInfo.s24.rssiDbm} dBm</span>
            </div>
          )}
        </div>
      )}

      <div className="flex flex-1 items-center justify-center bg-[var(--u5-surface)] p-2 sm:p-4">
        <div
          ref={stageRef}
          onClick={handleStageClick}
          onPointerMove={handlePointerMove}
          onPointerUp={finishDrag}
          onPointerCancel={finishDrag}
          onPointerLeave={() => {
            if (!draggingApId) setProbe(null);
          }}
          style={{ aspectRatio: `${metrics.vbW} / ${metrics.vbH}` }}
          className={`relative w-full max-w-[530px] select-none touch-pan-y ${viewMode === "survey" ? "cursor-crosshair" : ""}`}
        >
          <FloorplanRoomsLayer layout={layout} metrics={metrics} presenceByRoom={presenceByRoom} />
          <canvas ref={canvasRef} className="pointer-events-none absolute inset-0 h-full w-full" />
          <FloorplanWallsLayer layout={layout} metrics={metrics} presenceByRoom={presenceByRoom} compact={compact} />

          {viewMode === "survey" &&
            activeSurveys.map((sv) => {
              const bandKey = sv.band === "2.4g" ? "2.4g" : "5g";
              const dlEst = Math.max(-95, Math.min(-28, sv.rssiDbm + computeDownlinkOffsetDb(sv.txPowerDbm, bandKey)));
              const grade = rssiGrade(dlEst);
              return (
                <button
                  key={sv.id}
                  type="button"
                  onClick={(e) => onRemoveSurvey(sv.id, e)}
                  title={tr("{0} {1} {2} dBm（点击删除）", sv.clientName, bandKey.toUpperCase(), dlEst)}
                  style={{
                    left: `${(mmX(sv.xMm, metrics) / metrics.vbW) * 100}%`,
                    top: `${(mmY(sv.yMm, metrics) / metrics.vbH) * 100}%`,
                  }}
                  className={`absolute flex h-5 min-w-5 -translate-x-1/2 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full border border-white/90 px-1 u5-mono text-[length:var(--u5-fs-xs)] font-bold text-white shadow-xs transition-transform hover:scale-115 hover:bg-[var(--u5-bad)] ${grade.dotBg}`}
                >
                  {dlEst}
                </button>
              );
            })}

          {capturingAt && (
            <div
              style={{
                left: `${(mmX(capturingAt.x, metrics) / metrics.vbW) * 100}%`,
                top: `${(mmY(capturingAt.y, metrics) / metrics.vbH) * 100}%`,
              }}
              className="pointer-events-none absolute h-6 w-6 -translate-x-1/2 -translate-y-1/2 animate-ping rounded-full bg-[var(--u5-blue)]/50"
            />
          )}

          {layout.gatewayPin && (() => {
            const gwPctX = (mmX(layout.gatewayPin.x, metrics) / metrics.vbW) * 100;
            const gwPctY = (mmY(layout.gatewayPin.y, metrics) / metrics.vbH) * 100;
            const gwAlignCls =
              gwPctX > 72
                ? "right-1 translate-x-0"
                : gwPctX < 28
                  ? "left-1 translate-x-0"
                  : "left-1/2 -translate-x-1/2";
            const gwPosCls = gwPctY > 78 ? "bottom-[calc(50%+18px)]" : "top-[calc(50%+18px)]";
            return (
              <div
                title={tr("网关")}
                style={{
                  left: `${gwPctX}%`,
                  top: `${gwPctY}%`,
                }}
                className="pointer-events-none absolute flex h-10 w-10 -translate-x-1/2 -translate-y-1/2 items-center justify-center"
              >
                <div className="drop-shadow-[0_3px_6px_rgba(15,23,42,0.32)]">
                  <HardwareGlyph kind="gateway" size="sm" ports={ports} chassis={chassis} />
                </div>
                <span
                  className={`absolute ${gwAlignCls} ${gwPosCls} inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-[var(--u5-hairline)] bg-[var(--u5-surface)]/95 px-1.5 py-0.5 text-[length:var(--u5-fs-xs)] font-semibold text-[var(--u5-ink)] shadow-xs`}
                >
                  <span>{tr("主路由")}</span>
                  <StatusPulseDot tone="green" size="xs" />
                </span>
              </div>
            );
          })()}

          {apNodes.map((ap, idx) => {
            const coord = pins[ap.id];
            if (!coord) return null;
            const fullLabel = formatApLabel(ap);
            const label = compact ? formatCompactApLabel(ap) : fullLabel;
            const isPrimary = primaryApId ? ap.id === primaryApId : idx === 0;
            const pctX = (mmX(coord.x, metrics) / metrics.vbW) * 100;
            const pctY = (mmY(coord.y, metrics) / metrics.vbH) * 100;
            const badgeAlignCls =
              pctX > 66
                ? "right-1 translate-x-0"
                : pctX < 34
                  ? "left-1 translate-x-0"
                  : "left-1/2 -translate-x-1/2";
            const badgePosCls = (compact ? pctY > 76 : pctY > 82)
              ? "bottom-[calc(50%+18px)]"
              : "top-[calc(50%+18px)]";
            return (
              <button
                key={ap.id}
                type="button"
                title={tr("拖动微调 {0} 位置", fullLabel)}
                onPointerDown={(e) => {
                  e.preventDefault();
                  e.stopPropagation();
                  stageRef.current?.setPointerCapture(e.pointerId);
                  setDraggingApId(ap.id);
                }}
                style={{
                  left: `${pctX}%`,
                  top: `${pctY}%`,
                }}
                className="group absolute flex h-12 w-12 -translate-x-1/2 -translate-y-1/2 touch-none cursor-grab items-center justify-center active:cursor-grabbing"
              >
                <span className="flex items-center justify-center transition-transform group-hover:scale-110">
                  <HardwareGlyph kind={isPrimary ? "ap" : "mesh"} size="sm" />
                </span>
                <span
                  className={`pointer-events-none absolute ${badgeAlignCls} ${badgePosCls} inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-[var(--u5-hairline)] bg-[var(--u5-surface)]/95 text-[length:var(--u5-fs-xs)] font-semibold text-[var(--u5-ink)] shadow-xs ${
                    compact ? "max-w-[96px] px-1.5 py-0.5" : "px-2 py-0.5"
                  }`}
                >
                  <span className="truncate">{label}</span>
                  <StatusPulseDot tone={ap.online ? "green" : "muted"} size="xs" />
                </span>
              </button>
            );
          })}
        </div>
      </div>
      {footer}
    </section>
  );
}
