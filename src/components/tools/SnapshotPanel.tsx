import { tr } from "../../i18n/index.ts";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { useEffect, useState } from "react";
import {
  IconCamera as Camera,
  IconTrash as Trash,
} from "../v5/KubaiIcons";
import { Button } from "../ui/Primitives";
import { useCompactLayout } from "../../hooks/useCompactLayout";
import { confirmHeaders, withConfirm } from "../../lib/confirm";
import { expectObject } from "../../lib/http";
import { networkChange } from "../../engine/networkChange";
import {
  errorText, fmtBytes, fmtTime, getJSON, postJSON, useGuardedAction,
  type ConfigSnapshot, type SnapshotDiff, type SnapshotResource,
} from "./toolsApi";
import { httpDelete } from "../../lib/http";

export function DiffView({ diff }: { diff: SnapshotDiff }) {
  if (diff.same || diff.lines.length === 0) return <div className="tool-empty">{tr("与当前配置一致")}</div>;
  return (
    <div className="tool-diff tool-mono" aria-label={tr("还原点与当前配置的差异")}>
      {diff.lines.map((l, i) => (
        <div key={i} data-op={l.op}>{l.op === "@" ? l.text : `${l.op} ${l.text}`}</div>
      ))}
    </div>
  );
}

/** One restore point: tap the row to compare, tap the bin twice to delete it. */
function SnapshotRow({ snapshot: s, selected, busy, onOpen, onDelete }: {
  snapshot: ConfigSnapshot;
  selected: boolean;
  busy: boolean;
  onOpen: () => void;
  onDelete: () => Promise<void> | void;
}) {
  const [armed, setArmed] = useState(false);
  useDeferPageUpdate(armed);
  useEffect(() => {
    if (!armed) return;
    const t = window.setTimeout(() => setArmed(false), 5000);
    return () => window.clearTimeout(t);
  }, [armed]);
  return (
    <div className="flex items-center gap-1">
      <button type="button" className="tool-row tool-touch flex-1" aria-pressed={selected} onClick={onOpen}>
        <span className="main">
          <span className="block u5-mono text-[length:var(--u5-fs-base)] text-[var(--u5-ink)]">{fmtTime(s.ts)}</span>
          <span className="meta">{tr("{0} 项配置 / {1}", s.files.length, fmtBytes(s.files.reduce((n, f) => n + f.bytes, 0)))}</span>
        </span>
      </button>
      <button
        type="button"
        aria-label={armed ? tr("确认删除") : tr("删除还原点")}
        disabled={busy}
        onClick={() => {
          if (!armed) {
            setArmed(true);
            return;
          }
          setArmed(false);
          void onDelete();
        }}
        className={`inline-flex min-h-9 min-w-9 shrink-0 items-center justify-center whitespace-nowrap rounded-[var(--u5-r-xs)] px-2 text-[length:var(--u5-fs-sm)] md:min-h-8 md:min-w-8 ${
          armed
            ? "bg-[var(--u5-bad-soft)] text-[var(--u5-bad)]"
            : "text-[var(--u5-ink-3)] hover:bg-[var(--u5-bad-soft)] hover:text-[var(--u5-bad)]"
        }`}
      >
        {armed ? tr("确认") : <Trash size={14} />}
      </button>
    </div>
  );
}

