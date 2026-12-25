import { tr } from "../../i18n/index.ts";
import { expectObject, httpRaw, isRecord } from "../../lib/http.ts";
import { withConfirm } from "../../lib/confirm.ts";
import { networkChange } from "../networkChange.ts";
import type { DelayResult } from "../monitor.ts";
import type { FanCommand, FanTelemetry, MihomoMode } from "../../types/network.ts";
import { canCloseFlow } from "../telemetryNormalize.ts";
import {
  parseFloorplanLayout,
  parsePinsRecord,
  type FloorplanLayoutConfig,
} from "../../features/topology/floorplan/floorplanCalc.ts";

function warnNonAbort(scope: string, err: unknown): void {
  if (err instanceof DOMException && err.name === "AbortError") return;
  if (err instanceof Error && err.name === "AbortError") return;
  console.warn(`[${scope}]`, err);
}

async function parseActionOk(res: Response): Promise<boolean> {
  if (!res.ok) return false;
  try {
    const raw: unknown = await res.json();
    return isRecord(raw) && raw.ok === true;
  } catch (err) {
    warnNonAbort("parseActionOk", err);
    return false;
  }
}

export async function sendLiveDockerAction(
  containerId: string,
  action: "start" | "stop" | "restart",
  confirmToken?: string,
  options?: { requireConfirm?: boolean; signal?: AbortSignal }
): Promise<boolean> {
  try {
    if (confirmToken || (options?.requireConfirm && (action === "stop" || action === "restart"))) {
      return await withConfirm(
        `docker.${action}`,
        containerId,
        async (token, signal) => {
          const res = await httpRaw(`/api/v1/docker/${encodeURIComponent(containerId)}/${action}`, {
            method: "POST",
            confirmToken: token,
            signal,
          });
          return await parseActionOk(res);
        },
        options?.signal,
        confirmToken
      );
    }
    const res = await httpRaw(`/api/v1/docker/${encodeURIComponent(containerId)}/${action}`, {
      method: "POST",
      signal: options?.signal,
    });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveDockerAction", err);
    return false;
  }
}

export async function sendLiveMihomoMode(mode: MihomoMode): Promise<boolean> {
  try {
    const res = await withConfirm("proxy-mode", mode.toLowerCase(), (token) =>
      httpRaw("/api/v1/mihomo/mode", {
        method: "POST",
        body: { mode },
        confirmToken: token,
      })
    );
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveMihomoMode", err);
    return false;
  }
}

export async function sendLiveMihomoSelect(group: string, name: string): Promise<boolean> {
  try {
    const res = await httpRaw("/api/v1/mihomo/select", {
      method: "POST",
      body: { group, name },
    });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveMihomoSelect", err);
    return false;
  }
}

export async function sendLiveMihomoDelay(group?: string): Promise<DelayResult> {
  if (group !== undefined && (typeof group !== "string" || !group.trim())) return "failed";
  try {
    const res = await httpRaw("/api/v1/mihomo/delay", {
      method: "POST",
      body: group ? { group } : {},
    });
    if (!res.ok) return "failed";
    const result = expectObject(await res.json(), tr("节点测速响应"));
    return result.ok === true ? "done" : result.partial === true ? "partial" : "failed";
  } catch (err) {
    warnNonAbort("sendLiveMihomoDelay", err);
    return "failed";
  }
}

export async function closeLiveMihomoConnection(id?: string): Promise<boolean> {
  try {
    if (id !== undefined && !canCloseFlow({ id })) return false;
    const res = await httpRaw("/api/v1/mihomo/connections/close", {
      method: "POST",
      body: id ? { id } : { all: true },
    });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("closeLiveMihomoConnection", err);
    return false;
  }
}

export async function fetchLiveDockerLogs(
  id: string,
  tail = 80,
  signal?: AbortSignal
): Promise<{ ok: boolean; lines: string[] }> {
  try {
    const res = await httpRaw(`/api/v1/docker/${encodeURIComponent(id)}/logs?tail=${tail}`, {
      cache: "no-store",
      signal,
    });
    if (!res.ok) return { ok: false, lines: [] };
    const data = expectObject(await res.json(), tr("容器日志"));
    return { ok: Boolean(data.ok), lines: Array.isArray(data.lines) ? (data.lines as string[]) : [] };
  } catch (err) {
    warnNonAbort("fetchLiveDockerLogs", err);
    return { ok: false, lines: [] };
  }
}

