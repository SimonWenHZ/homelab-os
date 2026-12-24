import { tr } from "../i18n/index.ts";
import { memo, useEffect, useState, type ReactNode } from "react";
import { ChassisLead } from "./ChassisLead";
import { FanRotor } from "./FanRotor";
import type { ChassisPort, ChassisSpec, EthernetPort, HardwareIOTelemetry } from "../types/network";

import { framePose, panelScaleY, presetPose, setShellMm, shell, useChassisOrbit, type Perspective } from "./useChassisOrbit";
import { SpecLid, SpecPanel, SpecSide } from "./ChassisSpec";
export type { Perspective } from "./useChassisOrbit";
export { N150Defs } from "./N150Defs";

export const frontKeys = [
  "Power",
  "HDD",
  "AT / ATX2",
  "RTC RST1",
  "HDMI",
  "DP",
  "SIM-1",
  "CONSOLE",
  "USB 2.0 #1",
  "USB 2.0 #2",
  "USB 3.0 #1",
  "USB 3.0 #2",
];
export const rearKeys = ["DC-12V", "ETH0", "ETH1", "ETH2", "ETH3", "ETH4", "ETH5"];
// A configured chassis lists its own connectors; the built-in lists above stay for the reference box.
export const frontKeysOf = (spec?: ChassisSpec) => (spec ? spec.front.map(p => p.id) : frontKeys);
export const rearKeysOf = (spec?: ChassisSpec) =>
  spec ? ["DC-12V", ...spec.rear.filter(p => p.kind === "rj45").map(p => p.id)] : rearKeys;
// Socket centres in the rear panel's viewBox, shared by the artwork, lights and plugs.
const powerJack = {x:204, y:326};
const jackX = (index: number) => 280 + index * 92;
const jackY = 334;
const repeat = (n: number, draw: (i: number) => ReactNode) => Array.from({ length: n }, (_, i) => draw(i));

// Precompute the 20 curved vent cutouts as rotated subpaths so the cover plate punches real
// evenodd holes over the fan well — zero SVG <clipPath> and zero CSS filter inside 3D WebKit layers.
const ventBase: Array<[string, number[]]> = [
  ["M", [-5, -47]],
  ["C", [18, -76, 27, -111, 20, -145]],
  ["Q", [18, -155, 29, -156]],
  ["L", [39, -154]],
  ["Q", [47, -153, 47, -144]],
  ["C", [45, -101, 28, -69, 3, -44]],
  ["Q", [-4, -39, -5, -47]],
];
const ventCutoutsPath = Array.from({ length: 20 }, (_, i) => {
  const a = (i * 18 * Math.PI) / 180;
  const c = Math.cos(a), s = Math.sin(a);
  const segs = ventBase.map(([cmd, coords]) => {
    const rot: string[] = [];
    for (let j = 0; j < coords.length; j += 2) {
      const rx = coords[j] * c - coords[j + 1] * s;
      const ry = coords[j] * s + coords[j + 1] * c;
      rot.push(`${rx.toFixed(2)} ${ry.toFixed(2)}`);
    }
    return cmd + rot.join(" ");
  });
  return segs.join("") + "Z";
}).join(" ");
const roundedSquarePath = (half: number, r: number) =>
  `M${-half + r} ${-half}H${half - r}Q${half} ${-half} ${half} ${-half + r}V${half - r}Q${half} ${half} ${half - r} ${half}H${-half + r}Q${-half} ${half} ${-half} ${half - r}V${-half + r}Q${-half} ${-half} ${-half + r} ${-half}Z`;
const boardOuterPath = `${roundedSquarePath(206, 5)} ${ventCutoutsPath}`;
const boardInnerPath = `${roundedSquarePath(204, 4)} ${ventCutoutsPath}`;

const BoardPlate = memo(function BoardPlate() {
  return (
    <g>
      <path fillRule="evenodd" d={boardOuterPath} fill="url(#bk-top)" stroke="#0c0d0e" strokeWidth="2.5" />
      <path fillRule="evenodd" d={boardInnerPath} fill="url(#bk-grain)" stroke="#707174" strokeWidth="1" />
      {[-184, 184].flatMap((x) =>
        [-184, 184].map((y) => (
          <use
            key={x + ":" + y}
            href="#bk-screw"
            transform={`translate(${x} ${y}) rotate(${x + y + 22}) scale(.82)`}
          />
        )),
      )}
    </g>
  );
});

