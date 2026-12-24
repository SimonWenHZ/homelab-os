import { useLayoutEffect, useRef, type KeyboardEvent, type PointerEvent } from "react";

export type Perspective = "rear" | "front" | "top";
type Pose = { yaw: number; pitch: number };
type Drag = { id: number; x: number; y: number; start: Pose; moved: boolean; port?: string; face?: Perspective };
const rad = Math.PI / 180;
const tilt = 20;
const lens = 2550;
const clampPitch = (pitch: number) => Math.max(0, Math.min(90, pitch));

// The origin is at the centre of the enclosure. Dimensions use the faceplate's SVG units.
// The reference box keeps the ratio of the original industrial case; a chassis block in
// site.json swaps in the real millimetre ratio, so the drawing is never a stretched guess.
export type Shell = { width: number; height: number; depth: number; corner: number };
export const referenceShell: Shell = { width: 896, height: 260, depth: 610, corner: 44 };
export let shell: Shell = { ...referenceShell };

/** Points the shared camera at a box of the given millimetre size. Width keeps the 896-unit scale. */
export function setShellMm(widthMm: number, depthMm: number, heightMm: number, cornerMm: number) {
  const width = referenceShell.width;
  const k = widthMm > 0 ? width / widthMm : 1;
  const depth = depthMm > 0 ? depthMm * k : referenceShell.depth;
  shell = {
    width,
    height: heightMm > 0 ? heightMm * k : referenceShell.height,
    depth,
    // The radius is measured in the plan view, so it may use up to half the smaller
    // footprint — a chassis with well-rounded vertical edges must not be clamped to
    // the reference box's lid round-over.
    corner: cornerMm > 0 ? Math.min(cornerMm * k, Math.min(width, depth) * 0.45) : referenceShell.corner,
  };
}

/** Faceplate units (a 236-unit tall face) to pixels for the current box height. */
export const panelScaleY = () => shell.height / 236;

export function presetPose(view: Perspective, yaw: number): Pose {
  const origin = view === "front" ? 180 : 0;
  const period = view === "top" ? 180 : 360;
  return { yaw: origin + Math.round((yaw - origin) / period) * period, pitch: view === "top" ? 90 : tilt };
}

export function visibleFace({yaw, pitch}: Pose): Perspective {
  if (pitch >= 60) return "top";
  return Math.cos(yaw * rad) >= 0 ? "rear" : "front";
}

// A tap on the lid toggles the overhead view. A tilted face comes straight on first.
export function tappedView(face: Perspective, pose: Pose, manual: boolean, view = visibleFace(pose)): Perspective {
  const upright = visibleFace({...pose, pitch: 0});
  if (face === "top") return view === "top" ? upright : "top";
  if (manual || face !== visibleFace(pose)) return face;
  return face === "front" ? "rear" : "front";
}

export function dragIntent(dx: number, dy: number, touch: boolean) {
  if (Math.hypot(dx, dy) < 5) return "tap";
  if (touch && Math.abs(dy) >= Math.abs(dx)) return "scroll";
  return "rotate";
}

export function orbitPose(start: Pose, dx: number, dy: number, width: number, height: number): Pose {
  return { yaw: start.yaw + 180 * dx / width, pitch: clampPitch(start.pitch + 90 * dy / height) };
}

// A diagonal top view exposes the whole space diagonal. Bound that and
// the outermost lead (DC plug plus hanging cable), including perspective foreshortening.
const rawBodyDiameter = () => Math.hypot(shell.width, shell.height, shell.depth);
const rawWiredDiameter = () =>
  Math.max(rawBodyDiameter(), 2 * Math.hypot(320, 155, shell.depth / 2 + 145));
const perspectiveEnvelope = (diameter: number) =>
  diameter / Math.sqrt(1 - (diameter / (2 * lens)) ** 2);
export function stableOrbitScale(width: number, height: number, withLeads = true) {
  const diameter = perspectiveEnvelope(withLeads ? rawWiredDiameter() : rawBodyDiameter());
  return Math.max(0.01, Math.min(Math.min(width, height) / diameter, 0.36));
}

