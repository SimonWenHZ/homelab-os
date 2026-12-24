import { memo, useId, type ReactNode } from "react";
import type { ChassisPort, ChassisSpec, EthernetPort, HardwareIOTelemetry } from "../types/network";
import { HDMI_H, HDMI_PATHS, HDMI_W } from "./hdmiWordmark";

// Geometry lives in millimetres of the real case: a panel viewBox is its own width and
// height, the lid is the inset lid area, so every glyph is measured instead of stretched.

const caption = (text: string, y: number, size = 2.2) => (
  <text y={y} fontSize={size} fill="#c9ccd1" letterSpacing="0.28" textAnchor="middle">
    {text}
  </text>
);

// A lid is not a rounded rectangle here: the four vertical edges are cut into eight flat
// facets each, so the plan outline has to be built from those very vertices — four straight
// sides plus four eight-facet corners — or its corners bulge up to 0.9 mm over the flanks.
const planOutline = (w: number, d: number, r: number, facets = 8) => {
  const step = Math.PI / 2 / facets;
  const corners: Array<[number, number, number]> = [
    [w - r, r, -Math.PI / 2],
    [w - r, d - r, 0],
    [r, d - r, Math.PI / 2],
    [r, r, Math.PI],
  ];
  let path = `M${r} 0`;
  for (const [cx, cy, from] of corners) {
    for (let i = 1; i <= facets; i += 1) {
      const a = from + i * step;
      path += `L${(cx + r * Math.cos(a)).toFixed(3)} ${(cy + r * Math.sin(a)).toFixed(3)}`;
    }
  }
  return `${path}Z`;
};

// Silkscreen is printed in panel millimetres, one pass over every opening, so the marks
// sit clear of the shells instead of being squeezed into each port's own 18-unit box.
const silk = "#b6bcc4";

const glyphInk = { fill: "none", stroke: "#8a8f98", strokeWidth: 0.28, strokeLinecap: "round" as const };

/** Engraved microphone: capsule, cradle arc and foot, printed under the hole. */
function MicGlyph({ y }: { y: number }) {
  return (
    <g transform={`translate(0 ${y})`} {...glyphInk}>
      <rect x={-0.413} y={-0.9} width={0.827} height={1.6} rx={0.413} />
      <path d="M-0.9 -0.1A0.9 0.9 0 0 0 0.9 -0.1" />
      <path d="M0 0.8V1.3M-0.467 1.3H0.467" />
    </g>
  );
}

/** Engraved headphones: headband arc with a cup on each side. */
function HeadphoneGlyph({ y }: { y: number }) {
  return (
    <g transform={`translate(0 ${y})`} {...glyphInk}>
      <path d="M-0.867 0.233V-0.233A0.867 0.867 0 0 1 0.867 -0.233V0.233" />
      <rect x={-1.187} y={-0.033} width={0.52} height={0.867} rx={0.227} />
      <rect x={0.667} y={-0.033} width={0.52} height={0.867} rx={0.227} />
    </g>
  );
}

// DisplayPort's own single-letter art, in the units it was drawn in. The ring prints in silk
// and the P is knocked out of it, so the letter reads as panel colour and its counter as silk;
// the ring's bottom stops at the P's stem, exactly like the print on the machine's back.
const DP_W = 1.43;
const DP_H = 1.7;
const DP_UNIT_W = 1150;
const DP_UNIT_H = 1100;

function DpMark() {
  return (
    <g transform={`scale(${DP_W / DP_UNIT_W} ${DP_H / DP_UNIT_H})`} fill={silk}>
      <path fillRule="evenodd" d="M74.8 74.8H600A475.2 475.2 0 0 1 600 1025.2H74.8ZM224.5 224.5H600A325.5 325.5 0 0 1 600 875.5H349V1025.2H224.5Z" />
      <path d="M349 349H600A201 201 0 0 1 600 751H349Z" />
    </g>
  );
}

/** The official HDMI wordmark, outlined, so the letters are the real shape and not a font guess. */
function HdmiMark() {
  return (
    <g fill={silk}>
      {HDMI_PATHS.map((d, i) => <path key={i} d={d} />)}
    </g>
  );
}

