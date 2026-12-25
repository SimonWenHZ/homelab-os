/**
 * Bilingual UI text. The Chinese source string is the key, English lives in ./en*.ts.
 *
 * The language is fixed before any other module is evaluated (see src/main.tsx),
 * so module level constants may call tr() too. Changing it reloads the page.
 */

import { safeLocalGet, safeLocalSet } from "../lib/storage.ts";

export type Lang = "zh" | "en";
export type LangPreference = Lang | "auto";
export type Messages = Readonly<Record<string, string>>;
export type TextArg = string | number | boolean | null | undefined;

export const LANG_STORAGE_KEY = "homelab-lang";

let lang: Lang = "zh";
let messages: Messages = {};
let serverText: ((text: string) => string) | null = null;

export function activateLang(
  next: Lang,
  dict: Messages = {},
  translateServer: ((text: string) => string) | null = null,
): void {
  lang = next;
  messages = dict;
  serverText = translateServer;
}

export function currentLang(): Lang {
  return lang;
}

/** BCP 47 tag for Intl and toLocaleString. */
export function localeTag(): string {
  return lang === "en" ? "en-US" : "zh-CN";
}

export function readLangPreference(): LangPreference {
  const saved = safeLocalGet(LANG_STORAGE_KEY);
  return saved === "zh" || saved === "en" ? saved : "auto";
}

export function resolveLang(pref: LangPreference, browserLangs: readonly string[]): Lang {
  if (pref !== "auto") return pref;
  const first = browserLangs[0]?.toLowerCase() ?? "";
  return first === "" || first.startsWith("zh") ? "zh" : "en";
}

export function saveLangPreference(pref: LangPreference): boolean {
  return safeLocalSet(LANG_STORAGE_KEY, pref);
}

function argText(value: TextArg): string {
  return value === null || value === undefined || typeof value === "boolean" ? "" : String(value);
}

/** Fills {0} placeholders, and {0|one|many} by the count in argument 0. */
export function fillText(template: string, args: readonly TextArg[]): string {
  if (args.length === 0) return template;
  return template.replace(/\{(\d+)(?:\|([^|{}]*)\|([^|{}]*))?\}/g, (whole, index: string, one?: string, many?: string) => {
    const i = Number(index);
    if (i >= args.length) return whole;
    if (one === undefined || many === undefined) return argText(args[i]);
    return argText(args[i]).replace(/,/g, "") === "1" ? one : many;
  });
}

/** Translates UI text. `source##hint` separates equal Chinese texts that differ in English. */
export function tr(source: string, ...args: TextArg[]): string {
  const template = lang === "zh" ? source.replace(/##.*$/, "") : (messages[source] ?? source.replace(/##.*$/, ""));
  return fillText(template, args);
}

/** Translates text produced by the agent. Unknown text, such as user data, is returned unchanged. */
export function trServer<T extends string | null | undefined>(text: T): T {
  if (!text || !serverText) return text;
  return serverText(text) as T;
}

// Fields that only ever hold text written by the agent. Fields a user can fill, such as
// name, alias, path, note and target, must never be added here.
const MESSAGE_KEYS = new Set([
  "conclusion", "conflict", "detail", "error", "evidence", "freezeReason", "hint", "kernelMessage", "message",
  "metric", "nftMessage", "persistErr", "reason", "summary", "title", "vendor", "warning",
]);
// Fixed values the agent puts in fields that otherwise hold names or identifiers.
const GATEWAY_RULE = "GatewayDirect (内核直连)";
const FIXED_VALUES: Readonly<Record<string, readonly string[]>> = {
  backhaul: ["5G Mesh 回程"],
  key: [GATEWAY_RULE],
  rule: [GATEWAY_RULE],
  rulePayload: ["内核直连"],
  ssid: ["有线直连 (ETH)", "5G Mesh 回程"],
};
// In rankings these values are their own key. Device rows are keyed by address instead.
const RANK_LABELS: readonly unknown[] = [GATEWAY_RULE, "网关直连"];
// Labels of the agent's own lists, by id. Any other label belongs to the user.
const FIXED_LABELS: Readonly<Record<string, string>> = {
  streaming: "视频与流媒体", dev: "开发与代码", social: "社交与通讯", cloud: "云服务与办公",
  smart: "智能家居 / IoT", gaming: "游戏与下载", homelab: "自建与内网", other: "其他流量",
  wan: "WAN 出口", "lan-dns": "LAN DNS 查询", "lan-dhcp": "LAN DHCP 与邻居发现", device: "指定设备",
  dhcp: "DHCP 与本地 DNS", sqm: "SQM 队列", nikki: "代理内核混入配置", firewall: "防火墙",
  network: "网络接口", wireless: "无线", caddy: "Caddy 路由", cn: "主测速节点",
};

/** Translates the agent's own text in an API payload. Everything else is returned as it came. */
export function localizePayload(value: unknown, key = ""): unknown {
  if (!serverText) return value;
  if (typeof value === "string") {
    const fixed = Object.hasOwn(FIXED_VALUES, key) && FIXED_VALUES[key].includes(value);
    return fixed || MESSAGE_KEYS.has(key) ? serverText(value) : value;
  }
  if (Array.isArray(value)) return value.map((item) => localizePayload(item, key));
  if (value === null || typeof value !== "object") return value;
  const out: Record<string, unknown> = {};
  for (const [name, item] of Object.entries(value)) out[name] = localizePayload(item, name);
  const { id, key: rank, label } = value as { id?: unknown; key?: unknown; label?: unknown };
  if (typeof label === "string" && rank === label && RANK_LABELS.includes(label)) out.label = serverText(label);
  if (typeof id === "string" && typeof label === "string" && Object.hasOwn(FIXED_LABELS, id) && FIXED_LABELS[id] === label) out.label = serverText(label);
  return out;
}