function Rotor({ rpm, still }: { rpm?: number; still?: boolean }) {
  const blades = repeat(7, (i) => (
    <path
      key={i}
      transform={`rotate(${(360 * i) / 7})`}
      d="M-21 -32C-55 -81 -33 -152 28 -170Q82 -170 97 -141C37 -135 53 -62 20 -35Z"
      fill="url(#bk-blade)"
      stroke="#3f464f"
      strokeWidth="1.8"
    />
  ));
  return (
    <g transform="translate(480 253) scale(1.18)">
      <circle r="180" fill="#030405" />
      {still ? blades : <FanRotor rpm={rpm} radius={172}>{blades}</FanRotor>}
      <circle r="45" fill="url(#bk-head)" />
      <circle
        r="168"
        fill="url(#bk-fan-glow)"
        opacity={rpm ? 0.72 : 0}
        style={{ transition: "opacity 750ms ease" }}
      />
      <circle r="160" stroke="#020406" strokeWidth="9" fill="none" opacity=".72" />
      <BoardPlate />
    </g>
  );
}

// Six raised ribs with thin recessed fins between them, continuous across the lid.
const ribs = Array.from({length: 6}, (_, i) => 210 + i * 108);
const Lid = memo(function Lid() {
  return (
    <g>
      <rect x="76" y="-52" width="808" height="610" fill="#08090b" />
      {repeat(35, i => (
        <rect key={i} x={121 + i * 21} y="-52" width="5" height="610" fill="url(#bk-fin)" />
      ))}
      {ribs.map(x => (
        <g key={x} transform={`translate(${x - 26} -52)`}>
          <rect width="52" height="610" fill="url(#bk-top)" />
          {repeat(4, i => <path key={i} d={`M${6+i*12} 0v610`} stroke="#151618" strokeWidth="5" />)}
          <path d="M0 0v610M51 0v610" stroke="#6e7073" strokeWidth="1.5" />
        </g>
      ))}
      {[76, 848].map(x => <rect key={x} x={x} y="-52" width="36" height="610" fill="url(#bk-rail)" />)}
    </g>
  );
});

// The reference face measures 966 x 280 with a 31px D-shaped vent at each end.
const leftVent = "M88 210H81Q59 210 59 232V374Q59 396 81 396H88Z";
const rightVent = "M872 210H879Q901 210 901 232V374Q901 396 879 396H872Z";
const Bezel = memo(function Bezel() {
  return (
    <g>
      <rect x="110" y="185" width="740" height="61" fill="#08090b" />
      {repeat(35, i => (
        <path key={i} d={`M${123+i*21} 212v30`} stroke="#494a4e" strokeWidth="5" />
      ))}
      {ribs.map(x => (
        <g key={x} transform={`translate(${x} 185)`}>
          <path d="M-26 0H26V8H6V58H-6V8H-26Z" fill="#414246" />
          {repeat(4, i => <path key={i} d={`M${-20+i*12} 0v4`} stroke="#121315" strokeWidth="5" />)}
        </g>
      ))}
      <path
        fillRule="evenodd"
        d={`M113 185V237Q113 244 120 244H840Q847 244 847 237V185H882Q929 185 929 233V373Q929 421 880 421H80Q31 421 31 373V233Q31 185 78 185Z
          ${leftVent} ${rightVent}`}
        fill="url(#bk-body)"
        stroke="#0a0b0c"
        strokeWidth="3"
      />
      <path
        d="M32 234Q32 186 78 186H112M848 186H882Q928 186 928 234M115 245H845"
        stroke="#888a8c"
        strokeWidth="1.7"
        fill="none"
      />
      {[1, -1].map((sign) => (
        <g key={sign} transform={sign === 1 ? "" : "translate(960 0) scale(-1 1)"}>
          <path d={leftVent} fill="none" stroke="#101114" strokeWidth="3" />
          <path d="M58 374Q58 397 81 397H89V210" fill="none" stroke="#696c70" strokeWidth="1.6" />
        </g>
      ))}
      <rect x="123" y="249" width="714" height="164" rx="7" fill="url(#bk-face)" stroke="#151618" />
      <rect x="123" y="249" width="714" height="164" rx="7" fill="url(#bk-grain)" />
      <path
        d="M137 254H823V260a16 16 0 0 0 0 32V372a16 16 0 0 0 0 32V408H137V404a16 16 0 0 0 0 -32V292a16 16 0 0 0 0 -32Z"
        stroke="#dedfe1"
        strokeWidth="1.7"
        fill="none"
      />
      {[137, 823].flatMap((x) =>
        [276, 388].map((y) => (
          <use key={x + ":" + y} href="#bk-screw" transform={`translate(${x} ${y}) rotate(${(x * y) % 60})`} />
        )),
      )}
    </g>
  );
});