/** One node on top over two nodes below; the bar spans the two lower squares exactly. */
function NetGlyph() {
  const box = { fill: silk };
  return (
    <>
      <rect x={-0.575} y={-3.35} width={1.15} height={1.15} rx={0.1} {...box} />
      <rect x={-0.11} y={-2.25} width={0.22} height={0.45} {...box} />
      <rect x={-1.7} y={-1.85} width={3.4} height={0.22} {...box} />
      <rect x={-1.11} y={-1.68} width={0.22} height={0.5} {...box} />
      <rect x={0.89} y={-1.68} width={0.22} height={0.5} {...box} />
      <rect x={-1.7} y={-1.2} width={1.15} height={1.15} rx={0.1} {...box} />
      <rect x={0.55} y={-1.2} width={1.15} height={1.15} rx={0.1} {...box} />
    </>
  );
}

/** Centre pin is + (solid dot, left), barrel is - (open ring, right). */
function DcMark() {
  return (
    <>
      <circle cx={-1.5} cy={0} r={0.32} fill={silk} />
      <rect x={-1.15} y={-0.11} width={2.1} height={0.22} fill={silk} />
      <circle cx={1.3} cy={0} r={0.45} fill="none" stroke={silk} strokeWidth={0.2} />
    </>
  );
}

/**
 * Prints whatever the opening carries, one hairline grey pass, in panel millimetres.
 * Every mark is centred on one printed line, so the row reads as a single strip of print.
 */
function SilkMark({ p }: { p: ChassisPort }) {
  const line = p.y + 9.6;
  switch (p.kind) {
    case "dp":
      return <g transform={`translate(${p.x - DP_W / 2} ${line - DP_H / 2})`}><DpMark /></g>;
    case "hdmi":
      return <g transform={`translate(${p.x - HDMI_W / 2} ${line - HDMI_H / 2})`}><HdmiMark /></g>;
    case "rj45":
      return <g transform={`translate(${p.x} ${line + 1.7})`}><NetGlyph /></g>;
    case "dc":
      return <g transform={`translate(${p.x - 4.0} ${line})`}><DcMark /></g>;
    case "reset":
      return <path d={`M${p.x - 0.95} ${line + 0.48}A0.95 0.95 0 0 1 ${p.x + 0.95} ${line + 0.48}`}
        fill="none" stroke={silk} strokeWidth={0.34} />;
    default:
      return null;
  }
}

function UsbShell({ blue, active }: { blue: boolean; active?: boolean }) {
  return (
    <>
      <rect x={-7} y={-3.3} width={14} height={6.6} rx={0.7} fill="#090a0c" stroke="#5f6267" strokeWidth={0.35} />
      <rect x={-6.2} y={-2.6} width={12.4} height={5.2} rx={0.35} fill="#101114" />
      <rect x={-5.9} y={-1.5} width={11.8} height={2.8} rx={0.2}
        fill={blue ? "#0d6fce" : "#1b1c1f"} stroke={blue ? "#3fa4ef" : "#3c3e42"} strokeWidth={0.18} />
      {[0, 1, 2, 3].map((i) => (
        <rect key={i} x={-4.6 + i * 2.6} y={-0.9} width={1.2} height={1.1} rx={0.15} fill="#c9a24a" opacity={0.75} />
      ))}
      {active && <rect x={-7} y={-3.3} width={14} height={6.6} rx={0.7} fill="none" stroke="#52e6ff" strokeWidth={0.5} />}
    </>
  );
}

function Rj45({ port, online }: { port?: EthernetPort; online: boolean }) {
  const up = online && !!port && port.status.startsWith("up");
  const fast = (port?.speedMbps ?? 0) >= 2500;
  const fastColor = fast ? "#46e3fc" : "#e8c34a";
  return (
    <>
      <rect x={-8} y={-6.8} width={16} height={13.6} rx={0.5} fill="#c8cbcf" stroke="#6d7075" strokeWidth={0.3} />
      <rect x={-6.6} y={-5.4} width={13.2} height={10.6} rx={0.35} fill="#0b0c0e" />
      {Array.from({ length: 8 }, (_, i) => (
        <rect key={i} x={-5.6 + i * 1.45} y={-2.2} width={0.62} height={4.4} rx={0.12} fill="#c9a24a" />
      ))}
      <rect x={-5.9} y={-5.1} width={2.3} height={1.5} rx={0.2} fill={up ? "#35d06a" : "#12331f"} />
      <rect x={3.6} y={-5.1} width={2.3} height={1.5} rx={0.2} fill={up ? fastColor : "#2a2a18"} />
    </>
  );
}