export interface LiveDnsLookupResult {
  ok: boolean;
  domain: string;
  ips: string[];
  isFakeIp: boolean;
  elapsedMs: number;
  raw?: string;
}

export async function runLiveDnsLookup(domain: string): Promise<LiveDnsLookupResult | null> {
  try {
    const res = await httpRaw(`/api/v1/dns/lookup?domain=${encodeURIComponent(domain)}`, { cache: "no-store" });
    if (!res.ok) return null;
    const obj = expectObject(await res.json(), tr("DNS 查询"));
    return obj as unknown as LiveDnsLookupResult;
  } catch (err) {
    warnNonAbort("runLiveDnsLookup", err);
    return null;
  }
}

export async function updateLiveMihomoRules(): Promise<boolean> {
  try {
    const res = await httpRaw("/api/v1/mihomo/rules/update", { method: "POST" });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("updateLiveMihomoRules", err);
    return false;
  }
}

export async function sendLiveNikkiAction(
  action: "start" | "stop" | "restart" | "update_subscription"
): Promise<{ ok: boolean; output?: string }> {
  try {
    const res = await withConfirm("nikki-op", action, (token) =>
      httpRaw("/api/v1/nikki/action", {
        method: "POST",
        body: { action },
        confirmToken: token,
      })
    );
    if (!res.ok) return { ok: false };
    const data = expectObject(await res.json(), tr("代理内核控制"));
    return { ok: data.ok === true, output: typeof data.output === "string" ? data.output : undefined };
  } catch (err) {
    warnNonAbort("sendLiveNikkiAction", err);
    return { ok: false };
  }
}

export async function fetchLiveNikkiRules(): Promise<{
  ok: boolean;
  rules: string[];
  version: string;
  error?: string;
}> {
  try {
    const res = await httpRaw("/api/v1/nikki/rules", { cache: "no-store" });
    if (!res.ok) return { ok: false, rules: [], version: "", error: `HTTP ${res.status}` };
    const d = expectObject(await res.json(), tr("代理内核规则"));
    return {
      ok: d.ok !== false,
      rules: Array.isArray(d.rules) ? (d.rules as string[]) : [],
      version: typeof d.version === "string" ? d.version : "",
      error: typeof d.error === "string" ? d.error : undefined,
    };
  } catch (e) {
    warnNonAbort("fetchLiveNikkiRules", e);
    return { ok: false, rules: [], version: "", error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function saveLiveNikkiRules(
  rules: string[],
  version?: string
): Promise<{ ok: boolean; status: number; rules?: string[]; version?: string; error?: string }> {
  try {
    const res = await networkChange("/api/v1/nikki/rules", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ rules, version }),
    });
    let data: Record<string, unknown> = {};
    try {
      const parsed: unknown = await res.json();
      if (isRecord(parsed)) data = parsed;
    } catch (err) {
      warnNonAbort("saveLiveNikkiRules.json", err);
    }
    return {
      ok: res.ok && data.ok === true,
      status: res.status,
      rules: Array.isArray(data.rules) ? (data.rules as string[]) : undefined,
      version: typeof data.version === "string" ? data.version : undefined,
      error:
        (typeof data.error === "string" ? data.error : undefined) ||
        (!res.ok ? tr("保存失败 (HTTP {0})", res.status) : data.ok !== true ? tr("服务端返回无效响应") : undefined),
    };
  } catch (e) {
    warnNonAbort("saveLiveNikkiRules", e);
    return { ok: false, status: 0, error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function sendLiveClientAlias(mac: string, alias: string): Promise<boolean> {
  try {
    const res = await httpRaw("/api/v1/clients/alias", {
      signal: AbortSignal.timeout(10000),
      method: "POST",
      body: { mac, alias },
    });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveClientAlias", err);
    return false;
  }
}

export async function sendLiveDhcpStatic(
  mac: string,
  ip: string,
  name: string,
  pin: boolean
): Promise<boolean> {
  try {
    const res = await networkChange("/api/v1/dhcp/static", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ mac, ip, name, pin }),
    });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveDhcpStatic", err);
    return false;
  }
}