// Interactive views lock both scale and a constant perspective lens so orbiting keeps
// natural front-to-back foreshortening without resizing. Fitted thumbnails keep
// straight-on vent alignment near pitch=0. CSS, cable paths and bounds share this camera.
export function framePose(
  {yaw, pitch}: Pose,
  width: number,
  height: number,
  withLeads = true,
  fixedScale?: number,
) {
  const cy = Math.cos(yaw * rad), sy = Math.sin(yaw * rad);
  const cp = Math.cos(pitch * rad), sp = Math.sin(pitch * rad);
  const hasFixed = typeof fixedScale === "number" && Number.isFinite(fixedScale) && fixedScale > 0;
  const perspective = hasFixed
    ? 1 / lens
    : Math.min(1, (sy * sy + sp * sp) / Math.sin(tilt * rad) ** 2) / lens;
  function project(x: number, y: number, z: number) {
    const depth = z * cy - x * sy;
    const divisor = 1 - (depth * cp - y * sp) * perspective;
    return {u: (x * cy + z * sy) / divisor, v: (y * cp + depth * sp) / divisor, divisor};
  }
  let left = 0, right = 0, top = 0, bottom = 0;
  function include(x: number, y: number, z: number) {
    const {u, v} = project(x, y, z);
    left = Math.min(left, u);
    right = Math.max(right, u);
    top = Math.min(top, v);
    bottom = Math.max(bottom, v);
  }
  for (const x of [-shell.width / 2, shell.width / 2]) {
    for (const z of [-shell.depth / 2, shell.depth / 2]) {
      for (const y of [-shell.height / 2, shell.height / 2]) include(x, y, z);
    }
  }
  // Keep the same envelope across link changes. Plugs must never resize the case.
  if (withLeads) {
    for (const x of [-310, 291]) {
      include(x, 26, shell.depth / 2 + 85);
      include(x, 145, shell.depth / 2 + 140);
    }
  }
  const margin = withLeads ? 12 : 0;
  const scale = hasFixed
    ? fixedScale
    : Math.min((width - margin) / (right - left), (height - margin) / (bottom - top), 0.33);
  const x = hasFixed ? 0 : -scale * (left + right) / 2;
  const y = hasFixed ? 0 : -scale * (top + bottom) / 2 - (withLeads ? 2 : 0);
  const lensTransform = perspective > 1e-7 ? `perspective(${1 / perspective}px)` : "";
  const transform = `translate(${x}px,${y}px) scale3d(${scale},${scale},${scale}) ${lensTransform} rotateX(${-pitch}deg) rotateY(${yaw}deg)`;
  return {scale, x, y, width: (right - left) * scale, height: (bottom - top) * scale, transform, project};
}

// Project the hanging cubic into a camera-facing plane through its connector.
// One continuous path keeps its round section and fade even at a grazing angle.
export function projectCord(project: ReturnType<typeof framePose>["project"],
  x: number, y: number, z: number, side: number, spread: number) {
  const start = project(x, y, z);
  function point(dx: number, dy: number, dz: number) {
    const p = project(x + dx, y + dy, z + side * dz);
    return [(p.u - start.u) * start.divisor, (p.v - start.v) * start.divisor];
  }
  const a = point(0, 0, 52);
  const b = point(spread, 16, 81);
  const end = point(spread * 1.12, 125, 84);
  return {d: `M0,0C${a} ${b} ${end}`, end};
}