function linked(port?: EthernetPort) {
  return !!port && port.status.startsWith("up");
}

// The samples report throughput, not electrical LED pulses. Compress the range
// logarithmically and cap the visual cadence at 2.5 cycles / second.
export function activityInterval(port?: EthernetPort) {
  if (!linked(port) || !port?.ratesValid) return;
  if (typeof port.rxMbps !== "number" || typeof port.txMbps !== "number") return;
  const rate = port.rxMbps + port.txMbps;
  if (!Number.isFinite(rate) || rate <= 0 || port.rxMbps < 0 || port.txMbps < 0) return;
  return Math.max(400, Math.round(1500 / (1 + .85 * Math.log10(1 + 20 * rate))));
}

function LED({x, y, color, interval, delay}: {
  x: number; y: number; color?: string; interval?: number; delay?: number;
}) {
  return (
    <g transform={`translate(${x} ${y})`}>
      <rect x="-8" y="-6" width="16" height="12" rx="2" fill="#070809" />
      <g className={interval ? "bk-activity" : undefined} style={interval ? {
        animationDuration: `${interval}ms`, animationDelay: `-${delay}ms`,
      } : undefined}>
        {color && <circle r="15" fill={color} opacity=".24" />}
        <rect x="-6.7" y="-4.8" width="13.4" height="9.6" rx="2" fill={color || "#3b3b2c"} />
        <path d="M-5 -3H2" stroke="#fff" strokeOpacity=".6" strokeWidth="1.5" />
      </g>
    </g>
  );
}

function PortLights({port, still = false}: {port?: EthernetPort; still?: boolean}) {
  const up = linked(port);
  const fast = (port?.speedMbps ?? 0) >= 2500;
  const interval = still ? undefined : activityInterval(port);
  const colors = fast ? ["#5bf683", "#46e3fc"] : ["#ffbe46", "#5bf683"];
  return (
    <>
      <LED x={-30} y={20} color={up ? colors[0] : undefined} interval={interval} delay={Number(port?.id.slice(-1) || 0) * 137} />
      <LED x={30} y={20} color={up ? colors[1] : undefined} />
    </>
  );
}

function Jack({ port, serial = false, still = false }: { port?: EthernetPort; serial?: boolean; still?: boolean }) {
  return (
    <g>
      <rect x="-43" y="-32" width="86" height="64" fill="#08090b" rx="3" stroke="#0c0d0f" strokeWidth="3" />
      <rect x="-41" y="-31" width="82" height="62" rx="1.4" fill="url(#bk-jack)" />
      <path
        d="M-33 -22H33V-10H30V7H23V15H15V25H-15V15H-23V7H-30V-10H-33Z"
        fill="url(#bk-cavity)"
        stroke="#050608"
        strokeWidth="2"
      />
      <path d="M-39 -28H39M-39 29H39" stroke="#fff" strokeOpacity=".75" />
      {repeat(8, (i) => (
        <rect key={i} x={-21 + i * 5.7} y="-20" width="2.3" height="12" rx=".8" fill="url(#bk-gold)" />
      ))}
      <path d="M-29 -5H29L23 6H-23Z" fill="#07080a" />
      {!serial && <PortLights port={port} still={still} />}
    </g>
  );
}

function USB({ blue, active }: { blue: boolean; active?: boolean }) {
  return (
    <g>
      <rect x="-37" y="-16" width="74" height="32" rx="4" fill="url(#bk-jack)" stroke="#0b0d0f" strokeWidth="2" />
      <rect x="-32" y="-12" width="64" height="24" rx="2" fill="url(#bk-cavity)" />
      <path d="M-29 -10H29V3H-29Z" fill={blue ? "#0874d5" : "#1c1d1f"} stroke={blue ? "#42b3ff" : "#44474b"} />
      {repeat(4, (i) => (
        <rect key={i} x={-21 + i * 12} y="-9" width="6" height="6" rx="1" fill="url(#bk-gold)" opacity=".8" />
      ))}
      {blue && repeat(5, (i) => <path key={i} d={`M${-25 + i * 11} -3l5 5`} stroke="#69c4ff" strokeWidth="2.3" />)}
      {active && (
        <rect
          x="-37"
          y="-16"
          width="74"
          height="32"
          rx="4"
          fill="none"
          stroke="#52e6ff"
          strokeWidth="3"
          style={{ filter: "drop-shadow(0 0 6px #04bfff)" }}
        />
      )}
    </g>
  );
}