export async function sendLiveServiceAction(
  name: string,
  action: "start" | "stop" | "restart"
): Promise<boolean> {
  try {
    const send = (token?: string) =>
      httpRaw("/api/v1/service", {
        method: "POST",
        body: { name, action },
        confirmToken: token,
      });
    const res =
      action === "stop" || action === "restart"
        ? await withConfirm("service-stop", `${name}:${action}`, (token) => send(token))
        : await send();
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveServiceAction", err);
    return false;
  }
}

export async function saveLiveSqm(enabled: boolean, downKbps: number, upKbps: number): Promise<boolean | "restored"> {
  try {
    const res = await networkChange("/api/v1/system/sqm", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ enabled, downKbps, upKbps }),
    });
    if (!res.ok) return false;
    const result = expectObject(await res.json(), tr("SQM 变更响应"));
    return result.rolledBack === true ? "restored" : result.ok === true;
  } catch (err) {
    warnNonAbort("saveLiveSqm", err);
    return false;
  }
}

export async function controlFan(command: FanCommand): Promise<FanTelemetry> {
  const res = await httpRaw("/api/v1/system/fan", {
    method: "POST",
    body: command as Record<string, unknown>,
    signal: AbortSignal.timeout(6000),
  });
  const data = expectObject(await res.json(), tr("风扇控制响应"));
  const fan = isRecord(data.fan) ? (data.fan as unknown as FanTelemetry) : undefined;
  if (!res.ok || data.ok !== true || !fan?.available) {
    throw new Error(typeof data.error === "string" && data.error ? data.error : tr("风扇控制器未确认"));
  }
  return fan;
}

export async function sendLiveWanReconnect(): Promise<boolean> {
  try {
    const res = await withConfirm("wan-reconnect", "wan", (token) =>
      httpRaw("/api/v1/system/wan-reconnect", { method: "POST", confirmToken: token })
    );
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveWanReconnect", err);
    return false;
  }
}

export async function sendLiveReboot(): Promise<boolean> {
  try {
    const res = await withConfirm("reboot", "router", (token) =>
      httpRaw("/api/v1/system/reboot", { method: "POST", confirmToken: token })
    );
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("sendLiveReboot", err);
    return false;
  }
}

export interface LiveSpeedTestResult {
  hasResult: boolean;
  downMbps: number;
  upMbps: number;
  latencyMs: number;
  jitterMs: number;
  server: string;
  isp: string;
  timestamp: string;
}

export async function fetchLastSpeedTest(): Promise<LiveSpeedTestResult | null> {
  try {
    const res = await httpRaw("/api/v1/speedtest", { cache: "no-store" });
    if (!res.ok) return null;
    const ct = res.headers.get("content-type") ?? "";
    if (!ct.includes("application/json")) return null;
    return expectObject(await res.json(), tr("最近测速")) as unknown as LiveSpeedTestResult;
  } catch (err) {
    warnNonAbort("fetchLastSpeedTest", err);
    return null;
  }
}

export async function runLiveSpeedTest(signal?: AbortSignal): Promise<LiveSpeedTestResult | null> {
  try {
    const res = await httpRaw("/api/v1/speedtest", { method: "POST", signal });
    if (!res.ok) return null;
    const ct = res.headers.get("content-type") ?? "";
    if (!ct.includes("application/json")) return null;
    return expectObject(await res.json(), tr("测速响应")) as unknown as LiveSpeedTestResult;
  } catch (err) {
    warnNonAbort("runLiveSpeedTest", err);
    return null;
  }
}

export interface SpeedSample {
  ms: number;
  mbps: number;
}

export interface LiveSpeedHistoryItem {
  downSamples?: SpeedSample[];
  upSamples?: SpeedSample[];
  id: string;
  type: "lan" | "wan" | "proxy";
  timestamp: string;
  tsMs?: number;
  downMbps: number;
  upMbps: number | null;
  /** Data the test itself used; absent on older records. */
  downBytes?: number;
  upBytes?: number;
  latencyMs: number;
  jitterMs: number;
  target: string;
  room?: string;
  pointX?: number;
  pointY?: number;
  device?: string;
  note?: string;
  source?: string;
}

export type FloorplanPinsPayload = Record<string, { x: number; y: number }>;

