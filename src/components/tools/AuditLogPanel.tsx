import { tr } from "../../i18n/index.ts";
import { DeviceIcon } from "../DeviceIcon";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  IconRefresh as RotateCw,
} from "../v5/KubaiIcons";
import { Button } from "../ui/Primitives";
import { CapsuleSeg, UniFiSelect } from "../v5/UniFiPrimitives";
import {
  AUDIT_CATEGORIES, AUDIT_LEVELS, auditCategoryLabel, auditQueryURL, errorText, fmtTime, getJSON,
  type AuditEvent, type AuditLevel, type AuditPage,
} from "./toolsApi";

const WINDOWS = [
  { id: "24", label: tr("24 小时") },
  { id: "168", label: tr("7 天") },
  { id: "720", label: tr("30 天") },
  { id: "2160", label: tr("90 天") },
] as const;

const FIELD_LABELS: Record<string, string> = {
  client: tr("操作来源"), container: tr("容器"), action: tr("动作"), status: tr("结果"), path: tr("接口"), config: tr("配置"), id: tr("编号"),
  reads: tr("读请求"), writes: tr("写请求"), holders: tr("占用进程"), homelab: tr("HomeLab 任务"), target: tr("对象"), from: tr("原选择"), to: tr("新选择"),
  reason: tr("原因"), kind: tr("类型"), template: tr("模板"), ip: tr("地址"), root: tr("磁盘"), dir: tr("目录"),
};

const ACTION_LABELS: Record<string, string> = {
  start: tr("启动"), stop: tr("停止"), restart: tr("重启"), pause: tr("暂停联网"), lan: tr("仅留内网"), release: tr("解除限制"),
  clear: tr("清空限制"), emergency: tr("紧急放行"), "upnp-revoke": tr("撤销 UPnP 映射"),
};

const STATUS_TEXT: Record<string, string> = { ok: tr("成功"), OK: tr("成功"), failed: tr("失败"), Accepted: tr("等待确认") };

/** Operation results arrive as an HTTP code, Go's status text or ok/failed. */
export function auditStatusLabel(v: string): string {
  if (STATUS_TEXT[v]) return STATUS_TEXT[v];
  const code = /^\d{3}$/.test(v) ? Number(v) : NaN;
  if (code === 202) return tr("等待确认");
  if (code < 300) return tr("成功");
  return tr("失败（{0}）", v);
}

/** A device an event names: its MAC or IP, resolved to the name the console shows. */
export type AuditDevice = { name: string; ip?: string; mac?: string };
const DEVICE_FIELDS = new Set(["target", "client", "ip"]);

/** What an event recorded besides its summary, in words. */
export function AuditFields({ event, devices, className = "" }: {
  event: AuditEvent;
  devices?: ReadonlyArray<AuditDevice>;
  className?: string;
}) {
  const fields = Object.entries(event.fields ?? {});
  if (fields.length === 0) return null;
  const findDevice = (v: string) => {
    const key = v.toLowerCase();
    return devices?.find((d) => d.mac?.toLowerCase() === key || d.ip === v);
  };
  const value = (k: string, v: string) => {
    if (k === "action") return ACTION_LABELS[v] ?? v;
    if (k === "status" && event.category === "operation") return auditStatusLabel(v);
    if (!DEVICE_FIELDS.has(k)) return v;
    const device = findDevice(v);
    if (!device) return v;
    return <span title={v} className="inline-flex items-center gap-1.5"><DeviceIcon mac={device.mac} ip={device.ip} name={device.name} size={18} />{device.name}</span>;
  };
  return (
    <dl className={`tool-kv ${className}`}>
      {fields.map(([k, v]) => (
        <div key={k} className="contents">
          <dt>{FIELD_LABELS[k] ?? k}</dt>
          <dd className={k === "action" || k === "status" || (DEVICE_FIELDS.has(k) && findDevice(v)) ? undefined : "tool-mono"}>{value(k, v)}</dd>
        </div>
      ))}
    </dl>
  );
}

export function AuditRow({ event, open, onToggle, devices }: {
  event: AuditEvent;
  open: boolean;
  onToggle: () => void;
  devices?: ReadonlyArray<AuditDevice>;
}) {
  return (
    <div>
      <button type="button" className="tool-row tool-touch" aria-expanded={open} onClick={onToggle}>
        <span className="tool-level" data-level={event.level} role="img" aria-label={AUDIT_LEVELS.find((l) => l.id === event.level)?.label} />
        <span className="main">
          <span className="block text-[length:var(--u5-fs-base)] text-[var(--u5-ink)] [overflow-wrap:anywhere]">{event.summary}</span>
          <span className="meta">{fmtTime(event.ts)} / {auditCategoryLabel(event.category)}</span>
        </span>
      </button>
      {open && <AuditFields event={event} devices={devices} className="px-3 pb-3 pl-[30px]" />}
    </div>
  );
}

const AUDIT_DEDUP_WINDOW_MS = 10 * 60 * 1000;