type PanelProps = {
  ports: EthernetPort[];
  io?: HardwareIOTelemetry;
  online: boolean;
  artPrefix?: string;
};
function Face({ front, ports, io, online, still, artPrefix }: PanelProps & { front: boolean; still?: boolean }) {
  const hit = (id: string, x: number, y: number, w: number, h: number, art: ReactNode) => (
    <g key={id} transform={`translate(${x} ${y})`} className={still ? undefined : "bk-hit"}>
      {front && artPrefix ? <g id={`${artPrefix}-${frontKeys.indexOf(id)}`}>{art}</g> : art}
      {!still && <rect
        x={-w / 2}
        y={-h / 2}
        width={w}
        height={h}
        fill="transparent"
        data-port={id}
      />}
    </g>
  );
  return (
    <g
      fill="#f4f5f6"
      fontFamily="Arial, sans-serif"
      fontWeight="bold"
      fontSize="15"
      letterSpacing="1.2"
      textAnchor="middle"
    >
      {front ? (
        <>
          {hit(
            "Power",
            196,
            317,
            47,
            88,
            <>
              <text y="-35" fontSize="20">
                ⏻
              </text>
              <circle r="19" fill="#0e0f10" stroke="#565759" />
              <circle
                r="16"
                fill="url(#bk-head)"
                stroke={online ? "#93e4ff" : "#64686b"}
                strokeWidth="1.8"
                style={online ? { filter: "drop-shadow(0 0 4px #51caff)" } : undefined}
              />
              <path
                d="M0 -10V0M-5 -6A8 8 0 1 0 5 -6"
                stroke="#fff"
                fill="none"
                strokeWidth="2.5"
                strokeLinecap="round"
              />
            </>,
          )}
          {hit(
            "HDD",
            247,
            312,
            41,
            79,
            <>
              <text y="-27" fontSize="12">
                HDD
              </text>
              <circle r="9" fill="#0a100c" />
              <circle r="6.6" fill={(io?.diskActiveMBs ?? 0) > 0 ? "#33fa69" : "#134327"} />
              {!!io?.diskActiveMBs && (
                <circle
                  r="11"
                  fill="#41fb72"
                  className="bk-pulse"
                  style={{ animationDuration: `${1.7 / (1 + Math.log10(1 + io.diskActiveMBs * 100))}s` }}
                />
              )}
              <circle r="2.2" cx="-2" cy="-2" opacity=".6" />
            </>,
          )}
          {hit(
            "AT / ATX2",
            285,
            309,
            36,
            87,
            <>
              <text y="-31" fontSize="11">
                AT
              </text>
              <text y="-19" fontSize="11">
                ATX2
              </text>
              <rect x="-14" y="-8" width="28" height="16" rx="2" fill="black" stroke="#46484a" />
              <rect x="-13" y="-7" width="13" height="14" rx="2" fill="url(#bk-rail)" />
            </>,
          )}
          {hit(
            "RTC RST1",
            329,
            317,
            46,
            99,
            <>
              <text y="-35" fontSize="11">
                RTC
              </text>
              <text y="-23" fontSize="11">
                RST1
              </text>
              <circle r="10" fill="#18191b" stroke="#09090a" />
              <circle r="8" fill="url(#bk-body)" />
              <circle r="3" fill="#090a0b" />
            </>,
          )}
          {hit(
            "HDMI",
            397,
            315,
            88,
            54,
            <>
              <text y="-30" fontSize="13">
                HD
              </text>
              <path
                d="M-37 11V-5L-27 -13H27L37 -5V11L29 14H-29Z"
                fill="#070809"
                stroke="url(#bk-jack)"
                strokeWidth="4"
              />
              <rect x="-27" y="-3" width="54" height="6" rx="1" fill="#36373a" />
              {repeat(19, (i) => (
                <path key={i} d={`M${-24 + i * 2.67} -3v3`} stroke="#bb9c57" />
              ))}
              {io?.hdmi === "connected" && <LED x={30} y={-34} color="#3cea8a" />}
            </>,
          )}
          {hit(
            "DP",
            397,
            362,
            94,
            40,
            <>
              <text y="34" fontSize="13">
                DP
              </text>
              <path d="M-42 12V-12H30L42 0V12Z" fill="#050609" stroke="url(#bk-jack)" strokeWidth="4" />
              <rect x="-32" y="-4" width="60" height="6" fill="#33363a" />
              {repeat(20, (i) => (
                <path key={i} d={`M${-28 + i * 2.8} -4v3`} stroke="#c1a05f" />
              ))}
              {io?.dp === "connected" && <LED x={30} y={30} color="#3cea8a" />}
            </>,
          )}
          {hit(
            "SIM-1",
            486,
            304,
            65,
            72,
            <>
              <text y="-20" fontSize="11">
                SIM-1
              </text>
              <rect x="-28" y="-4" width="56" height="8" fill="#050506" stroke="#4a4b4d" />
              <path d="M-24 -2H24" stroke="#111" />
            </>,
          )}
          {[false, true].map((blue) => {
            const x = blue ? 744 : 562;
            return (
              <g key={x}>
                <path
                  d={`M${x - 13} 284h25l-4 -3m4 3l-4 3m-12 -3l5 -5h5m-6 5l5 5h5`}
                  fill="none"
                  stroke="#f3f4f6"
                  strokeWidth="1.8"
                />
                <circle cx={x - 13} cy="284" r="3" />
                {[0, 1].map((i) =>
                  hit(
                    `USB ${blue ? 3 : 2}.0 #${i + 1}`,
                    x,
                    316 + i * 36,
                    82,
                    36,
                    <USB blue={blue} active={(blue ? io?.usb3Slots : io?.usb2Slots)?.[i]?.state === "connected"} />,
                  ),
                )}
              </g>
            );
          })}
          {hit(
            "CONSOLE",
            653,
            326,
            92,
            80,
            <>
              <text y="-40" fontSize="13" letterSpacing="2">
                CONSOLE
              </text>
              <g transform="scale(.96 .9)">
                <Jack serial />
              </g>
            </>,
          )}
        </>
      ) : (
        <>
          {hit(
            "DC-12V",
            powerJack.x,
            powerJack.y,
            65,
            88,
            <>
              <text y="-40">DC-12V</text>
              <circle r="22" fill="url(#bk-jack)" stroke="#121316" strokeWidth="3" />
              <circle r="17" fill="url(#bk-cavity)" />
              <circle r="5" fill="url(#bk-gold)" />
              <path d="M-12 9L-6 15M10 11L13 7" stroke="#bcbfc4" strokeWidth="3" />
            </>,
          )}
          {rearKeys.slice(1).map((id, i) =>
            hit(
              id,
              jackX(i),
              jackY,
              91,
              83,
              <>
                <text y="-46">{id}</text>
                <Jack port={ports.find((p) => p.id === id)} still={still} />
              </>,
            ),
          )}
          <use href="#bk-screw" transform="translate(682 387) rotate(-13) scale(1.14)" />
        </>
      )}
      {[front ? 247 : 190, front ? 680 : 777].map((x, i) => (
        <g key={x}>
          <use x={x} y="386" href="#bk-plug" />
          <use x={x + (i ? -42 : 42)} y="382" href="#bk-wifi" />
        </g>
      ))}
    </g>
  );
}

