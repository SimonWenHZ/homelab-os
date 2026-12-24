import { tr } from "../../i18n/index.ts";
import { useEffect, useMemo, useState } from "react";
import {
  IconRefresh as RotateCw,
} from "../../components/v5/KubaiIcons";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { useTelemetrySlice, type TelemetryState } from "../../store/telemetryStore";
import type { StorageDrive } from "../../types/network";
import { Button, StatusPulseDot, ToggleSwitch } from "../../components/ui/Primitives";
import { CapsuleSeg, UniFiSelect } from "../../components/v5/UniFiPrimitives";
import {
  errorText,
  fmtBytes,
  fmtTime,
  getJSON,
  postJSON,
  type SmartAttr,
  type SmartReport,
  type WakeReport,
} from "../../components/tools/toolsApi";

export type DiskRoot = "nvme" | "sata";

export const ROOTS = [
  { id: "nvme", label: "NVMe" },
  { id: "sata", label: tr("机械盘") },
] as const;

export const POWER: Record<string, string> = {
  active: tr("运行中"),
  standby: tr("休眠"),
  unknown: tr("状态未知"),
};

interface HdIdleConfig {
  available: boolean;
  enabled: boolean;
  disk: string;
  idleMinutes: number;
  running: boolean;
}

const IDLE_MINUTE_OPTIONS = [5, 10, 15, 30, 60] as const;

export function WakeList({ report }: { report: WakeReport }) {
  if (report.events.length === 0) return <div className="tool-empty">{tr("本次运行以来没有唤醒记录")}</div>;
  return (
    <div className="tool-list">
      {report.events.map((ev) => (
        <div key={ev.ts} className="tool-row">
          <div className="main">
            <div className="u5-mono text-[length:var(--u5-fs-base)] text-[var(--u5-ink)]">
              {fmtTime(ev.ts)}
              {ev.inferred ? tr(" / 推测") : ""}
            </div>
            <div className="meta [overflow-wrap:anywhere]">
              {ev.internal
                ? `HomeLab ${ev.internal}`
                : ev.holders.length > 0
                  ? tr("占用进程 {0}", ev.holders.join(" / "))
                  : tr("未发现占用进程")}
            </div>
          </div>
          <div className="shrink-0 text-right u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
            <div>
              {tr("读 {0} 次 / {1}", ev.reads, fmtBytes(ev.readKb * 1024))}
            </div>
            <div>
              {tr("写 {0} 次 / {1}", ev.writes, fmtBytes(ev.writeKb * 1024))}
            </div>
          </div>
        </div>
      ))}
    </div>
  );
}

export function WakeSection({ hdIdleEndpoint = "/api/v1/system/hd-idle" }: { hdIdleEndpoint?: string }) {
  const [report, setReport] = useState<WakeReport | null>(null);
  const [hdIdle, setHdIdle] = useState<HdIdleConfig | null>(null);
  const [savingIdle, setSavingIdle] = useState(false);
  useDeferPageUpdate(savingIdle);
  const [feedback, setFeedback] = useState<{ msg: string; error: string }>({ msg: "", error: "" });
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const ctrl = new AbortController();
    getJSON<WakeReport>("/api/v1/tools/storage/wake", ctrl.signal)
      .then(setReport)
      .catch((e) => {
        if (!ctrl.signal.aborted) setFeedback((f) => ({ ...f, error: errorText(e) }));
      });
    getJSON<HdIdleConfig>(hdIdleEndpoint, ctrl.signal)
      .then((cfg) => {
        if (!ctrl.signal.aborted) setHdIdle(cfg);
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) console.warn("Failed to load hd-idle config", err);
      });
    return () => ctrl.abort();
  }, [reload, hdIdleEndpoint]);

  const updateHdIdle = async (nextEnabled: boolean, nextMinutes: number) => {
    if (savingIdle) return;
    setSavingIdle(true);
    setFeedback({ msg: "", error: "" });
    try {
      const res = await postJSON<{ ok: boolean; config: HdIdleConfig }>(hdIdleEndpoint, {
        enabled: nextEnabled,
        idleMinutes: nextMinutes,
      });
      if (res.config) setHdIdle(res.config);
      setFeedback({
        msg: nextEnabled ? tr("已启用 {0} 分钟空闲休眠", nextMinutes) : tr("已停用空闲自动休眠"),
        error: "",
      });
    } catch (e) {
      setFeedback({ msg: "", error: errorText(e) });
    } finally {
      setSavingIdle(false);
    }
  };

  return (
    <div className="tool-stack">
      <div className="tool-bar">
        <StatusPulseDot
          tone={report?.state === "active" ? "green" : report?.state === "standby" ? "amber" : "muted"}
          pulse={false}
          size="xs"
        />
        <span className="text-[length:var(--u5-fs-base)] font-medium text-[var(--u5-ink)]">
          {report ? POWER[report.state] ?? POWER.unknown : "—"}
        </span>
        <span className="u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
          {tr("最近读写 {0}", fmtTime(report?.lastIoAt))}
        </span>
        <Button
          variant="ghost"
          className="ml-auto tool-touch"
          onClick={() => setReload((n) => n + 1)}
          aria-label={tr("刷新唤醒记录")}
        >
          <RotateCw size={13} />
        </Button>
      </div>
      {hdIdle?.available && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--u5-r-sm)] border border-[var(--u5-hairline)] bg-[var(--u5-subtle)]/40 px-3 py-2 text-[length:var(--u5-fs-sm)]">
          <div className="flex items-center gap-2">
            <span className="font-medium text-[var(--u5-ink)]">{tr("机械盘自动休眠")}</span>
            <span className="font-code text-[var(--u5-ink-3)]">{hdIdle.disk}</span>
          </div>
          <div className="flex items-center gap-2">
            <UniFiSelect
              ariaLabel={tr("空闲休眠时长")}
              disabled={savingIdle}
              value={String(
                IDLE_MINUTE_OPTIONS.includes(hdIdle.idleMinutes as (typeof IDLE_MINUTE_OPTIONS)[number])
                  ? hdIdle.idleMinutes
                  : 10,
              )}
              onChange={(v) => void updateHdIdle(hdIdle.enabled, Number(v))}
              options={IDLE_MINUTE_OPTIONS.map((m) => ({ value: String(m), label: tr("{0} 分钟", m) }))}
            />
            <ToggleSwitch
              checked={hdIdle.enabled}
              ariaLabel={tr("切换机械盘自动休眠")}
              onChange={() => {
                if (!savingIdle) void updateHdIdle(!hdIdle.enabled, hdIdle.idleMinutes);
              }}
            />
          </div>
        </div>
      )}
      {feedback.msg && (
        <div className="tool-note" role="status">
          {feedback.msg}
        </div>
      )}
      {feedback.error && (
        <div className="tool-note" data-tone="err" role="alert">
          {feedback.error}
        </div>
      )}
      {report && <WakeList report={report} />}
    </div>
  );
}