export interface FloorplanSurveyRecord {
  id: string;
  xMm: number;
  yMm: number;
  band: "5g" | "2.4g" | string;
  uplinkNode: string;
  ifname: string;
  ssid: string;
  rssiDbm: number;
  noiseDbm: number;
  snrDb: number;
  txPowerDbm: number;
  clientMac: string;
  clientName: string;
  samplesJson: string;
  apXMm: number;
  apYMm: number;
  stale: boolean;
  measuredAt: number;
}

export interface FloorplanConfigPayload {
  pins: FloorplanPinsPayload;
  isDefault: boolean;
  txPower5gDbm: number;
  txPower24gDbm: number;
  surveys: FloorplanSurveyRecord[];
}

export async function fetchFloorplanLayout(): Promise<FloorplanLayoutConfig | null> {
  try {
    const res = await httpRaw("/floorplan-layout.json", { cache: "no-store" });
    if (!res.ok) return null;
    const ct = res.headers.get("content-type") ?? "";
    if (!ct.includes("application/json") && !ct.includes("text/json")) {
      const text = await res.text();
      if (!text.trim().startsWith("{")) return null;
      return parseFloorplanLayout(JSON.parse(text));
    }
    const raw: unknown = await res.json();
    return parseFloorplanLayout(raw);
  } catch (err) {
    warnNonAbort("fetchFloorplanLayout", err);
    return null;
  }
}

export async function fetchFloorplanConfig(): Promise<FloorplanConfigPayload | null> {
  try {
    const res = await httpRaw("/api/v1/floorplan/config", { cache: "no-store" });
    if (!res.ok) return null;
    const data = expectObject(await res.json(), tr("户型图配置"));
    const pins = parsePinsRecord(data.pins);
    return {
      pins,
      isDefault: Boolean(data.isDefault),
      txPower5gDbm: typeof data.txPower5gDbm === "number" ? data.txPower5gDbm : 31,
      txPower24gDbm: typeof data.txPower24gDbm === "number" ? data.txPower24gDbm : 28,
      surveys: Array.isArray(data.surveys) ? (data.surveys as FloorplanSurveyRecord[]) : [],
    };
  } catch (err) {
    warnNonAbort("fetchFloorplanConfig", err);
    return null;
  }
}

export async function captureFloorplanSurvey(payload: {
  x: number;
  y: number;
  clientMac?: string;
}): Promise<{ ok: boolean; survey?: FloorplanSurveyRecord; code?: string; error?: string }> {
  // Fire lightweight traffic pings during AP capture so mobile Wi-Fi radio transmits fresh uplink frames
  let pingActive = true;
  const pingTimer = window.setInterval(() => {
    if (!pingActive) return;
    void httpRaw("/api/v1/health", { cache: "no-store" }).catch((err) => {
      warnNonAbort("captureFloorplanSurvey.healthPing", err);
    });
  }, 320);
  try {
    const res = await httpRaw("/api/v1/floorplan/surveys/capture", {
      method: "POST",
      body: payload,
    });
    const raw: unknown = await res.json().catch((err) => {
      warnNonAbort("captureFloorplanSurvey.json", err);
      return {};
    });
    const data = isRecord(raw) ? raw : {};
    if (res.ok && data.ok === true && isRecord(data.survey)) {
      return { ok: true, survey: data.survey as unknown as FloorplanSurveyRecord };
    }
    return {
      ok: false,
      code: typeof data.code === "string" ? data.code : undefined,
      error: (typeof data.error === "string" && data.error) || tr("点测失败 ({0})", res.status),
    };
  } catch (err) {
    warnNonAbort("captureFloorplanSurvey", err);
    return { ok: false, error: err instanceof Error ? err.message : tr("网络异常，点测失败") };
  } finally {
    pingActive = false;
    window.clearInterval(pingTimer);
  }
}

export async function deleteFloorplanSurvey(id?: string): Promise<boolean> {
  try {
    const qs = id ? `?id=${encodeURIComponent(id)}` : "?all=1";
    const res = await httpRaw(`/api/v1/floorplan/surveys${qs}`, { method: "DELETE" });
    return res.ok;
  } catch (err) {
    warnNonAbort("deleteFloorplanSurvey", err);
    return false;
  }
}

export async function markFloorplanSurveysMoved(): Promise<boolean> {
  try {
    const res = await httpRaw("/api/v1/floorplan/surveys/mark-moved", { method: "POST" });
    return res.ok;
  } catch (err) {
    warnNonAbort("markFloorplanSurveysMoved", err);
    return false;
  }
}