// Cables hang off the rear jacks. A configured chassis carries its own millimetre
// positions; the reference box keeps the faceplate coordinates it was drawn in.
function RearLeads({ spec, ports, online, staticProject }: {
  spec?: ChassisSpec;
  ports: EthernetPort[];
  online: boolean;
  staticProject?: Parameters<typeof ChassisLead>[0]["staticProject"];
}) {
  const rear: ChassisPort[] = spec
    ? spec.rear.filter(p => p.kind === "rj45" || p.kind === "dc")
    : [
        { id: "DC-12V", kind: "dc", x: powerJack.x, y: powerJack.y },
        ...rearKeys.slice(1).map((id, i) => ({ id, kind: "rj45", x: jackX(i), y: jackY - 4 })),
      ];
  const jacks = rear.filter(p => p.kind === "rj45");
  return (
    <>
      {rear.map(p => {
        const at = spec ? { x: leadX(spec, p), y: leadY(spec, p) } : { x: p.x, y: p.y };
        if (p.kind === "dc") {
          return <ChassisLead key={p.id} id={p.id} kind="dc" x={at.x} y={at.y} spread={-37} plugged={online}
            staticProject={staticProject} />;
        }
        const port = ports.find(x => x.id.toUpperCase() === p.id.toUpperCase());
        const up = online && linked(port);
        const index = jacks.indexOf(p);
        return (
          <ChassisLead key={p.id} id={p.id} kind="rj45" x={at.x} y={at.y}
            spread={(index - (jacks.length - 1) / 2) * 10} plugged={up} isWan={p.id === "ETH0"}
            rxMbps={up && port?.ratesValid ? port.rxMbps : undefined}
            txMbps={up && port?.ratesValid ? port.txMbps : undefined}
            staticProject={staticProject} />
        );
      })}
    </>
  );
}

