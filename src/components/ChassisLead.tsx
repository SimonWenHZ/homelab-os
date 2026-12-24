import { memo, useId, type CSSProperties } from "react";
import { panelScaleY, projectCord, shell, type framePose } from "./useChassisOrbit";

// Faceplate coordinates. A USB attachment requires a known physical socket,
// not the ordinal of a device in a negotiated-speed group.
const connectors = {
  dc:     {length: 59, w: 38, h: 38, gauge: 11, jacket: "#101114", light: "#55585c"},
  rj45:   {length: 50, w: 39, h: 24, gauge: 8, jacket: "#52677c", light: "#d7e6f1"},
  "usb-a": {length: 68, w: 60, h: 25, gauge: 10, jacket: "#162337", light: "#57677e"},
};
export interface CordFlowSpec {
  durationMs: number;
  dash: string;
  opacity: number;
  coreOpacity: number;
}

/**
 * Map real measured port Mbps (logarithmically) to a luminous light-pulse spec
 * rendered strictly inside the existing cable jacket and feathering mask.
 * Returns null when idle or unmeasured (< 0.02 Mbps).
 */
export function cordFlowProfile(mbps: number | undefined): CordFlowSpec | null {
  if (typeof mbps !== "number" || !Number.isFinite(mbps) || mbps < 0.02) return null;
  const norm = Math.max(
    0,
    Math.min(1, (Math.log10(mbps) - Math.log10(0.02)) / (Math.log10(1000) - Math.log10(0.02))),
  );
  const durationMs = Math.round(2400 - norm * 1850);
  // Cycle lengths divide pathLength=100 evenly so the dash wraps seamlessly
  const dash = mbps >= 30 ? "15 35" : mbps >= 3 ? "13 37" : "11 89";
  const opacity = Number((0.46 + norm * 0.49).toFixed(2));
  const coreOpacity = Number((0.36 + norm * 0.59).toFixed(2));
  return { durationMs, dash, opacity, coreOpacity };
}

type LeadProps = {
  id: string;
  kind: keyof typeof connectors;
  x: number;
  y: number;
  spread: number;
  plugged: boolean;
  isWan?: boolean;
  rxMbps?: number;
  txMbps?: number;
  staticProject?: {
    project: ReturnType<typeof framePose>["project"];
    yaw: number;
    pitch: number;
  };
};

