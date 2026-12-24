import { tr } from "../../i18n/index.ts";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { expectObject, HttpError, httpEventSource, httpGet, httpPost } from "../../lib/http";
import { requestToolsConfirm } from "../../lib/confirm";
import { fmtBytes, fmtTime } from "../../lib/format";

// ---- shared helpers ----

export class ToolError extends HttpError {
  constructor(status: number, message: string) {
    super(status, message);
    this.name = "ToolError";
  }
}

function wrapToolError(err: unknown): never {
  if (err instanceof HttpError) {
    const msg = err.message && err.message.length < 120 ? err.message : err.status === 429 ? tr("正在处理上一个请求") : tr("请求失败");
    throw new ToolError(err.status, msg);
  }
  throw err;
}

function validateJsonShape<T>(raw: unknown, label: string): T {
  if (Array.isArray(raw)) return raw as unknown as T;
  return expectObject(raw, label) as unknown as T;
}

export async function getJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  try {
    return await httpGet<T>(url, {
      cache: "no-store",
      signal,
      parse: (raw) => validateJsonShape<T>(raw, tr("工具接口响应")),
    });
  } catch (err) {
    wrapToolError(err);
  }
}

export async function postJSON<T>(url: string, body: unknown, token?: string, signal?: AbortSignal): Promise<T> {
  try {
    return await httpPost<T>(url, body as Record<string, unknown>, {
      confirmToken: token,
      signal,
      parse: (raw) => validateJsonShape<T>(raw, tr("工具操作响应")),
    });
  } catch (err) {
    wrapToolError(err);
  }
}

export type ConfirmOp =
  | "docker.stop"
  | "docker.restart"
  | "capture.start"
  | "storage.scan"
  | "snapshot.restore"
  | "dns.rewrite"
  | "samba.write"
  | "cron.write";

/** How long a button stays armed. The router keeps the confirmation for 60 seconds. */
export const GUARD_ARMED_MS = 20_000;

export async function requestConfirm(
  op: ConfirmOp,
  target: string,
  signal?: AbortSignal,
  extra?: Record<string, unknown>,
): Promise<string> {
  try {
    return await requestToolsConfirm(op, target, signal, extra);
  } catch (err) {
    wrapToolError(err);
  }
}

/** One confirmed action from its first press: the token on its way, what it is for, and the switch that calls it off. */
export interface GuardTicket {
  seq: number;
  target: string;
  token: Promise<string>;
  ctrl: AbortController;
}

/**
 * Runs a confirmed action once its token arrives, unless it was called off
 * meanwhile. `live` is asked at that moment, not when the button was pressed:
 * the panel may be gone or showing another target by then. Returns whether
 * the action ran.
 */
export async function runGuarded(ticket: GuardTicket, live: () => boolean, run: (token: string, signal: AbortSignal) => void | Promise<void>): Promise<boolean> {
  const token = await ticket.token;
  if (ticket.ctrl.signal.aborted || !live()) return false;
  await run(token, ticket.ctrl.signal);
  return true;
}

/**
 * Two-step confirmation shared by every risky tool action: the first press
 * arms the button and fetches the server token, the second (at least 400 ms
 * later) runs it. A token that cannot be fetched disarms at once and reports
 * the failure. `running` names the action from the second press until its
 * work settles, and nothing else can be pressed meanwhile.
 *
 * The action is cancellable from the first press on. `disarm`, a changed
 * target and leaving the panel all call it off, including in the gap between
 * the second press and the token arriving, and the signal handed to `run`
 * ends work that has already started.
 */