// One enclosure per install, so the camera box is set once per distinct spec and shared
// by every drawing on the page instead of flipping between call sites.
let appliedBox = "";
function useShellFor(spec?: ChassisSpec) {
  const key = spec ? `${spec.widthMm}/${spec.depthMm}/${spec.heightMm}/${spec.cornerMm}` : "";
  if (key === appliedBox) return;
  appliedBox = key;
  // No spec on this page means the envelopes already on screen are the ones to keep:
  // a thumbnail elsewhere on the page must not shrink the drawing back to the reference box.
  if (spec) setShellMm(spec.widthMm, spec.depthMm, spec.heightMm, spec.cornerMm);
}

// The rails run the full body height and stop where the plan-view corners begin.
const SidePanels = memo(function SidePanels({ spec, still }: { spec: ChassisSpec; still?: boolean }) {
  const {width, height, depth, corner} = shell;
  const railDepth = Math.max(4, depth - 2 * corner);
  return (
    <>
      {[-1, 1].map(sign => (
        <svg key={sign} className="bk-side-face" data-face={sign > 0 ? "left" : "right"} width={railDepth} height={height}
          viewBox={`${spec.cornerMm} 0 ${Math.max(2, spec.depthMm - 2 * spec.cornerMm)} ${spec.heightMm}`}
          preserveAspectRatio="none" style={{
            width: railDepth, height,
            transform: `translate(-50%, -50%) rotateY(${90 * sign}deg) translateZ(${width / 2}px)`,
          }}>
          {/* +x sits on the viewer's right when the camera faces the rear panel, which is
              the device's own left side. */}
          <SpecSide spec={spec} side={sign > 0 ? "left" : "right"} still={still} />
        </svg>
      ))}
    </>
  );
});

// Every vertical edge is a quarter cylinder: eight facets, the last one of each face
// meeting its neighbour at 45°, so the four walls close into the rounded plan.
const CORNER_FACETS = 8;
const CornerFacets = memo(function CornerFacets() {
  const {width, height, depth, corner} = shell;
  const arc = Math.PI / (2 * CORNER_FACETS);
  const chord = 2 * corner * Math.sin(arc / 2) + 0.5;
  const apothem = corner * Math.cos(arc / 2);
  return (
    <>
      {[-1, 1].flatMap(sx => [-1, 1].flatMap(sz => Array.from({length: CORNER_FACETS}, (_, i) => {
        const a = (i + 0.5) * arc;
        const nx = sx * Math.cos(a);
        const nz = sz * Math.sin(a);
        const x = sx * (width / 2 - corner) + apothem * nx;
        const z = sz * (depth / 2 - corner) + apothem * nz;
        // Facets turned towards a panel pick up its light; the ones on the pure flanks
        // fall away, which is what makes the cylinder read as round.
        const lift = 0.9 + 0.16 * Math.sin(a);
        return (
          <div key={`${sx}/${sz}/${i}`} className="bk-facet" style={{
            width: chord, height,
            filter: `brightness(${lift.toFixed(2)})`,
            transform: `translate(-50%, -50%) translate3d(${x}px, 0px, ${z}px) ` +
              `rotateY(${(Math.atan2(nx, nz) * 180) / Math.PI}deg)`,
          }} />
        );
      })))}
    </>
  );
});