function Port({ p, io, ports, online, still }: {
  p: ChassisPort;
  io?: HardwareIOTelemetry;
  ports: EthernetPort[];
  online: boolean;
  still?: boolean;
}) {
  const eth = p.kind === "rj45" ? ports.find((x) => x.id.toUpperCase() === p.id.toUpperCase()) : undefined;
  const usbIndex = Number(p.id.match(/(\d+)\s*$/)?.[1] ?? "0") - 1;
  const usbSlot = p.kind === "usb3" ? io?.usb3Slots?.[usbIndex] : p.kind === "usb2" ? io?.usb2Slots?.[usbIndex] : undefined;
  const busy = (io?.diskActiveMBs ?? 0) > 0;
  switch (p.kind) {
    case "usb3":
    case "usb2":
      return (
        <>
          <UsbShell blue={p.kind === "usb3"} active={usbSlot?.state === "connected"} />
          {caption("SS⚡", 8.9, 1.8)}
        </>
      );
    case "power":
      return (
        <>
          <circle r={3.75} fill="#141518" stroke="#4f5257" strokeWidth={0.35} />
          {/* The key face stays dark; the light is one blue power glyph (open top + stem),
              never a ring plus a symbol, so nothing looks stacked in two layers. */}
          <circle r={3.05} fill="url(#bk-head)" />
          <path d="M0 -2.95V-1.15M-1.478 -1.762A2.3 2.3 0 1 0 1.478 -1.762"
            stroke={online ? "#3fc8ff" : "#5c6064"} fill="none" strokeWidth={0.62} strokeLinecap="round"
            style={online ? { filter: "drop-shadow(0 0 1.2px #3fc8ff)" } : undefined} />
        </>
      );
    case "hdd":
      return (
        <>
          <circle r={0.85} fill="#1a0a0a" stroke="#3a1f1f" strokeWidth={0.12} />
          <circle r={0.62} fill={busy ? "#ff3b30" : "#3a1412"} />
          {busy && !still && <circle r={1.5} fill="#ff3b30" opacity={0.35} className="bk-pulse" />}
        </>
      );
    case "mic":
      return (
        <>
          <circle r={0.72} fill="#05060a" stroke="#4a4d52" strokeWidth={0.2} />
          <MicGlyph y={3.1} />
        </>
      );
    case "rj45":
      return (
        <>
          <Rj45 port={eth} online={online} />
        </>
      );
    case "dp":
      return (
        <>
          {/* 17.4 x 6.1 mm off the rear render: 45 degree cut at the bottom left, small radius top
              left, and a square right end with 1 mm corners — not the half-round the DP shell has. */}
          <path d="M-8.0 -3.05H7.8A1.0 1.0 0 0 1 8.8 -2.05V2.05A1.0 1.0 0 0 1 7.8 3.05H-6.1L-8.6 0.55V-2.45A0.6 0.6 0 0 1 -8.0 -3.05Z"
            fill="#08090b" stroke="#a7acb1" strokeWidth={0.32} />
          <rect x={-6.9} y={-1.45} width={11.8} height={2.3} fill="#131417" />
        </>
      );
    case "hdmi":
      return (
        <>
          {/* 14.6 x 5.4 mm: full width across the top, sides run down then chamfer in to 10.2 mm. */}
          <path d="M-6.6 -2.7H6.6A0.7 0.7 0 0 1 7.3 -2.0V0.5L5.1 2.7H-5.1L-7.3 0.5V-2.0A0.7 0.7 0 0 1 -6.6 -2.7Z"
            fill="#08090b" stroke="#a7acb1" strokeWidth={0.32} />
          <rect x={-5.4} y={-1.2} width={10.8} height={2} fill="#131417" />
        </>
      );
    case "dc":
      return (
        <>
          <circle r={2.25} fill="#111214" stroke="#7a7d82" strokeWidth={0.4} />
          <circle r={1.55} fill="#050608" />
          <circle r={0.42} fill="#c9a24a" />
        </>
      );
    case "reset":
      return (
        <>
          {/* Pinhole the size of the front-panel mic, with the printed arch beneath it. */}
          <circle r={0.72} fill="#05060a" stroke="#4a4d52" strokeWidth={0.2} />
        </>
      );
    case "jack":
      return (
        <>
          <circle r={2.2} fill="#0a0b0d" stroke="#c9b400" strokeWidth={0.85} />
          <circle r={1.15} fill="#050608" />
        </>
      );
    case "tf":
      return (
        <>
          <rect x={-0.7} y={-5.2} width={1.5} height={10.4} rx={0.25} fill="#05060a" stroke="#4a4d52" strokeWidth={0.2} />
          <rect x={-0.4} y={-4.4} width={0.9} height={8.8} rx={0.15} fill="#1b1c1f" />
        </>
      );
    case "console":
    case "sim":
      return (
        <>
          <rect x={-4.6} y={-2.4} width={9.2} height={4.8} rx={0.4} fill="#08090b" stroke="#4d5055" strokeWidth={0.28} />
          {caption(p.label ?? (p.kind === "sim" ? "SIM" : "CONSOLE"), 5.2, 1.9)}
        </>
      );
    default:
      return null;
  }
}

