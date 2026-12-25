import { tr } from "../../i18n/index.ts";
import React from "react";
import {
  IconChevronDown as ChevronDown,
  IconHistory as History,
} from "../../components/v5/KubaiIcons";
import type { LiveSpeedHistoryItem } from "../../engine/liveAdapter";
import { CapsuleSeg, OutlineSeg } from "../../components/v5/UniFiPrimitives";
import { SpeedShareModal } from "../../components/v5/SpeedShareCard";
import type { SpeedMode } from "./useSpeedTestRunner";

// The backend keeps a ten-entry rolling window, so the list never folds.
const speedHistoryWindow = 10;

export interface SpeedHistoryRow {
  item: LiveSpeedHistoryItem;
  deleteControl: React.ReactNode;
}

const sanitizeTarget = (target?: string | null) => (target ? target.replace(/\s*\u00b7\s*/g, " / ") : "");

function fmtInlineMbps(val: number | null | undefined, compact: boolean): string {
  if (val == null || !Number.isFinite(val) || val <= 0) return "—";
  const num = val >= 100 ? String(Math.round(val)) : val.toFixed(1);
  return compact ? `${num}M` : `${num} Mbps`;
}

function fmtShortTimestamp(ts: string): string {
  return ts.replace(/^\d{4}-/, "").replace(/:\d{2}$/, "");
}