export function deduplicateAuditEvents(events: ReadonlyArray<AuditEvent> | null | undefined): AuditEvent[] {
  const out: Array<{ event: AuditEvent; count: number; anchorTs: number }> = [];
  // 后端旧版本在没有命中时会返回 "events": null，这里统一收敛成空数组。
  for (const ev of events ?? []) {
    const prev = out[out.length - 1];
    if (
      prev &&
      prev.event.category === ev.category &&
      prev.event.level === ev.level &&
      prev.event.summary === ev.summary &&
      Math.abs(prev.anchorTs - ev.ts) <= AUDIT_DEDUP_WINDOW_MS
    ) {
      prev.count += 1;
    } else {
      out.push({ event: ev, count: 1, anchorTs: ev.ts });
    }
  }
  return out.map(({ event, count }) =>
    count > 1 ? { ...event, summary: tr("{0}（{1} 次）", event.summary, count) } : event,
  );
}

export function AuditLogPanel({ devices }: { devices?: ReadonlyArray<AuditDevice> } = {}) {
  const [filter, setFilter] = useState<{
    hours: (typeof WINDOWS)[number]["id"];
    category: string;
    levels: AuditLevel[];
  }>({ hours: "24", category: "", levels: [] });
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [page, setPage] = useState<AuditPage | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [openId, setOpenId] = useState<string | null>(null);
  const [reload, setReload] = useState(0);
  const abort = useRef<AbortController | null>(null);

  const { hours, category, levels } = filter;

  const load = useCallback(
    (before?: string) => {
      abort.current?.abort();
      const ctrl = new AbortController();
      abort.current = ctrl;
      setLoading(true);
      setError("");
      getJSON<AuditPage>(auditQueryURL({ hours: Number(hours), category, levels, before }), ctrl.signal)
        .then((res) => {
          setPage(res);
          setEvents((prev) => (before ? [...prev, ...(res.events ?? [])] : (res.events ?? [])));
        })
        .catch((e) => {
          if (!ctrl.signal.aborted) setError(errorText(e));
        })
        .finally(() => {
          if (!ctrl.signal.aborted) setLoading(false);
        });
    },
    [hours, category, levels],
  );

  useEffect(() => {
    load();
    return () => abort.current?.abort();
  }, [load, reload]);

  const visibleEvents = useMemo(() => deduplicateAuditEvents(events), [events]);

  const toggleLevel = (id: AuditLevel) =>
    setFilter((cur) => ({
      ...cur,
      levels: cur.levels.includes(id) ? cur.levels.filter((l) => l !== id) : [...cur.levels, id],
    }));

  return (
    <div className="tool-stack">
      <div className="tool-bar">
        <CapsuleSeg
          options={WINDOWS}
          value={hours}
          onChange={(v) => setFilter((cur) => ({ ...cur, hours: v }))}
          className="max-[360px]:[&_button]:px-2"
        />
        <UniFiSelect
          ariaLabel={tr("类别")}
          value={category}
          onChange={(v) => setFilter((cur) => ({ ...cur, category: v }))}
          options={AUDIT_CATEGORIES.map((c) => ({ value: c.id, label: c.label }))}
          className="w-[128px]"
        />
        <div className="flex flex-wrap items-center gap-1.5">
          {AUDIT_LEVELS.map((l) => (
            <button key={l.id} type="button" className="tool-chip" aria-pressed={levels.includes(l.id)} onClick={() => toggleLevel(l.id)}>
              <span className="tool-level" data-level={l.id} />
              <span>{l.label}</span>
              <span>{page?.counts ? page.counts[l.id] ?? 0 : "—"}</span>
            </button>
          ))}
        </div>
        <Button variant="ghost" className="ml-auto tool-touch" disabled={loading} onClick={() => setReload((n) => n + 1)} aria-label={tr("刷新审计日志")}>
          <RotateCw size={13} className={loading ? "animate-spin" : ""} />
        </Button>
      </div>
      {error && <div className="tool-note" data-tone="err" role="alert">{error}</div>}
      {page && (page.dropped > 0 || page.failed > 0) && (
        <div className="tool-note" data-tone="warn">
          {page.dropped > 0 && tr("有 {0} 条因队列已满未记录。", page.dropped)}
          {page.failed > 0 && tr("有 {0} 条未能写入磁盘。", page.failed)}
        </div>
      )}
      {visibleEvents.length > 0 ? (
        <div className="tool-list">
          {visibleEvents.map((ev) => (
            <AuditRow key={ev.id} event={ev} open={openId === ev.id} onToggle={() => setOpenId(openId === ev.id ? null : ev.id)}
              devices={devices} />
          ))}
        </div>
      ) : (
        !loading && !error && <div className="tool-empty">{tr("所选范围内没有记录")}</div>
      )}
      {page?.next && (
        <Button variant="secondary" fullWidth className="tool-touch" disabled={loading} onClick={() => load(page.next)}>
          {tr("加载更早的记录")}
        </Button>
      )}
    </div>
  );
}