const SideRails = memo(function SideRails({ spec, still }: { spec?: ChassisSpec; still?: boolean }) {
  if (spec) return <><SidePanels spec={spec} still={still} /><CornerFacets /></>;
  const {width, height, depth, corner} = shell;
  // The reference box keeps its own lid round-over; short tangent surfaces join the
  // rails to the lid and follow the rounded end caps.
  const steps = 5;
  const arc = Math.PI / (2 * steps);
  const span = 2 * corner * Math.tan(arc / 2);
  const sideHeight = height - corner * 2 + 1;
  return (
    <>
      {[-1, 1].map(sign => (
        <div key={sign} className="bk-side" data-face={sign > 0 ? "left" : "right"} style={{
          width: depth, height: sideHeight,
          transform: `translate(-50%, -50%) rotateY(${90 * sign}deg) translateZ(${width / 2}px)`,
        }} />
      ))}
      {/* Inward-facing walls surround the opening, leaving an unobstructed sightline. */}
      {[-1, 1].map(side => (
        <div key={side} className="bk-vent" style={{transform: `translateX(${side * 406.5}px)`}}>
          {[-1, 1].map(sign => (
            <div key={sign} style={{width: depth, height: 186 * panelScaleY(),
              transform: `translate(-50%,-50%) translate3d(${sign * 14.5}px,0px,0) rotateY(${-90 * sign}deg)`}} />
          ))}
          {[-1, 1].map(sign => (
            <div key={sign} style={{width: 29, height: depth,
              transform: `translate(-50%,-50%) translateY(${sign * 93 * panelScaleY()}px) rotateX(${90 * sign}deg)`}} />
          ))}
        </div>
      ))}
      {[-1, 1].flatMap(side => [-1, 1].map(vertical => repeat(steps, i => {
        const a = (i + 0.5) * arc;
        const x = side * (width / 2 - corner + corner * Math.cos(a));
        const y = vertical * (height / 2 - corner + corner * Math.sin(a));
        const light = vertical < 0 ? [33, 42, 54, 67, 49][i] : [29, 24, 21, 18, 16][i];
        return (
          <div key={side + "/" + vertical + "/" + i} className="bk-edge" style={{
            width: depth, height: span + 1,
            background: `rgb(${light} ${light + 1} ${light + 4})`,
            transform: `translate(-50%, -50%) translate(${x}px, ${y}px) rotateZ(${side * vertical * a}rad) rotateY(${side * 90}deg)`,
          }} />
        );
      })))}
    </>
  );
});

// The camera box is mutable: a chassis block in site.json replaces the reference box,
// so these styles read the current size instead of baking it in at module load.
// With a spec the lid and the base span the whole plan — the corners are quarter
// cylinders on the vertical edges, so nothing is inset — and only the flat centre of
// each end panel is drawn, the rest wrapping onto those cylinders.
const shadowStyle = (spec?: ChassisSpec) => {
  const {width, height, depth, corner} = shell;
  return {
    width: spec ? width : width - 2 * corner,
    height: depth,
    // The cast shadow follows the same plan radius as the shell instead of the 8% ratio
    // the plain class carries, so its corners no longer peek past the rounded flanks.
    borderRadius: spec ? corner : undefined,
    transform: `translate(-50%, -50%) rotateX(90deg) translateZ(-${height / 2 + 3}px)`,
  };
};
const lidStyle = (spec?: ChassisSpec) => {
  const {width, height, depth, corner} = shell;
  return {width: spec ? width : width - 2 * corner, height: depth,
    transform: `translate(-50%, -50%) rotateX(90deg) translateZ(${height / 2}px)`};
};
const panelStyle = (spec: ChassisSpec | undefined, front: boolean) => {
  const {width, height, depth, corner} = shell;
  // A panel turned away from the camera is hidden: otherwise its connectors show through
  // the vent slots of the lid and read as a second row of ports on the far edge.
  return {width: spec ? width - 2 * corner : width, height,
    backfaceVisibility: "hidden" as const,
    WebkitBackfaceVisibility: "hidden" as const,
    transform: `translate(-50%, -50%) rotateY(${front ? 180 : 0}deg) translateZ(${depth / 2}px)`};
};
// Faceplate coordinates for a configured chassis, in the units ChassisLead expects.
const faceScale = (spec: ChassisSpec) => shell.width / spec.widthMm;
const leadX = (spec: ChassisSpec, p: ChassisPort) => 480 + (p.x - spec.widthMm / 2) * faceScale(spec);
const leadY = (spec: ChassisSpec, p: ChassisPort) => 303 + (p.y - spec.heightMm / 2) * (236 / spec.heightMm);

type InteractiveChassisProps = PanelProps & {
  chassis?: ChassisSpec;
  size?: undefined;
  view: Perspective;
  manual?: boolean;
  onCamera: (view: Perspective, manual: boolean) => void;
  select: (id: string) => void;
  rpm?: number;
};

type StaticChassisProps = {
  size: number;
  leads?: boolean;
  ports?: EthernetPort[];
  chassis?: ChassisSpec;
};