export function SpeedHistorySection({
  panelId,
  open,
  onToggleOpen,
  loading,
  error,
  totalCount,
  filteredCount,
  latestSummary,
  historyFilter,
  onFilterChange,
  deleteError,
  reload,
  compact,
  rows,
  showAll,
  onToggleShowAll,
  shareItem,
  onSelectShare,
  onCloseShare,
  ispName,
  has25g,
}: {
  panelId: string;
  open: boolean;
  onToggleOpen: () => void;
  loading: boolean;
  error: boolean;
  totalCount: number;
  filteredCount: number;
  latestSummary?: LiveSpeedHistoryItem | null;
  historyFilter: "all" | SpeedMode;
  onFilterChange: (next: "all" | SpeedMode) => void;
  deleteError: boolean;
  reload: () => Promise<void>;
  compact: boolean;
  rows: SpeedHistoryRow[];
  showAll: boolean;
  onToggleShowAll: () => void;
  shareItem: LiveSpeedHistoryItem | null;
  onSelectShare: (item: LiveSpeedHistoryItem) => void;
  onCloseShare: () => void;
  ispName?: string | null;
  has25g?: boolean;
}) {
  const filterOptions: Array<{ id: "all" | SpeedMode; label: string }> = [
    { id: "all", label: tr("全部") },
    { id: "wan", label: tr("外网") },
    { id: "lan", label: tr("内网") },
    { id: "proxy", label: tr("代理") },
  ];

  return (
    <section className="u5-m-card u5-speed-history md:mt-2 md:!rounded-none md:!border-0 md:!border-t md:!border-[var(--u5-hairline)] md:!bg-transparent md:pt-1 md:!shadow-none">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={onToggleOpen}
        className="flex min-h-[48px] w-full items-center justify-between gap-3 px-4 py-2.5 text-left transition hover:bg-[var(--u5-hover)] md:px-1 md:hover:bg-transparent"
      >
        <span className="flex shrink-0 items-center gap-2">
          <History size={15} className="text-[var(--u5-ink-3)]" />
          <span className="text-[length:var(--u5-fs-base)] font-medium text-[var(--u5-ink)]">{tr("测速历史")}</span>
          <span className="u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
            {loading ? "…" : error ? tr("读取失败") : totalCount}
          </span>
        </span>
        <span className="flex min-w-0 items-center gap-2.5">
          {!open && !loading && !error && latestSummary && (
            <span className="u5-mono inline-flex min-w-0 items-center gap-2 truncate text-[length:var(--u5-fs-xs)] sm:gap-2.5">
              <span className="hidden text-[var(--u5-ink-3)] sm:inline">{tr("上次")}</span>
              <span className="whitespace-nowrap font-medium text-[var(--rate-up)]">
                ↑ {fmtInlineMbps(latestSummary.upMbps, compact)}
              </span>
              <span className="whitespace-nowrap font-medium text-[var(--rate-down)]">
                ↓ {fmtInlineMbps(latestSummary.downMbps, compact)}
              </span>
              {Number.isFinite(latestSummary.latencyMs) && latestSummary.latencyMs > 0 && (
                <span className="whitespace-nowrap text-[var(--u5-ink-2)]">{Math.round(latestSummary.latencyMs)} ms</span>
              )}
              <span className="hidden whitespace-nowrap text-[var(--u5-ink-3)] sm:inline">
                {fmtShortTimestamp(latestSummary.timestamp)}
              </span>
            </span>
          )}
          <ChevronDown size={15} className={`shrink-0 text-[var(--u5-ink-3)] transition-transform ${open ? "rotate-180" : ""}`} />
        </span>
      </button>

      {open && (
        <div id={panelId} className="flex flex-col gap-3 border-t border-[var(--u5-hairline)] px-4 pb-4 pt-3 md:border-t-0 md:px-0 md:pt-2">
          <div className="flex flex-wrap items-center justify-between gap-2.5">
            {compact ? (
              <OutlineSeg<"all" | SpeedMode>
                ariaLabel={tr("测速历史筛选")}
                className="u5-speed-filter w-full"
                value={historyFilter}
                onChange={onFilterChange}
                options={filterOptions}
              />
            ) : (
              <CapsuleSeg<"all" | SpeedMode>
                className="u5-speed-filter"
                value={historyFilter}
                onChange={onFilterChange}
                options={filterOptions}
              />
            )}
            <span className="u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{tr("{0} 条记录", filteredCount)}</span>
          </div>

          {deleteError && (
            <p role="alert" className="text-[length:var(--u5-fs-sm)] text-[var(--u5-bad)]">
              {tr("删除失败，请重试")}
            </p>
          )}

          {error && !loading ? (
            <div className="py-6 text-center">
              <button type="button" onClick={() => void reload()} className="min-h-10 text-[length:var(--u5-fs-base)] text-[var(--u5-blue)]">
                {tr("重新读取")}
              </button>
            </div>
          ) : compact ? (
            <div className="divide-y divide-[var(--u5-hairline)]">
              {loading ? (
                <div className="py-8 text-center text-[length:var(--u5-fs-base)] text-[var(--u5-ink-3)]">{tr("正在读取测速历史…")}</div>
              ) : rows.length === 0 ? (
                <div className="py-8 text-center text-[length:var(--u5-fs-base)] text-[var(--u5-ink-3)]">{tr("暂无测速记录")}</div>
              ) : (
                rows.map(({ item, deleteControl }) => {
                  const target = sanitizeTarget(item.target);
                  return (
                    <div
                      key={item.id}
                      role="button"
                      tabIndex={0}
                      onClick={() => onSelectShare(item)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          onSelectShare(item);
                        }
                      }}
                      className="flex min-h-[54px] cursor-pointer items-center justify-between gap-2 py-2.5 transition active:bg-[var(--u5-hover)]"
                    >
                      <div className="min-w-0 flex-1">
                        <div className="u5-mono text-[length:var(--u5-fs-base)] font-medium text-[var(--u5-ink)]">
                          {item.timestamp.replace(/^\d{4}-/, "")}
                        </div>
                        <div className="mt-0.5 flex items-center gap-1.5 truncate text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
                          <span className="shrink-0">
                            {item.type === "wan" ? tr("外网##标签") : item.type === "lan" ? tr("内网") : tr("代理")}
                          </span>
                          {target ? <span className="truncate">{target}</span> : null}
                        </div>
                      </div>
                      <div className="u5-mono flex shrink-0 items-center gap-2.5 text-[length:var(--u5-fs-base)] font-medium">
                        <span className="text-[var(--rate-up)]">
                          ↑ {item.upMbps != null ? `${item.upMbps.toFixed(item.upMbps >= 100 ? 0 : 1)} M` : "—"}
                        </span>
                        <span className="text-[var(--rate-down)]">
                          ↓ {item.downMbps.toFixed(item.downMbps >= 100 ? 0 : 1)} M
                        </span>
                      </div>
                      {deleteControl}
                    </div>
                  );
                })
              )}
              {filteredCount > speedHistoryWindow && (
                <button
                  type="button"
                  onClick={onToggleShowAll}
                  className="flex min-h-[44px] w-full items-center justify-center text-[length:var(--u5-fs-base)] font-medium text-[var(--u5-blue)] active:bg-[var(--u5-hover)]"
                >
                  {showAll ? tr("收起历史") : tr("查看全部 {0} 条", filteredCount)}
                </button>
              )}
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="u5-table u5-speed-table w-full table-fixed">
                <colgroup>
                  <col style={{ width: "17%" }} />
                  <col style={{ width: "8%" }} />
                  <col style={{ width: "24%" }} />
                  <col style={{ width: "14%" }} />
                  <col style={{ width: "15%" }} />
                  <col style={{ width: "15%" }} />
                  <col style={{ width: "7%" }} />
                </colgroup>
                <thead>
                  <tr>
                    <th>{tr("时间")}</th>
                    <th>{tr("模式")}</th>
                    <th>{tr("节点 / 目标")}</th>
                    <th className="text-right">{tr("上传")}</th>
                    <th className="text-right">{tr("下载")}</th>
                    <th className="text-right">{tr("延迟 / 抖动")}</th>
                    <th className="text-right">{tr("操作")}</th>
                  </tr>
                </thead>
                <tbody>
                  {loading ? (
                    <tr>
                      <td colSpan={7} className="py-8 text-center text-[var(--u5-ink-3)]">
                        {tr("正在读取测速历史…")}
                      </td>
                    </tr>
                  ) : rows.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="py-8 text-center text-[var(--u5-ink-3)]">
                        {tr("暂无测速记录")}
                      </td>
                    </tr>
                  ) : (
                    rows.map(({ item, deleteControl }) => {
                      const target = sanitizeTarget(item.target);
                      return (
                        <tr key={item.id} onClick={() => onSelectShare(item)} className="cursor-pointer">
                          <td title={item.timestamp} className="u5-mono whitespace-nowrap text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
                            {fmtShortTimestamp(item.timestamp)}
                          </td>
                          <td>
                            <span className="u5-badge bg-[var(--u5-subtle)] text-[var(--u5-ink-2)]">
                              {item.type === "wan" ? tr("外网##标签") : item.type === "lan" ? tr("内网") : tr("代理")}
                            </span>
                          </td>
                          <td title={target || undefined} className="truncate text-[var(--u5-ink)]">
                            {target || "-"}
                          </td>
                          <td className="u5-mono whitespace-nowrap text-right font-medium text-[var(--rate-up)]">
                            {item.upMbps != null ? `↑ ${item.upMbps.toFixed(1)} Mbps` : "—"}
                          </td>
                          <td className="u5-mono whitespace-nowrap text-right font-semibold text-[var(--rate-down)]">
                            ↓ {item.downMbps.toFixed(1)} Mbps
                          </td>
                          <td className="u5-mono whitespace-nowrap text-right text-[var(--u5-ink-2)]">
                            {item.latencyMs.toFixed(1)} ms
                            {item.jitterMs != null ? ` / ${item.jitterMs.toFixed(1)} ms` : ""}
                          </td>
                          <td className="text-right">{deleteControl}</td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
              {filteredCount > speedHistoryWindow && (
                <div className="mt-2 flex justify-center">
                  <button type="button" onClick={onToggleShowAll} className="text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-blue)] hover:underline">
                    {showAll ? tr("收起历史") : tr("查看全部 {0} 条", filteredCount)}
                  </button>
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {shareItem && <SpeedShareModal item={shareItem} ispName={ispName} has25g={has25g} onClose={onCloseShare} />}
    </section>
  );
}