type PanelProps = {
  spec: ChassisSpec;
  front: boolean;
  ports: EthernetPort[];
  io?: HardwareIOTelemetry;
  online: boolean;
  still?: boolean;
  artPrefix?: string;
};

// One connector on its own, for the front-panel chips beside the drawing.
export function SpecPortIcon({ p, ports = [], io, online }: {
  p: ChassisPort;
  ports?: EthernetPort[];
  io?: HardwareIOTelemetry;
  online: boolean;
}) {
  return (
    <svg className="bk-io" viewBox="-9 -7 18 14" aria-hidden="true" fill="#f4f5f6">
      <Port p={p} io={io} ports={ports} online={online} still />
    </svg>
  );
}

export function SpecPanel({ spec, front, ports, io, online, still, artPrefix }: PanelProps) {
  const list = front ? spec.front : spec.rear;
  return (
    <>
      <defs>
        <linearGradient id="spec-face" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#202124" />
          <stop offset="0.12" stopColor="#16171a" />
          <stop offset="1" stopColor="#0c0d0f" />
        </linearGradient>
      </defs>
      <rect x={0} y={0} width={spec.widthMm} height={spec.heightMm} fill="url(#spec-face)" />
      <rect x={0} y={0} width={spec.widthMm} height={0.5} fill="#3a3c40" opacity={0.55} />
      <rect x={0} y={spec.heightMm - 0.45} width={spec.widthMm} height={0.45} fill="#000" opacity={0.5} />
      <g fill="#f4f5f6" fontFamily="Arial, Helvetica, sans-serif" fontWeight="600">
        {list.map((p, i) => (
          <g key={p.id + i} transform={`translate(${p.x} ${p.y})`} className={still ? undefined : "bk-hit"}
            data-port={still ? undefined : p.id}>
            {front && artPrefix ? (
              <g id={`${artPrefix}-${i}`}>
                <Port p={p} io={io} ports={ports} online={online} still={still} />
              </g>
            ) : (
              <Port p={p} io={io} ports={ports} online={online} still={still} />
            )}
          </g>
        ))}
      </g>
      <g fill={silk}>
        {list.map((p, i) => <SilkMark key={`silk-${p.id}-${i}`} p={p} />)}
      </g>
    </>
  );
}