export function useChassisOrbit(view: Perspective, manual: boolean, onCamera: (v: Perspective, manual: boolean) => void,
  select: (port: string) => void) {
  const stage = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const pose = useRef(presetPose(view, 0));
  const drag = useRef<Drag | null>(null);
  const frame = useRef(0);
  const size = useRef({width: 0, height: 0});

  function paint(next: Pose) {
    pose.current = next;
    const {width, height} = size.current;
    if (!body.current || width < 16 || height < 16) return;
    const {transform, project} = framePose(next, width, height, true, stableOrbitScale(width, height));
    body.current.style.transform = transform;
    // Walls are flat planes in one preserve-3d context, so a wall turned away from the
    // camera still paints straight across the slab and cannot be clipped by it. The pose
    // is known here, so whatever faces away is dropped instead of fought with.
    body.current.dataset.facing = visibleFace(next);
    const cy = Math.cos(next.yaw * rad), sy = Math.sin(next.yaw * rad);
    const cp = Math.cos(next.pitch * rad);
    const toward = (face: string) =>
      cp * (face === "rear" ? cy : face === "front" ? -cy : face === "left" ? -sy : face === "right" ? sy : 1);
    for (const wall of body.current.querySelectorAll<HTMLElement>("[data-face]")) {
      const face = wall.dataset.face!;
      if (face !== "top") wall.style.visibility = toward(face) > 1e-3 ? "" : "hidden";
    }
    for (const cord of body.current.querySelectorAll<SVGSVGElement>(".bk-cord")) {
      const {x, y, z, side, spread} = cord.dataset;
      const {d, end} = projectCord(project, Number(x), Number(y), Number(z), Number(side), Number(spread));
      const angle = -next.yaw - (side === "-1" ? 180 : 0);
      cord.style.transform = `translateZ(calc(var(--length) + 1px)) rotateY(${angle}deg) rotateX(${next.pitch}deg)`;
      cord.querySelector("path")!.setAttribute("d", d);
      const fade = cord.querySelector("linearGradient")!;
      fade.setAttribute("x2", String(end[0]));
      fade.setAttribute("y2", String(end[1]));
    }
  }

  useLayoutEffect(() => {
    const el = stage.current!;
    function resize() {
      size.current = {width: el.clientWidth, height: el.clientHeight};
      paint(pose.current);
    }
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  useLayoutEffect(() => {
    if (manual) return;
    const start = pose.current;
    const end = presetPose(view, start.yaw);
    const distance = Math.max(Math.abs(end.yaw - start.yaw), Math.abs(end.pitch - start.pitch));
    const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
    if (motion.matches || distance < 0.01) {
      paint(end);
      return;
    }
    const duration = 290 + 2 * distance;
    const begin = performance.now();
    function turn(now: number) {
      const t = Math.max(0, Math.min(1, (now - begin) / duration));
      const progress = t * t * t * (10 - 15 * t + 6 * t * t);
      paint({yaw: start.yaw + (end.yaw - start.yaw) * progress,
        pitch: start.pitch + (end.pitch - start.pitch) * progress});
      if (t < 1) frame.current = requestAnimationFrame(turn);
    }
    function finish() {
      cancelAnimationFrame(frame.current);
      paint(end);
    }
    frame.current = requestAnimationFrame(turn);
    motion.addEventListener("change", finish);
    return () => {
      cancelAnimationFrame(frame.current);
      motion.removeEventListener("change", finish);
    };
  }, [view, manual]);

  function pointerDown(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0 || !event.isPrimary || drag.current) return;
    const target = event.target as Element;
    const port = target.closest("[data-port]")?.getAttribute("data-port") ?? undefined;
    const face = target.closest("[data-face]")?.getAttribute("data-face") as Perspective | null;
    drag.current = {id: event.pointerId, x: event.clientX, y: event.clientY, start: pose.current, moved: false,
      // At exactly 90 degrees some browsers hit the stage instead of its transformed lid.
      port, face: face ?? (view === "top" ? "top" : undefined)};
    event.currentTarget.setPointerCapture(event.pointerId);
  }

  function pointerMove(event: PointerEvent<HTMLDivElement>) {
    const d = drag.current;
    if (!d || d.id !== event.pointerId) return;
    const dx = event.clientX - d.x, dy = event.clientY - d.y;
    if (!d.moved) {
      const intent = dragIntent(dx, dy, event.pointerType === "touch");
      if (intent === "tap") return;
      if (intent === "scroll") {
        drag.current = null;
        return;
      }
      d.moved = true;
      event.currentTarget.dataset.dragging = "true";
      cancelAnimationFrame(frame.current);
      d.start = pose.current;
    }
    const {width, height} = size.current;
    paint(orbitPose(d.start, dx, event.pointerType === "touch" ? 0 : dy, width, height));
  }

  function pointerEnd(event: PointerEvent<HTMLDivElement>) {
    const d = drag.current;
    if (!d || d.id !== event.pointerId) return;
    drag.current = null;
    delete event.currentTarget.dataset.dragging;
    if (d.moved) {
      onCamera(visibleFace(pose.current), true);
    } else if (event.type === "pointerup" && Math.hypot(event.clientX - d.x, event.clientY - d.y) < 5) {
      if (d.port) select(d.port);
      else if (d.face) onCamera(tappedView(d.face, d.start, manual, view), false);
    }
  }

  function keyDown(event: KeyboardEvent<HTMLDivElement>) {
    const {yaw, pitch} = pose.current;
    if (event.ctrlKey || event.altKey || event.metaKey || drag.current) return;
    let next: Pose;
    switch (event.key) {
      case "ArrowLeft": next = {yaw: yaw - 15, pitch}; break;
      case "ArrowRight": next = {yaw: yaw + 15, pitch}; break;
      case "ArrowUp": next = {yaw, pitch: clampPitch(pitch + 10)}; break;
      case "ArrowDown": next = {yaw, pitch: clampPitch(pitch - 10)}; break;
      case "Home":
      case "Enter":
        event.preventDefault();
        onCamera(event.key === "Home" || view === "front" ? "rear" : "front", false);
        return;
      default: return;
    }
    event.preventDefault();
    cancelAnimationFrame(frame.current);
    paint(next);
    onCamera(visibleFace(next), true);
  }

  return {stage, body, controls: {onPointerDown: pointerDown, onPointerMove: pointerMove,
    onPointerUp: pointerEnd, onPointerCancel: pointerEnd, onLostPointerCapture: pointerEnd, onKeyDown: keyDown}};
}