export function SnapshotPanel({ title }: { title?: string } = {}) {
  const compact = useCompactLayout();
  const [resources, setResources] = useState<SnapshotResource[]>([]);
  const [snapshots, setSnapshots] = useState<ConfigSnapshot[] | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [resource, setResource] = useState("");
  const [diff, setDiff] = useState<SnapshotDiff | null>(null);
  const [busy, setBusy] = useState(false);
  useDeferPageUpdate(busy);
  const [message, setMessage] = useState<{ tone: "ok" | "err"; text: string } | null>(null);
  const [reload, setReload] = useState(0);
  const { armed, running, press } = useGuardedAction(JSON.stringify([compact, selected, resource, reload]));

  // Success notes are transient. Failures stay put until the next action so the
  // reason can still be read.
  useEffect(() => {
    if (!message || message.tone !== "ok") return;
    const t = window.setTimeout(() => setMessage(null), 3000);
    return () => window.clearTimeout(t);
  }, [message]);

  useEffect(() => {
    const ctrl = new AbortController();
    getJSON<{ resources: SnapshotResource[]; snapshots: ConfigSnapshot[] }>("/api/v1/tools/snapshots", ctrl.signal)
      .then((res) => {
        setResources(res.resources);
        setSnapshots(res.snapshots);
      })
      .catch((e) => !ctrl.signal.aborted && setMessage({ tone: "err", text: errorText(e) }));
    return () => ctrl.abort();
  }, [reload]);

  useEffect(() => {
    setDiff(null);
    if (!selected || !resource) return;
    const ctrl = new AbortController();
    getJSON<SnapshotDiff>(`/api/v1/tools/snapshots?id=${selected}&resource=${resource}`, ctrl.signal)
      .then(setDiff)
      .catch((e) => !ctrl.signal.aborted && setMessage({ tone: "err", text: errorText(e) }));
    return () => ctrl.abort();
  }, [selected, resource, reload]);

  const create = async () => {
    setBusy(true);
    setMessage(null);
    try {
      await postJSON("/api/v1/tools/snapshots", {});
      setReload((n) => n + 1);
    } catch (e) {
      setMessage({ tone: "err", text: errorText(e) });
    } finally {
      setBusy(false);
    }
  };

  const removeSnapshot = async (id: string) => {
    setBusy(true);
    setMessage(null);
    try {
      await httpDelete<{ ok?: boolean }>(`/api/v1/tools/snapshots?id=${encodeURIComponent(id)}`);
      if (selected === id) {
        setSelected(null);
        setResource("");
        setDiff(null);
      }
      setMessage({ tone: "ok", text: tr("已删除该还原点") });
      setReload((n) => n + 1);
    } catch (e) {
      setMessage({ tone: "err", text: errorText(e) });
    } finally {
      setBusy(false);
    }
  };

  const restore = async (token: string, signal?: AbortSignal) => {
    if (!selected || !resource) return;
    setBusy(true);
    setMessage(null);
    try {
      const res = await withConfirm(
        "snapshot.restore",
        `${selected}:${resource}`,
        (confirmedToken) =>
          networkChange("/api/v1/system/config-restore", {
            method: "POST",
            headers: confirmHeaders(confirmedToken, { "Content-Type": "application/json" }),
            body: JSON.stringify({ id: selected, resource }),
          }),
        signal,
        token
      );
      if (!res.ok) {
        // The router says how far it got: refused untouched, applied and put
        // back, or put back only in part. Never assume the first.
        let said = "";
        try {
          said = (await res.text()).trim();
        } catch (err) {
          console.warn("[SnapshotPanel] failed to read error body:", err);
        }
        setMessage({ tone: "err", text: said && said.length < 120 ? said : tr("还原未完成，请核对当前配置") });
        return;
      }
      let out: { ok?: boolean; rolledBack?: boolean; unchanged?: boolean };
      try {
        out = expectObject<{ ok?: boolean; rolledBack?: boolean; unchanged?: boolean }>(await res.json(), tr("快照操作"));
      } catch (err) {
        console.warn("[SnapshotPanel]", err);
        setMessage({ tone: "err", text: errorText(err) });
        return;
      }
      if (out.rolledBack) setMessage({ tone: "ok", text: tr("已撤销，配置保持还原前的内容") });
      else if (out.ok) setMessage({ tone: "ok", text: out.unchanged ? tr("配置与还原点一致") : tr("已还原到还原点内容") });
      else setMessage({ tone: "err", text: tr("还原结果未知，请核对当前配置") });
    } catch (e) {
      setMessage({ tone: "err", text: errorText(e) });
    } finally {
      setBusy(false);
      setReload((n) => n + 1);
    }
  };

  const current = snapshots?.find((s) => s.id === selected);
  const label = (id: string) => resources.find((r) => r.id === id)?.label ?? id;
  return (
    <div className="tool-stack">
      <div className="flex flex-wrap items-center justify-between gap-2">
        {title && <span className="u5-sec-title">{title}</span>}
        <button
          type="button"
          className="u5-btn u5-btn-secondary"
          disabled={busy}
          onClick={() => void create()}
        >
          <Camera size={13} />
          <span>{tr("保存当前配置")}</span>
        </button>
      </div>
      {message && <div className="tool-note" data-tone={message.tone === "err" ? "err" : undefined} role="status">{message.text}</div>}
      {snapshots && snapshots.length === 0 && <div className="py-1 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{tr("还没有还原点")}</div>}
      {snapshots && snapshots.length > 0 && (
        <div className="tool-list">
          {snapshots.map((s) => (
            <SnapshotRow key={s.id} snapshot={s} selected={s.id === selected} busy={busy}
              onOpen={() => { setSelected(s.id === selected ? null : s.id); setResource(s.files[0]?.id ?? ""); }}
              onDelete={() => removeSnapshot(s.id)} />
          ))}
        </div>
      )}
      {current && (
        <>
          <div className="tool-bar" role="group" aria-label={tr("配置")}>
            {current.files.map((f) => (
              <button key={f.id} type="button" className="tool-chip" aria-pressed={f.id === resource} onClick={() => setResource(f.id)}>
                {label(f.id)}
              </button>
            ))}
          </div>
          {diff && <DiffView diff={diff} />}
          {diff && !diff.same && diff.lines.length > 0 && (
            diff.restore ? (
              compact ? (
                <div className="tool-note">{tr("还原只在电脑端操作。")}</div>
              ) : (
                <div className="tool-bar">
                  <Button variant={armed === "restore" ? "danger-solid" : "danger"} disabled={busy || running === "restore"}
                    onClick={() => press("restore", "snapshot.restore", `${current.id}:${resource}`, restore, (e) => setMessage({ tone: "err", text: errorText(e) }))}>
                    {running === "restore" ? tr("正在还原…") : armed === "restore" ? tr("确认还原{0}", label(resource)) : tr("还原{0}到此还原点", label(resource))}
                  </Button>
                  <span className="text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">{tr("30 秒内未确认将尝试自动撤销")}</span>
                </div>
              )
            ) : (
              <div className="tool-note">{tr("此配置只能比较，不能还原。")}</div>
            )
          )}
        </>
      )}
    </div>
  );
}