/** Turns raw attribute values into something a person can read without a decoder ring. */
export function smartRawText(a: SmartAttr): string {
  if (a.id === 9) {
    const hours = Number.parseInt(a.raw, 10);
    if (Number.isFinite(hours) && hours > 0) return `${a.raw} ${tr("小时")} / ≈ ${(hours / 8766).toFixed(1)} ${tr("年")}`;
  }
  return a.raw;
}

/** One option per physical disk, named by its real bay shape instead of a preset pair. */
export function smartDiskOptions(drives: StorageDrive[] | undefined): Array<{ id: string; label: string }> {
  const out: Array<{ id: string; label: string }> = [];
  const seen = new Set<string>();
  for (const d of drives ?? []) {
    // The agent reports the block device basename; without it the disk cannot be queried.
    const key = (d.smartKey || "").trim();
    if (!key || seen.has(key)) continue;
    seen.add(key);
    out.push({ id: key, label: (d.formFactor || "").trim() || d.interface });
  }
  return out;
}

const selectStorage = (s: TelemetryState) => s.snap.storage;

export function SmartSection() {
  const storage = useTelemetrySlice(selectStorage);
  const options = useMemo(() => smartDiskOptions(storage), [storage]);
  const [disk, setDisk] = useState<string>("");
  const [report, setReport] = useState<SmartReport | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [reload, setReload] = useState(0);

  // Follow the machine's real disks: a single-disk box shows one entry, not a preset pair.
  useEffect(() => {
    if (!options.some((o) => o.id === disk)) setDisk(options[0]?.id ?? "");
  }, [options, disk]);

  useEffect(() => {
    if (!disk) {
      setReport(null);
      setError("");
      return;
    }
    const ctrl = new AbortController();
    setReport(null);
    setError("");
    setLoading(true);
    getJSON<SmartReport>(`/api/v1/tools/storage/smart?disk=${encodeURIComponent(disk)}`, ctrl.signal)
      .then(setReport)
      .catch((e) => {
        if (!ctrl.signal.aborted) setError(errorText(e));
      })
      .finally(() => {
        if (!ctrl.signal.aborted) setLoading(false);
      });
    return () => ctrl.abort();
  }, [disk, reload]);

  return (
    <div className="tool-stack">
      <div className="tool-bar">
        {options.length > 1 ? (
          <CapsuleSeg options={options} value={disk} onChange={setDisk} />
        ) : (
          <span className="tool-mono text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-ink-2)]">
            {options[0]?.label ?? tr("未配置数据盘")}
          </span>
        )}
        <Button
          variant="ghost"
          className="ml-auto tool-touch"
          disabled={loading || !disk}
          onClick={() => setReload((n) => n + 1)}
          aria-label={tr("重新读取")}
        >
          <RotateCw size={13} className={loading ? "animate-spin" : ""} />
        </Button>
      </div>
      {report && typeof report.healthPct === "number" && (
        <div className="tool-note">{tr("健康度 {0}%（取厂商剩余寿命属性）", report.healthPct)}</div>
      )}
      {error && (
        <div className="tool-note" data-tone="err" role="alert">
          {error}
        </div>
      )}
      {report && report.state !== "active" && (
        <div className="tool-note" data-tone="warn">
          {tr("磁盘{0}，未读取属性以免唤醒。{1}", POWER[report.state] ?? POWER.unknown, report.attrs.length > 0 ? tr("下方为 {0} 的读数。", fmtTime(report.readAt)) : "")}
        </div>
      )}
      {report && report.attrs.length > 0 && (
        <div className="tool-list">
          {report.attrs.map((a) => (
            <div key={`${a.id ?? ""}${a.name}`} className="tool-row">
              <div className="main">
                <div
                  className={`text-[length:var(--u5-fs-base)] [overflow-wrap:anywhere] ${
                    a.failed ? "text-[var(--u5-bad)]" : "text-[var(--u5-ink)]"
                  }`}
                >
                  {a.name}
                  {a.failed ? tr(" / 已超阈值") : ""}
                </div>
                {a.value && (
                  <div className="meta">
                    {tr("当前 {0} / 最差 {1} / 阈值 {2}", a.value, a.worst, a.thresh)}
                  </div>
                )}
              </div>
              <span className="tool-mono shrink-0 text-right text-[length:var(--u5-fs-sm)] text-[var(--u5-ink)]">
                {smartRawText(a)}
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