export function useGuardedAction(scope?: string) {
  const [armed, setArmed] = useState<string | null>(null);
  const [running, setRunning] = useState<string | null>(null);
  useDeferPageUpdate(!!armed || !!running);
  const busy = useRef(false);
  const armedAt = useRef(0);
  const mounted = useRef(false);
  const seq = useRef(0);
  const pending = useRef<GuardTicket | null>(null);
  const current = useRef<GuardTicket | null>(null); // confirmed, token or work still outstanding
  const timer = useRef<number | null>(null);
  const unarm = useCallback(() => {
    if (timer.current != null) window.clearTimeout(timer.current);
    timer.current = null;
    pending.current = null;
    if (mounted.current) setArmed(null);
  }, []);
  const disarm = useCallback(() => {
    seq.current++;
    pending.current?.ctrl.abort();
    current.current?.ctrl.abort();
    current.current = null;
    unarm();
  }, [unarm]);
  // Invalidate before a queued token callback can run after a target change.
  useLayoutEffect(() => {
    mounted.current = true;
    setArmed(null);
    window.addEventListener("pagehide", disarm);
    return () => {
      window.removeEventListener("pagehide", disarm);
      mounted.current = false;
      disarm();
    };
  }, [disarm, scope]);
  const press = useCallback(
    (
      key: string,
      op: ConfirmOp,
      target: string,
      run: (token: string, signal: AbortSignal) => void | Promise<void>,
      fail?: (e: unknown) => void,
      extra?: Record<string, unknown>,
    ) => {
      if (busy.current) return;
      const targetKey = extra ? `${target}|${JSON.stringify(extra)}` : target;
      if (armed !== key || pending.current?.target !== targetKey) {
        disarm();
        armedAt.current = Date.now();
        const ctrl = new AbortController();
        const ticket: GuardTicket = { seq: ++seq.current, target: targetKey, ctrl, token: requestConfirm(op, target, ctrl.signal, extra) };
        pending.current = ticket;
        ticket.token.catch((e) => {
          // Still waiting for the second press: the button must not stay armed.
          if (pending.current !== ticket) return;
          unarm();
          if (!ctrl.signal.aborted) fail?.(e);
        });
        setArmed(key);
        timer.current = window.setTimeout(disarm, GUARD_ARMED_MS);
        return;
      }
      if (Date.now() - armedAt.current < 400 || !pending.current) return;
      const ticket = pending.current;
      unarm();
      current.current = ticket;
      busy.current = true;
      setRunning(key);
      runGuarded(ticket, () => mounted.current && seq.current === ticket.seq, run)
        .catch((e) => {
          if (mounted.current && !ticket.ctrl.signal.aborted) fail?.(e);
        })
        .finally(() => {
          busy.current = false;
          if (current.current === ticket) current.current = null;
          if (mounted.current) setRunning(null);
        });
    },
    [armed, disarm, unarm],
  );
  return { armed, running, press, disarm };
}

export function errorText(e: unknown): string {
  if (e instanceof DOMException && e.name === "AbortError") return tr("已取消");
  return e instanceof Error && e.message ? e.message : tr("请求失败");
}

export { fmtBytes, fmtTime };

// ---- audit ----

export type AuditLevel = "info" | "notice" | "warn" | "critical";
export interface AuditEvent {
  id: string;
  ts: number;
  category: string;
  level: AuditLevel;
  summary: string;
  fields?: Record<string, string>;
}
export interface AuditPage {
  events: AuditEvent[];
  next?: string;
  counts?: Partial<Record<AuditLevel, number>>;
  complete: boolean;
  dropped: number;
  failed: number;
}

export const AUDIT_LEVELS: ReadonlyArray<{ id: AuditLevel; label: string }> = [
  { id: "critical", label: tr("严重") },
  { id: "warn", label: tr("警告") },
  { id: "notice", label: tr("注意") },
  { id: "info", label: tr("记录") },
];

export const AUDIT_CATEGORIES: ReadonlyArray<{ id: string; label: string }> = [
  { id: "", label: tr("全部类别") },
  { id: "operation", label: tr("高危操作") },
  { id: "safeops", label: tr("变更回滚") },
  { id: "device", label: tr("陌生设备") },
  { id: "disk", label: tr("硬盘唤醒") },
  { id: "container", label: tr("容器异常") },
  { id: "autopilot", label: tr("自动切换") },
];

export function auditCategoryLabel(id: string): string {
  return AUDIT_CATEGORIES.find((c) => c.id === id)?.label ?? id;
}

export function auditQueryURL(q: { hours: number; category: string; levels: AuditLevel[]; before?: string; now?: number }): string {
  const now = q.now ?? Date.now();
  const p = new URLSearchParams({ since: String(now - q.hours * 3600_000), limit: "50" });
  if (q.category) p.set("category", q.category);
  if (q.levels.length > 0 && q.levels.length < AUDIT_LEVELS.length) p.set("level", q.levels.join(","));
  if (q.before) p.set("before", q.before);
  return `/api/v1/audit?${p}`;
}

// ---- docker ----

export interface DockerHistPoint {
  t: number;
  cpu: number;
  mem: number;
  rx?: number;
  tx?: number;
}
export interface DockerInspect {
  name: string;
  protection: "" | "locked" | "guarded";
  envKeys: string[];
  restartPolicy: string;
  restartCount: number;
  startedAt: string;
  privileged: boolean;
  health?: string;
}
export interface CaddyRoute {
  hosts: string[];
  upstreams: string[];
  imports?: string[];
  kind: "proxy" | "static" | "redirect" | "other";
  streaming?: boolean;
}