export const ChassisLead = memo(function ChassisLead({
  id,
  kind,
  x,
  y,
  spread,
  plugged,
  isWan = false,
  rxMbps,
  txMbps,
  staticProject,
}: LeadProps) {
  const {length, w, h, gauge, jacket, light} = connectors[kind];
  const uid = useId();
  const side = kind === "usb-a" ? -1 : 1;
  const collar = kind === "rj45" ? 18 : 0;
  const px = (x - 480) * side;
  const py = (y - 303) * panelScaleY();
  const pz = side * (shell.depth / 2 + length);
  const preProjected = staticProject
    ? projectCord(staticProject.project, px, py, pz, side, spread)
    : null;
  const cordStyle: CSSProperties | undefined = staticProject
    ? {
        transform: `translateZ(calc(var(--length) + 1px)) rotateY(${-staticProject.yaw - (side === -1 ? 180 : 0)}deg) rotateX(${staticProject.pitch}deg)`,
      }
    : undefined;
  // Physical packet direction:
  // - WAN (ETH0): download (rxMbps) pours IN from outside (bottom -> jack); upload (txMbps) flows OUT (jack -> bottom).
  // - LAN (ETH1-5): router forwarding download to AP/Apple TV/Server is txMbps flowing OUT (jack -> bottom); upload is rxMbps flowing IN.
  const canFlow = kind === "rj45" && plugged;
  const dlSpec = canFlow ? cordFlowProfile(isWan ? rxMbps : txMbps) : null;
  const ulSpec = canFlow ? cordFlowProfile(isWan ? txMbps : rxMbps) : null;
  const dlDirClass = isWan ? "bk-cord-in" : "bk-cord-out";
  const ulDirClass = isWan ? "bk-cord-out" : "bk-cord-in";
  return (
    <div className="bk-lead" data-kind={kind} data-plugged={plugged} data-port={plugged ? id : undefined}
      style={{left: px, top: py, "--socket": `${shell.depth / 2}px`, "--length": `${length}px`} as CSSProperties}>
      {kind === "rj45" && (
        <>
          {/* The clear insert fills the 66-unit opening, the spring tab seats in the notch. */}
          {[0, 90, 180, 270].map(angle => (
            <b key={angle} className="bk-insert" style={{
              width: angle % 180 ? 36 : 64, height: collar + 1,
              transform: `translate(-50%,-50%) translateZ(${collar / 2}px) rotateZ(${angle}deg) translateY(-${angle % 180 ? 31 : 17}px) rotateX(90deg)`,
            }} />
          ))}
          <span className="bk-ferrule" style={{transform: `translate(-50%,-50%) translateZ(${collar}px)`}} />
          <span className="bk-latch" />
        </>
      )}
      {kind === "dc" ? Array.from({length: 10}, (_, i) => (
        <b key={i} style={{
          transform: `translate(-50%,-50%) translateZ(${length/2}px) rotateZ(${i*36}deg) translateY(-18px) rotateX(90deg)`,
          backgroundColor: `hsl(218 8% ${20 + 12 * Math.cos(i * Math.PI / 5 + .45)}%)`,
        }} />
      )) : [0, 90, 180, 270].map(angle => (
        <b key={angle} style={{
          width: angle % 180 ? h : w, height: length - collar + 1,
          transform: `translate(-50%,-50%) translateZ(${(length + collar)/2}px) rotateZ(${angle}deg) translateY(-${(angle % 180 ? w : h) / 2 - 1}px) rotateX(90deg)`,
        }}/>
      ))}
      <span className="bk-boot" style={{width: w, height: h}} />
      <svg className="bk-cord" width="1" height="1" data-x={px} data-y={py} data-side={side}
        data-z={pz} data-spread={spread} style={cordStyle}>
        <defs>
          <linearGradient id={uid + "-falloff"} gradientUnits="userSpaceOnUse" x1="0" y1="0"
            x2={preProjected ? String(preProjected.end[0]) : undefined}
            y2={preProjected ? String(preProjected.end[1]) : undefined}>
            <stop offset="0" stopColor="white" />
            <stop offset=".56" stopColor="white" />
            <stop offset=".65" stopColor="white" stopOpacity=".90" />
            <stop offset=".79" stopColor="white" stopOpacity=".48" />
            <stop offset=".92" stopColor="white" stopOpacity=".08" />
            <stop offset="1" stopColor="white" stopOpacity="0" />
          </linearGradient>
          <mask id={uid + "-fade"} maskUnits="userSpaceOnUse" x="-240" y="-240" width="480" height="480">
            <rect x="-240" y="-240" width="480" height="480" fill={`url(#${uid}-falloff)`} />
          </mask>
          <path id={uid + "-wire"} pathLength="100" d={preProjected?.d} />
        </defs>
        <g mask={`url(#${uid}-fade)`} fill="none" strokeLinecap="round">
          <use href={`#${uid}-wire`} stroke={jacket} strokeWidth={gauge} />
          <use href={`#${uid}-wire`} stroke={light} strokeWidth={gauge * .67} opacity=".68" />
          <use href={`#${uid}-wire`} stroke={light} strokeWidth={gauge * .21} opacity=".88" transform="translate(-1 -1)" />
          {dlSpec && (
            <>
              <use
                href={`#${uid}-wire`}
                className={`bk-cord-flow ${dlDirClass}`}
                data-flow="down"
                stroke="#38bdf8"
                strokeWidth={gauge * 0.58}
                strokeDasharray={dlSpec.dash}
                opacity={dlSpec.opacity}
                style={{ animationDuration: `${dlSpec.durationMs}ms` }}
              />
              <use
                href={`#${uid}-wire`}
                className={`bk-cord-flow ${dlDirClass}`}
                stroke="#e0f2fe"
                strokeWidth={gauge * 0.24}
                strokeDasharray={dlSpec.dash}
                opacity={dlSpec.coreOpacity}
                style={{ animationDuration: `${dlSpec.durationMs}ms` }}
              />
            </>
          )}
          {ulSpec && (
            <>
              <use
                href={`#${uid}-wire`}
                className={`bk-cord-flow ${ulDirClass}`}
                data-flow="up"
                stroke="var(--rate-up)"
                strokeWidth={gauge * 0.5}
                strokeDasharray={ulSpec.dash}
                opacity={ulSpec.opacity * 0.9}
                style={{ animationDuration: `${ulSpec.durationMs}ms`, animationDelay: `-${Math.round(ulSpec.durationMs * 0.37)}ms` }}
              />
              <use
                href={`#${uid}-wire`}
                className={`bk-cord-flow ${ulDirClass}`}
                stroke="#f3e8ff"
                strokeWidth={gauge * 0.2}
                strokeDasharray={ulSpec.dash}
                opacity={ulSpec.coreOpacity * 0.85}
                style={{ animationDuration: `${ulSpec.durationMs}ms`, animationDelay: `-${Math.round(ulSpec.durationMs * 0.37)}ms` }}
              />
            </>
          )}
        </g>
      </svg>
    </div>
  );
});