export interface FloorplanPresenceSensor {
  id: string;
  entityId: string;
  name: string;
  roomId: string;
  roomLabel: string;
  occupied: boolean;
  state: string;
  changedAt: number;
  lux?: number;
  batteryPct?: number;
}

export interface FloorplanPresencePayload {
  ok: boolean;
  source: string;
  updatedAt: number;
  sensors: FloorplanPresenceSensor[];
}

function parsePresenceSensor(raw: unknown): FloorplanPresenceSensor | null {
  if (!isRecord(raw)) return null;
  if (typeof raw.entityId !== "string" || !raw.entityId.trim()) return null;
  if (typeof raw.roomId !== "string" || !raw.roomId.trim()) return null;
  if (typeof raw.occupied !== "boolean") return null;
  const entityId = raw.entityId.trim();
  const roomId = raw.roomId.trim();
  const id = typeof raw.id === "string" && raw.id.trim() ? raw.id.trim() : entityId;
  return {
    id,
    entityId,
    name: typeof raw.name === "string" && raw.name ? raw.name : entityId,
    roomId,
    roomLabel: typeof raw.roomLabel === "string" ? raw.roomLabel : "",
    occupied: raw.occupied,
    state: typeof raw.state === "string" ? raw.state : raw.occupied ? "on" : "off",
    changedAt: typeof raw.changedAt === "number" && Number.isFinite(raw.changedAt) ? raw.changedAt : 0,
    ...(typeof raw.lux === "number" && Number.isFinite(raw.lux) ? { lux: raw.lux } : {}),
    ...(typeof raw.batteryPct === "number" && Number.isFinite(raw.batteryPct) ? { batteryPct: raw.batteryPct } : {}),
  };
}

export async function fetchFloorplanPresence(signal?: AbortSignal): Promise<FloorplanPresencePayload | null> {
  try {
    const res = await httpRaw("/api/v1/floorplan/presence", { cache: "no-store", signal });
    if (!res.ok) return null;
    const data = expectObject(await res.json(), tr("人在感知状态"));
    if (data.sensors !== undefined && !Array.isArray(data.sensors)) return null;
    const sensors = Array.isArray(data.sensors)
      ? data.sensors
          .map(parsePresenceSensor)
          .filter((item): item is FloorplanPresenceSensor => item !== null)
      : [];
    return {
      ok: Boolean(data.ok),
      source: typeof data.source === "string" && data.source ? data.source : "ha-recorder",
      updatedAt: typeof data.updatedAt === "number" && Number.isFinite(data.updatedAt) ? data.updatedAt : 0,
      sensors,
    };
  } catch (err) {
    warnNonAbort("fetchFloorplanPresence", err);
    return null;
  }
}

export async function fetchFloorplanPins(): Promise<FloorplanPinsPayload | null> {
  try {
    const res = await httpRaw("/api/v1/floorplan/pins", { cache: "no-store" });
    if (!res.ok) return null;
    const data = expectObject(await res.json(), tr("户型图点位"));
    const pins = parsePinsRecord(data.pins);
    if (Object.keys(pins).length > 0) return pins;
    return null;
  } catch (err) {
    warnNonAbort("fetchFloorplanPins", err);
    return null;
  }
}

export async function saveFloorplanPins(pins: FloorplanPinsPayload): Promise<boolean> {
  try {
    const res = await httpRaw("/api/v1/floorplan/pins", {
      method: "POST",
      body: pins as unknown as Record<string, unknown>,
    });
    return await parseActionOk(res);
  } catch (err) {
    warnNonAbort("saveFloorplanPins", err);
    return false;
  }
}

export interface SpeedHistoryResponse {
  ok: boolean;
  items?: LiveSpeedHistoryItem[];
  error?: string;
}