export type ChassisProps = InteractiveChassisProps | StaticChassisProps;

function N150InteractiveChassis({ view, rpm, manual = false, onCamera, select, ...props }: InteractiveChassisProps) {
  const spec = props.chassis;
  useShellFor(spec);
  const { stage, body, controls } = useChassisOrbit(view, manual, onCamera, select);
  const [visible, setVisible] = useState(true);
  useEffect(() => {
    const el = stage.current!;
    let inView = true;
    const update = () => setVisible(inView && !document.hidden);
    const observer = new IntersectionObserver(([entry]) => {
      inView = entry.isIntersecting;
      update();
    });
    observer.observe(el);
    document.addEventListener("visibilitychange", update);
    update();
    return () => {
      document.removeEventListener("visibilitychange", update);
      observer.disconnect();
    };
  }, [stage]);
  return (
    <div className="bk-drawing" data-visible={visible} role="group" tabIndex={0} ref={stage} {...controls}
      aria-label={tr("机箱，拖动或用方向键旋转，轻点顶盖俯视，回车切换正背面，Home 键回正")}>
      <div className="bk-orbit" ref={body} aria-hidden="true">
        <div className="bk-shadow" style={shadowStyle(spec)} />
        <SideRails spec={spec} />
        <RearLeads spec={spec} ports={props.ports} online={props.online} />
        {[false, true].map(front => (
          <svg key={String(front)}
            viewBox={spec
              ? `${spec.cornerMm} 0 ${Math.max(2, spec.widthMm - 2 * spec.cornerMm)} ${spec.heightMm}`
              : "32 185 896 236"}
            preserveAspectRatio="none" data-face={front ? "front" : "rear"} style={panelStyle(spec, front)}>
            {spec ? (
              <SpecPanel spec={spec} front={front} ports={props.ports} io={props.io} online={props.online}
                artPrefix={props.artPrefix} />
            ) : (
              <><Bezel /><Face {...props} front={front} /></>
            )}
          </svg>
        ))}
        {/* The lid is painted last on purpose: with `preserve-3d` the browser sorts
            planes by depth but cannot clip one against another, so a face turned
            away from the camera still paints over the slab. Painting the top last
            hides the far wall behind it while the near wall stays clear of it. */}
        <svg viewBox={spec ? `0 0 ${spec.widthMm} ${spec.depthMm}` : "76 -52 808 610"}
          className="bk-lid" data-face="top" style={lidStyle(spec)}>
          {spec ? <SpecLid spec={spec} /> : <><Lid /><Rotor rpm={visible ? rpm : undefined} /></>}
        </svg>
      </div>
    </div>
  );
}

export function N150Chassis(props: ChassisProps) {
  if (typeof props.size === "number") {
    const { size, ports, leads = false, chassis: spec } = props;
    useShellFor(spec);
    const pose = presetPose("rear", 0);
    const boxH = leads ? Math.round(size * 0.58) : size / 2;
    const { transform, project } = framePose(pose, size, boxH, leads);
    const staticProject = leads ? { project, yaw: pose.yaw, pitch: pose.pitch } : undefined;
    const online = Boolean(ports && ports.length > 0);
    return (
      <div className="bk-mini" style={{ width: size, height: boxH }} aria-hidden="true">
        <div className="bk-orbit" style={{ transform }}>
          <div className="bk-shadow" style={shadowStyle(spec)} />
          <SideRails spec={spec} still />
          {leads && <RearLeads spec={spec} ports={ports ?? []} online={online} staticProject={staticProject} />}
          <svg viewBox={spec
            ? `${spec.cornerMm} 0 ${Math.max(2, spec.widthMm - 2 * spec.cornerMm)} ${spec.heightMm}`
            : "32 185 896 236"} preserveAspectRatio="none"
            data-face="rear" style={panelStyle(spec, false)}>
            {spec ? (
              <SpecPanel spec={spec} front={false} ports={ports ?? []} online={online} still />
            ) : (
              <><Bezel /><Face front={false} ports={ports ?? []} online={online} still /></>
            )}
          </svg>
          <svg viewBox={spec ? `0 0 ${spec.widthMm} ${spec.depthMm}` : "76 -52 808 610"}
            className="bk-lid" data-face="top" style={lidStyle(spec)}>
            {spec ? <SpecLid spec={spec} /> : <><Lid /><Rotor still /></>}
          </svg>
        </div>
      </div>
    );
  }
  return <N150InteractiveChassis {...props} />;
}