/** Containers whose stop and restart need a server confirmation. Mirrors dockerProtection in the agent. */
export function dockerProtection(name: string): "" | "locked" | "guarded" {
  if (name === "caddy-tls") return "locked";
  if (name === "home-assistant" || name === "go2rtc") return "guarded";
  return "";
}

// ---- storage ----

export interface UsageEntry {
  name: string;
  kb: number;
  dir: boolean;
}
export interface UsageResult {
  root: "nvme" | "sata";
  path: string;
  totalKb: number;
  entries: UsageEntry[];
  otherKb?: number;
  scannedAt: number;
  tookMs: number;
  /** du reported an error: sizes are a lower bound and the result was not stored. */
  partial?: boolean;
}
export interface WakeEvent {
  ts: number;
  reads: number;
  writes: number;
  readKb: number;
  writeKb: number;
  holders: string[];
  internal?: string;
  /** The drive was only presumed asleep after a long silence. */
  inferred?: boolean;
}
export interface WakeReport {
  state: string;
  events: WakeEvent[];
  sampledAt?: number;
  lastIoAt?: number;
  stat?: { readIos: number; writeIos: number };
}
export interface SmartAttr {
  id?: number;
  name: string;
  value?: string;
  worst?: string;
  thresh?: string;
  raw: string;
  failed?: boolean;
}
export interface SmartReport {
  disk: string;
  state: string;
  attrs: SmartAttr[];
  /** Vendor remaining-life attribute, already normalized to 0-100. */
  healthPct?: number;
  readAt?: number;
}
export interface SambaSession {
  ip: string;
  name?: string;
  conns: number;
  inBytes: number;
  outBytes: number;
}

/** Share of each entry within its directory, largest first, for the space map. */
export function usageTiles(res: UsageResult): Array<{ name: string; kb: number; dir: boolean; share: number; other?: boolean }> {
  const listed = res.entries.reduce((s, e) => s + e.kb, 0) + (res.otherKb ?? 0);
  const total = Math.max(res.totalKb, listed, 1);
  const tiles: Array<{ name: string; kb: number; dir: boolean; share: number; other?: boolean }> = res.entries
    .filter((e) => e.kb > 0)
    .map((e) => ({ ...e, share: e.kb / total }));
  if (res.otherKb) tiles.push({ name: tr("其他"), kb: res.otherKb, dir: false, share: res.otherKb / total, other: true });
  return tiles;
}

// ---- snapshots ----

export interface SnapshotResource {
  id: string;
  label: string;
  restore: boolean;
}
export interface ConfigSnapshot {
  id: string;
  ts: number;
  note?: string;
  files: Array<{ id: string; bytes: number; hash: string; redacted?: boolean }>;
}
export interface SnapshotDiff {
  id: string;
  resource: string;
  restore: boolean;
  same: boolean;
  lines: Array<{ op: " " | "+" | "-" | "@"; text: string }>;
}

// ---- kernel tools ----

export interface ConntrackRow {
  family: string;
  proto: string;
  state?: string;
  ttl: number;
  src: string;
  dst: string;
  sport?: number;
  dport?: number;
  replySrc?: string;
  replyDst?: string;
  outBytes: number;
  inBytes: number;
  assured?: boolean;
  unreplied?: boolean;
  mark?: string;
  srcName?: string;
}
export interface ConntrackPage {
  total: number;
  matched: number;
  page: number;
  size: number;
  rows: ConntrackRow[];
  /** The table was longer than the router reads: counts cover the part that was read. */
  partial?: boolean;
}
export interface CaptureTemplate {
  id: string;
  label: string;
  needIp?: boolean;
}
export interface TraceHop {
  ttl: number;
  ip?: string;
  ms?: number;
  scope?: "lan" | "cgnat" | "public";
  lost?: boolean;
}
export interface MdnsService {
  name: string;
  type: string;
  host?: string;
  addrs: string[];
  port?: number;
  txtKeys?: string[];
}

export function endpoint(addr: string, port?: number): string {
  if (!port) return addr;
  return addr.includes(":") ? `[${addr}]:${port}` : `${addr}:${port}`;
}

/**
 * Server-sent events that stop with the component. Returns a closer; calling
 * it, or unmounting, ends the stream and with it the work on the router.
 */
export function openStream<T>(url: string, onMessage: (msg: T) => void, onEnd: (reason: "closed" | "error") => void): () => void {
  const handle = httpEventSource<T>(url, {
    onMessage: (msg) => onMessage(msg),
    onError: () => onEnd("error"),
    onClose: () => onEnd("closed"),
  });
  return () => handle.close();
}