export function SpecLid({ spec }: { spec: ChassisSpec }) {
  const clip = useId();
  // The lid is the whole plan: four straight edges joined by the quarter-cylinder
  // corners, so its outline is the case outline rather than an inset rectangle.
  const w = Math.max(20, spec.widthMm);
  const d = spec.depthMm;
  const r = Math.max(1, Math.min(spec.cornerMm, Math.min(w, d) / 2 - 0.5));
  const outline = planOutline(w, d, r);
  // Measured off the official plan view: rows sit 4.27 mm apart, and each row is a milled
  // capsule holding short perforated clusters that alternate half a step row to row.
  const margin = 1.2;
  const top = 3;
  const bottom = d - 3;
  const pitch = 4.27;
  const rows = Math.max(6, Math.round((bottom - top) / pitch));
  const rowGap = (bottom - top) / rows;
  const grooveH = 2.0;
  const dashW = 3.6;
  const dashGap = 1.15;
  const slatPitch = 0.44;
  // Measured off the official plan view: the silkscreen sits on a plain rectangle
  // 44.2 x 34.8 mm on a 136 x 121 mm lid, dead centred, with no frame and no halo —
  // it reads as a flat area because the milled grooves simply stop around it.
  const plateW = w * 0.325;
  const plateD = d * 0.288;
  const plaque = { x0: (w - plateW) / 2, x1: (w + plateW) / 2, y0: (d - plateD) / 2, y1: (d + plateD) / 2 };
  // The wordmark fills 91.8% of that plate: 40.6 mm wide, 4.4 mm cap height.
  const markW = plateW * 0.918;
  const markCap = plateD * 0.126;
  const markFont = markCap / 0.716;
  const markBase = (plaque.y0 + plaque.y1) / 2 + markCap / 2;
  const markX0 = w / 2 - markW / 2;
  // Only the upper left of the F is red: a skewed chip on its stem, not the whole glyph.
  const chipH = markCap * 0.32;
  const chipW = markW * 0.038;
  const chipX = markX0 + markW * 0.451;
  const chipY = markBase - markCap;
  const chip = `M${chipX + chipH * 0.22} ${chipY}H${chipX + chipW + chipH * 0.22}` +
    `L${chipX + chipW} ${chipY + chipH}H${chipX}Z`;
  return (
    <>
      <defs>
        <clipPath id={`bk-lid-${clip}`}>
          <path d={outline} />
        </clipPath>
      </defs>
      <path d={outline} fill="#15171a" stroke="#2e3136" strokeWidth={0.35} />
      <g clipPath={`url(#bk-lid-${clip})`}>
        {Array.from({ length: rows }, (_, i) => {
          const y = top + i * rowGap;
          const step = dashW + dashGap;
          const dashes: number[] = [];
          for (let x = margin + 0.6 + (i % 2) * (step / 2); x + dashW <= w - margin - 0.6; x += step) dashes.push(x);
          return (
            <g key={i}>
              <rect x={margin} y={y} width={w - margin * 2} height={grooveH} rx={grooveH / 2}
                fill="none" stroke="#262a2f" strokeWidth={0.18} />
              {dashes.map((x, k) => (
                <g key={k}>
                  <rect x={x} y={y + 0.26} width={dashW} height={grooveH - 0.52} rx={(grooveH - 0.52) / 2}
                    fill="#050607" opacity={0.92} />
                  {Array.from({ length: Math.floor((dashW - 0.42) / slatPitch) }, (_, j) => (
                    <rect key={j} x={x + 0.3 + j * slatPitch} y={y + 0.34} width={0.13} height={grooveH - 0.68}
                      rx={0.06} fill="#2b2f35" opacity={0.85} />
                  ))}
                </g>
              ))}
            </g>
          );
        })}
      </g>
      <rect x={plaque.x0} y={plaque.y0} width={plaque.x1 - plaque.x0} height={plaque.y1 - plaque.y0}
        fill="#15171a" />
      {spec.plate ? (
        <>
          {/* Swinging the case round shows the lid's underside, which mirrors the
              silkscreen. Two copies let CSS keep the plate readable either way. */}
          <g data-plate="up">
            <text x={w / 2} y={markBase} fontSize={markFont} fill="#eef1f4" fontStyle="italic"
              fontWeight="700" textAnchor="middle" textLength={markW} lengthAdjust="spacingAndGlyphs"
              fontFamily="Arial, Helvetica, sans-serif">
              {spec.plate}
            </text>
            <path d={chip} fill="#d0021b" />
          </g>
          <g data-plate="down" transform={`rotate(180 ${w / 2} ${(plaque.y0 + plaque.y1) / 2})`}>
            <text x={w / 2} y={markBase} fontSize={markFont} fill="#eef1f4" fontStyle="italic"
              fontWeight="700" textAnchor="middle" textLength={markW} lengthAdjust="spacingAndGlyphs"
              fontFamily="Arial, Helvetica, sans-serif">
              {spec.plate}
            </text>
            <path d={chip} fill="#d0021b" />
          </g>
        </>
      ) : null}
    </>
  );
}