export async function fetchSpeedHistory(): Promise<SpeedHistoryResponse> {
  try {
    const res = await httpRaw("/api/v1/speed-history", { cache: "no-store" });
    if (!res.ok) return { ok: false, error: `HTTP ${res.status}` };
    const data = expectObject(await res.json(), tr("测速历史"));
    return { ok: true, items: Array.isArray(data.items) ? (data.items as LiveSpeedHistoryItem[]) : [] };
  } catch (e) {
    warnNonAbort("fetchSpeedHistory", e);
    return { ok: false, error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function addSpeedHistory(
  item: Omit<LiveSpeedHistoryItem, "id" | "timestamp" | "tsMs">
): Promise<SpeedHistoryResponse> {
  try {
    const res = await httpRaw("/api/v1/speed-history", {
      method: "POST",
      body: item as Record<string, unknown>,
    });
    if (!res.ok) return { ok: false, error: `HTTP ${res.status}` };
    const data = expectObject(await res.json(), tr("保存测速历史"));
    return { ok: true, items: Array.isArray(data.items) ? (data.items as LiveSpeedHistoryItem[]) : [] };
  } catch (e) {
    warnNonAbort("addSpeedHistory", e);
    return { ok: false, error: e instanceof Error ? e.message : tr("保存失败") };
  }
}

export async function deleteSpeedHistory(id?: string, clearAll = false): Promise<SpeedHistoryResponse> {
  try {
    const url = id
      ? `/api/v1/speed-history?id=${encodeURIComponent(id)}`
      : clearAll
        ? "/api/v1/speed-history?all=1"
        : "";
    if (!url) return { ok: false, error: tr("缺少删除参数") };
    const res = await httpRaw(url, { method: "DELETE" });
    if (!res.ok) return { ok: false, error: `HTTP ${res.status}` };
    const data = expectObject(await res.json(), tr("删除测速历史"));
    return { ok: true, items: Array.isArray(data.items) ? (data.items as LiveSpeedHistoryItem[]) : [] };
  } catch (e) {
    warnNonAbort("deleteSpeedHistory", e);
    return { ok: false, error: e instanceof Error ? e.message : tr("删除失败") };
  }
}

export interface LivePingResult {
  ok: boolean;
  ip: string;
  sent: number;
  received: number;
  lossPct: number;
  minMs: number;
  avgMs: number;
  maxMs: number;
  samples: number[];
}

export async function runLivePing(ip: string, count = 12, signal?: AbortSignal): Promise<LivePingResult | null> {
  try {
    const res = await httpRaw("/api/v1/ping", {
      method: "POST",
      body: { ip, count },
      signal,
    });
    if (!res.ok) return null;
    const ct = res.headers.get("content-type") ?? "";
    if (!ct.includes("application/json")) return null;
    return expectObject(await res.json(), tr("Ping 探测")) as unknown as LivePingResult;
  } catch (err) {
    warnNonAbort("runLivePing", err);
    return null;
  }
}

export interface LiveSecurityAlert {
  id: string;
  severity: "high" | "medium";
  kind: "spike" | "upload" | "fanout" | "blocked";
  title: string;
  detail: string;
  clientIp?: string;
  clientMac?: string;
  clientName?: string;
  metric: string;
  ratio?: number;
}

export interface LiveBlockedDomainRow {
  domain: string;
  rule: string;
  egress: string;
  hits: number;
  bytes: number;
  isProxy: boolean;
}

export interface LiveDirectPublicIPRow {
  ip: string;
  host?: string;
  country?: string;
  vendor?: string;
  vendorId?: string;
  color?: string;
  certDomain?: string;
  certOrg?: string;
  ptr?: string;
  source?: string;
  identified: boolean;
  proto?: string;
  egress?: string;
  isProxy: boolean;
  down: number;
  up: number;
  total: number;
  conns: number;
}

export interface LiveSecurityRadarResponse {
  ok: boolean;
  window: "1h" | "6h" | "24h";
  generatedAt: number;
  alertCount: number;
  blockedHits: number;
  blockedUnique: number;
  rawIpCount: number;
  identifiedIpCount: number;
  unidentifiedIpCount: number;
  vendorScanning: boolean;
  lastVendorScan: number;
  alerts: LiveSecurityAlert[];
  blockedDomains: LiveBlockedDomainRow[];
  directPublicIps: LiveDirectPublicIPRow[];
}

export async function fetchLiveSecurityRadar(
  window: "1h" | "6h" | "24h" = "24h",
  signal?: AbortSignal
): Promise<LiveSecurityRadarResponse | null> {
  try {
    const res = await httpRaw(`/api/v1/security/radar?window=${window}`, { cache: "no-store", signal });
    if (!res.ok) return null;
    return expectObject(await res.json(), tr("安全雷达")) as unknown as LiveSecurityRadarResponse;
  } catch (err) {
    warnNonAbort("fetchLiveSecurityRadar", err);
    return null;
  }
}