/** Side panel with millimetre openings; drawn front to back along its length. */
export function SpecSide({ spec, side, still }: { spec: ChassisSpec; side: "left" | "right"; still?: boolean }) {
  const w = spec.depthMm;
  // The rails run the full body height: the corners curve in plan, not in elevation.
  const h = Math.max(6, spec.heightMm);
  const listed = spec.sides?.find((s) => s.side === side);
  const features = listed?.features?.length
    ? listed.features
    : side === "right"
      ? [{ kind: "tf", at: 0.24 }, { kind: "jack", at: 0.373 }, { kind: "mic", at: 0.474 }, { kind: "louvre", at: 0.674, count: 11 }]
      : [{ kind: "louvre", at: 0.5, count: 26 }];
  // Measured off the official side elevations: rows sit 2.8 mm apart and each slot is
  // 1.7 mm thick, on both flanks; the jack and the mic share one height.
  const pitch = 2.8;
  const slotH = Math.min(1.7, h * 0.09);
  const midY = h * 0.5;
  return (
    <>
      <rect x={0} y={0} width={w} height={h} fill="#0e0f12" />
      <rect x={0} y={0} width={w} height={0.4} fill="#393b3f" opacity={0.5} />
      <rect x={0} y={h - 0.4} width={w} height={0.4} fill="#000" opacity={0.45} />
      {features.map((f, i) => {
        const x = w * f.at;
        if (f.kind === "louvre") {
          // Slots run across the panel height, stacked along its length towards the rear.
          const rows = Math.max(2, f.count ?? 20);
          const span = rows * pitch;
          const left = Math.max(1.5, Math.min(w - span - 1.5, x - span / 2));
          return (
            <g key={i}>
              {Array.from({ length: rows }, (_, r) => (
                <rect key={r} x={left + r * pitch} y={h * 0.3} width={slotH} height={h * 0.4} rx={slotH / 2}
                  fill="#05060a" stroke="#26282c" strokeWidth={0.16} />
              ))}
            </g>
          );
        }
        if (f.kind === "tf") {
          // A card slot is a long slit along the length, not a tall one.
          return (
            <g key={i}>
              <rect x={x - 7.5} y={midY - 1.05} width={15} height={2.1} rx={1.05} fill="#05060a" stroke="#43464b" strokeWidth={0.16} />
              <rect x={x - 6.6} y={midY - 0.45} width={13.2} height={0.9} rx={0.45} fill="#2a2d31" />
            </g>
          );
        }
        if (f.kind === "jack") {
          return (
            <g key={i}>
              <circle cx={x} cy={midY} r={2.1} fill="#0a0b0d" stroke="#c9b400" strokeWidth={0.8} />
              <g transform={`translate(${x} 0)`}><HeadphoneGlyph y={midY + 5.77} /></g>
            </g>
          );
        }
        if (f.kind === "mic") {
          return (
            <g key={i}>
              {/* Same collar as the jack next to it, in alarm red, with the pinhole left in. */}
              <circle cx={x} cy={midY} r={2.1} fill="#0a0b0d" stroke="#ff3b30" strokeWidth={0.8} />
              <circle cx={x} cy={midY} r={0.6} fill="#05060a" />
              <g transform={`translate(${x} 0)`}><MicGlyph y={midY + 5.27} /></g>
            </g>
          );
        }
        return null;
      })}
      {still ? null : <rect x={0} y={0} width={w} height={h} fill="none" />}
    </>
  );
}

export default memo(SpecPanel);
export type { ReactNode };
