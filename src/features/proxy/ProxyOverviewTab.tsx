import { tr } from "../../i18n/index.ts";
import { DeviceIcon } from "../../components/DeviceIcon";
import { useEffect, useMemo, useRef, useState } from "react";
import { IconSearch as Search } from "../../components/v5/KubaiIcons";
import KubaiBot from "kubai-icons-react/duotone/icons/bot";
import KubaiCloud from "kubai-icons-react/duotone/icons/cloud";
import KubaiFilm from "kubai-icons-react/duotone/icons/film";
import KubaiGamepad from "kubai-icons-react/duotone/icons/gamepad";
import KubaiHome from "kubai-icons-react/duotone/icons/home";
import KubaiLaptop from "kubai-icons-react/duotone/icons/laptop";
import KubaiLayers from "kubai-icons-react/duotone/icons/layers";
import KubaiMessageCircle from "kubai-icons-react/duotone/icons/message-circle";
import KubaiServer from "kubai-icons-react/duotone/icons/server";
import KubaiTerminal from "kubai-icons-react/duotone/icons/terminal";
import type { MihomoMode, NetworkSnapshot } from "../../types/network";
import {
  fetchLiveTrafficAnalytics,
  type LiveTrafficAnalyticsResponse,
  type TrafficAnalyticsWindow,
} from "../../engine/liveAdapter";
import { TrafficRegions } from "../../components/TrafficRegions";
import { RegionDetailsGrid } from "../../components/v5/RegionDetailsGrid";
import { fmtBytes, fmtCount, regionFlag, regionLabel } from "../../engine/regionTraffic";
import {
  CapsuleSeg,
  DualAreaChart,
  MobileGlassHeader,
  OutlineSeg,
  SafeModePicker,
  fmtGb,
  fmtMbps,
  rateSpanLabel,
} from "../../components/v5/UniFiPrimitives";
import {
  computeProtocolBreakdown,
  coreNodesForOverview,
  formatChartStartClock,
  formatPeakMbpsLabel,
  proxyOptionPriority,
  windowTotals,
  type ProxySubTab,
} from "./ProxyHelpers";
import { latencyTextClass } from "../../lib/signalTone";
import { TargetLabel } from "./ProxyFlowsTab";

type AnalyticsWin = Extract<TrafficAnalyticsWindow, "24h" | "7d" | "30d" | "90d">;
type RankTab = "domains" | "rules" | "proxies" | "clients";

function ProxyCategoryIcon({ id, label }: { id: string; label: string }) {
  const hay = `${id} ${label}`.toLowerCase();
  const monoColor = "var(--u5-ink-2)";
  if (hay.includes("ai") || hay.includes("llm") || hay.includes("gpt") || hay.includes("claude")) {
    return <KubaiBot size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("apple") || hay.includes("icloud")) {
    return <KubaiLaptop size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("云") || hay.includes("办公") || hay.includes("cloud") || hay.includes("microsoft")) {
    return <KubaiCloud size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("自建") || hay.includes("内网") || hay.includes("nas") || hay.includes("server") || hay.includes("homelab")) {
    return <KubaiServer size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("社交") || hay.includes("通讯") || hay.includes("social") || hay.includes("chat") || hay.includes("im")) {
    return <KubaiMessageCircle size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("家居") || hay.includes("iot") || hay.includes("米家")) {
    return <KubaiHome size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("视频") || hay.includes("流媒体") || hay.includes("media") || hay.includes("video")) {
    return <KubaiFilm size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("游戏") || hay.includes("game") || hay.includes("steam")) {
    return <KubaiGamepad size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  if (hay.includes("开发") || hay.includes("代码") || hay.includes("github") || hay.includes("dev")) {
    return <KubaiTerminal size={17} color={monoColor} trigger="parent" className="shrink-0" />;
  }
  return <KubaiLayers size={17} color={monoColor} trigger="parent" className="shrink-0" />;
}

function ProxyOverviewRail({
  snap,
  analyticsWin,
  refreshing,
  totalRules,
  proxyTotal,
  directTotal,
  proxySharePct,
  busyAction,
  coreNodesList,
  protocolBreakdown,
  appCategories,
  analyticsLoaded,
  reportFailed,
  onSubTabChange,
  onChangeMode,
  onRunDelayTest,
}: {
  snap: NetworkSnapshot;
  analyticsWin: AnalyticsWin;
  refreshing: boolean;
  totalRules: number;
  proxyTotal: string;
  directTotal: string;
  proxySharePct: number | null;
  busyAction: string | null;
  coreNodesList: NetworkSnapshot["usNodes"];
  protocolBreakdown: ReturnType<typeof computeProtocolBreakdown>;
  appCategories: Array<{ id: string; label: string; gb: number }>;
  analyticsLoaded: boolean;
  reportFailed: boolean;
  onSubTabChange: (tab: ProxySubTab) => void;
  onChangeMode: (mode: MihomoMode) => Promise<void>;
  onRunDelayTest: () => Promise<void>;
}) {
  return (
    <aside className="u5-sticky-rail u5-pane-scroll flex min-h-0 flex-col justify-start gap-3 border-r border-[var(--u5-hairline)] bg-[var(--u5-canvas)] px-4 py-4">
      <section className="flex flex-col gap-2.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]">{tr("代理核心与分流")}</span>
          <span className={`u5-mono text-[length:var(--u5-fs-xs)] font-medium ${snap.mihomo.online ? "text-[var(--u5-ok)]" : "text-[var(--u5-bad)]"}`}>
            {snap.mihomo.online ? tr("运行中") : tr("离线")}
          </span>
        </div>

        <SafeModePicker mode={snap.mihomo.mode} onConfirmMode={(next) => void onChangeMode(next)} />

        <div className="flex flex-col text-[length:var(--u5-fs-sm)]">
          <div className="flex items-center justify-between py-[3px]">
            <span className="text-[var(--u5-ink-2)]">{tr("内核版本")}</span>
            <span className="u5-mono font-medium text-[var(--u5-ink)]">{snap.mihomo.version}</span>
          </div>
          <div className="flex items-center justify-between py-[3px]">
            <span className="text-[var(--u5-ink-2)]">{tr("网络栈 / 内存")}</span>
            <span className="u5-mono font-medium text-[var(--u5-ink)]">
              {snap.mihomo.tunStack || "—"} /{" "}
              {typeof snap.mihomo.memoryMb === "number" && snap.mihomo.memoryMb > 0
                ? fmtBytes(snap.mihomo.memoryMb * 1024 * 1024)
                : "—"}
            </span>
          </div>
          <div className="flex items-center justify-between py-[3px]">
            <span className="text-[var(--u5-ink-2)]">{tr("活跃连接")}</span>
            <button
              type="button"
              onClick={() => onSubTabChange("flows")}
              className="u5-mono font-medium text-[var(--u5-blue)] hover:underline"
            >
              {tr("{0} 条明细", snap.mihomo.activeConnections)}
            </button>
          </div>
          <div className="flex items-center justify-between py-[3px]">
            <span className="text-[var(--u5-ink-2)]">{tr("分流规则")}</span>
            <button
              type="button"
              onClick={() => onSubTabChange("policy")}
              className="u5-mono font-medium text-[var(--u5-ink)] hover:text-[var(--u5-blue)]"
            >
              {tr("{0} 组 / {1} 条", snap.proxyGroups.length, totalRules.toLocaleString())}
            </button>
          </div>
        </div>
      </section>

      <section aria-busy={refreshing} className="u5-swap flex flex-col gap-2 border-t border-[var(--u5-hairline)] pt-3">
        <div className="flex items-center justify-between text-[length:var(--u5-fs-sm)]">
          <span className="font-semibold text-[var(--u5-ink)]">{tr("周期流量分布 ({0})", analyticsWin.toUpperCase())}</span>
          <span className="u5-mono text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-blue)]">
            {proxySharePct == null ? "—" : tr("{0}% 代理", proxySharePct)}
          </span>
        </div>

        <div className="flex h-[6px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
          <div className="h-full bg-[var(--u5-blue)]" style={{ width: `${proxySharePct == null ? 0 : proxySharePct}%` }} />
          <div className="h-full bg-[var(--u5-ok)]" style={{ width: `${proxySharePct == null ? 0 : 100 - proxySharePct}%` }} />
        </div>

        <div className="flex flex-col text-[length:var(--u5-fs-sm)]">
          <div className="flex items-center justify-between py-0.5">
            <span className="inline-flex items-center gap-1.5 text-[var(--u5-ink-2)]">
              <span className="h-2 w-2 rounded-full bg-[var(--u5-blue)]" />
              {tr("代理累计")}
            </span>
            <span className="u5-mono font-semibold text-[var(--u5-blue)]">{proxyTotal}</span>
          </div>
          <div className="flex items-center justify-between py-0.5">
            <span className="inline-flex items-center gap-1.5 text-[var(--u5-ink-2)]">
              <span className="h-2 w-2 rounded-full bg-[var(--u5-ok)]" />
              {tr("直连累计")}
            </span>
            <span className="u5-mono font-semibold text-[var(--u5-ok)]">{directTotal}</span>
          </div>
        </div>
      </section>

      <section className="flex flex-col gap-1 border-t border-[var(--u5-hairline)] pt-3">
        <div className="flex items-center justify-between">
          <span className="text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-ink)]">{tr("核心节点延迟")}</span>
          <button
            type="button"
            disabled={busyAction !== null}
            onClick={() => void onRunDelayTest()}
            className="text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-blue)] hover:underline disabled:opacity-50"
          >
            {busyAction === "delay" ? tr("测延迟中...") : tr("重测延迟")}
          </button>
        </div>
        <div className="flex flex-col">
          {coreNodesList.map((n) => {
            const isSelf = proxyOptionPriority(n.name) === 0;
            return (
              <button
                key={n.id}
                type="button"
                onClick={() => onSubTabChange("policy")}
                className="-mx-2 flex items-center justify-between gap-2 rounded-[var(--u5-r-xs)] px-2 py-1 text-left text-[length:var(--u5-fs-sm)] transition hover:bg-[var(--u5-hover)]"
              >
                <span className="flex min-w-0 items-center gap-1.5">
                  {isSelf && (
                    <span className="u5-badge bg-[var(--u5-blue-soft)] text-[var(--u5-blue)]">
                      {tr("自建")}
                    </span>
                  )}
                  <span className="[overflow-wrap:anywhere] font-medium text-[var(--u5-ink)]">{n.name}</span>
                </span>
                <span
                  className={`u5-mono shrink-0 text-[length:var(--u5-fs-sm)] font-medium ${
                    n.status === "tripped" ? "text-[var(--u5-bad)]" : latencyTextClass(n.latencyMs)
                  }`}
                >
                  {typeof n.latencyMs === "number" && n.latencyMs > 0 ? `${Math.round(n.latencyMs)} ms` : "—"}
                </span>
              </button>
            );
          })}
        </div>
      </section>

      <section aria-busy={refreshing} className="u5-swap flex flex-col gap-1.5 border-t border-[var(--u5-hairline)] pt-3">
        <div className="flex items-center justify-between">
          <span className="text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-ink)]">{tr("实时连接协议")}</span>
        </div>
        <div className="flex h-[6px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
          {protocolBreakdown.map((p) => (
            <div key={p.label} style={{ width: `${p.pct}%`, background: p.color }} title={`${p.label} ${p.pct}%`} />
          ))}
        </div>
        <div className="flex flex-wrap gap-x-3 gap-y-1 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-2)]">
          {protocolBreakdown.map((p) => (
            <span key={p.label} className="inline-flex items-center gap-1 whitespace-nowrap">
              <span className="h-1.5 w-1.5 rounded-full" style={{ background: p.color }} />
              {p.label} {p.pct}%
            </span>
          ))}
        </div>
      </section>

      <section className="flex flex-col gap-1.5 border-t border-[var(--u5-hairline)] pt-3">
        <div className="text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-ink)]">
          {tr("应用流量 ({0})", analyticsWin.toUpperCase())}
        </div>
        <div className="flex flex-col">
          {!appCategories.length && (
            <span className="text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              {reportFailed ? tr("该时段统计暂不可用") : analyticsLoaded ? tr("暂无数据") : tr("正在加载…")}
            </span>
          )}
          {appCategories.map((cat) => (
            <div
              key={cat.id}
              data-kubai-trigger
              className="-mx-1.5 flex items-center justify-between gap-2 rounded-[var(--u5-r-sm)] px-1.5 py-1 text-[length:var(--u5-fs-sm)] transition-colors hover:bg-[var(--u5-hover)]"
            >
              <span className="flex min-w-0 items-center gap-2 font-medium text-[var(--u5-ink)]">
                <ProxyCategoryIcon id={cat.id} label={cat.label} />
                <span className="truncate">{cat.label}</span>
              </span>
              <span className="u5-mono shrink-0 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">{fmtGb(cat.gb)}</span>
            </div>
          ))}
        </div>
      </section>
    </aside>
  );
}

function ProxyRankTable({
  rankTab,
  setRankTab,
  rankQuery,
  setRankQuery,
  activeRankRows,
  totalPeriodBytes,
  analyticsWin,
  refreshing,
  onInspectFlows,
}: {
  rankTab: RankTab;
  setRankTab: (tab: RankTab) => void;
  rankQuery: string;
  setRankQuery: (q: string) => void;
  activeRankRows: NonNullable<LiveTrafficAnalyticsResponse["topDomains"]>;
  totalPeriodBytes: number;
  analyticsWin: AnalyticsWin;
  refreshing: boolean;
  onInspectFlows: (query: string) => void;
}) {
  return (
    <section className="flex flex-col gap-3 border-t border-[var(--u5-hairline)] pt-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <CapsuleSeg
          className="[&>button]:!px-3.5"
          value={rankTab}
          onChange={(next) => {
            setRankTab(next);
            setRankQuery("");
          }}
          options={[
            { id: "domains", label: tr("热门域名") },
            { id: "rules", label: tr("规则命中") },
            { id: "proxies", label: tr("出口节点") },
            { id: "clients", label: tr("活跃终端") },
          ]}
        />
        <div className="u5-search w-[220px]">
          <Search size={13} className="shrink-0 text-[var(--u5-ink-3)]" />
          <input
            value={rankQuery}
            onChange={(e) => setRankQuery(e.target.value)}
            placeholder={tr("筛选当前排行")}
            aria-label={tr("筛选流量排行")}
          />
        </div>
      </div>

      <div aria-busy={refreshing} className="u5-swap overflow-x-auto">
        <table className="u5-table u5-ranks w-full table-fixed">
          <colgroup>
            <col />
            {rankTab === "domains" && <col className="w-[96px] xl:w-[106px]" />}
            <col className={rankTab === "domains" ? "w-[16%] xl:w-[14%]" : "w-[18%] xl:w-[15%]"} />
            <col className={rankTab === "domains" ? "w-[12%] xl:w-[14%]" : "w-[14%] xl:w-[16%]"} />
            <col className="w-[140px] xl:w-[156px]" />
            <col className="w-[58px] xl:w-[68px]" />
            <col className="w-[82px] xl:w-[90px]" />
          </colgroup>
          <thead>
            <tr>
              <th>
                {rankTab === "domains"
                  ? tr("目标域名")
                  : rankTab === "rules"
                    ? tr("命中规则")
                    : rankTab === "proxies"
                      ? tr("出口节点 / 策略")
                      : tr("局域网终端")}
              </th>
              {rankTab === "domains" && <th title={tr("直连按目标 IP，代理按出口节点归因")}>{tr("归属地区")}</th>}
              <th>{tr("路由方式")}</th>
              <th>{tr("流量占比")}</th>
              <th className="text-right">{tr("上传 / 下载")}</th>
              <th className="text-right">{tr("连接")}</th>
              <th className="text-right">{tr("{0} 累计", analyticsWin.toUpperCase())}</th>
            </tr>
          </thead>
          <tbody>
            {activeRankRows.length === 0 ? (
              <tr>
                <td colSpan={rankTab === "domains" ? 7 : 6} className="py-8 text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
                  {tr("暂无当前周期排行数据")}
                </td>
              </tr>
            ) : (
              activeRankRows.slice(0, 15).map((row) => {
                const pct = totalPeriodBytes > 0 ? Math.min(100, (row.total / totalPeriodBytes) * 100) : 0;
                const filterTarget = row.label || row.key;
                const flag = row.country ? regionFlag(row.country) : "";
                return (
                  <tr key={row.key} onClick={() => onInspectFlows(filterTarget)} className="cursor-pointer">
                    <td className="u5-mono truncate font-medium text-[var(--u5-ink)]" title={filterTarget}>
                      {rankTab === "domains" ? (
                        <TargetLabel text={filterTarget} />
                      ) : rankTab === "clients" ? (
                        <span className="flex min-w-0 items-center gap-2">
                          <DeviceIcon mac={row.key} ip={row.key} name={filterTarget} size={22} />
                          <span className="truncate">{filterTarget}</span>
                        </span>
                      ) : (
                        <span className="block truncate">{filterTarget}</span>
                      )}
                    </td>
                    {rankTab === "domains" && (
                      <td
                        className="whitespace-nowrap text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]"
                        title={row.country ? (row.isProxy ? tr("{0}（出口归因）", regionLabel(row.country)) : regionLabel(row.country)) : undefined}
                      >
                        {row.country ? (
                          <span className="inline-flex items-center gap-1.5">
                            {flag && <span aria-hidden="true" className="text-[length:var(--u5-fs-base)] leading-none">{flag}</span>}
                            <span>{regionLabel(row.country)}</span>
                          </span>
                        ) : (
                          <span className="text-[var(--u5-ink-3)]">-</span>
                        )}
                      </td>
                    )}
                    <td>
                      <span
                        className={`u5-badge max-w-full whitespace-normal [overflow-wrap:anywhere] ${
                          row.isProxy
                            ? "bg-[var(--u5-blue-soft)] text-[var(--u5-blue)]"
                            : "bg-[var(--u5-ok-soft)] text-[var(--u5-ok)]"
                        }`}
                      >
                        {row.egress || (row.isProxy ? tr("代理") : tr("直连"))}
                      </span>
                    </td>
                    <td>
                      <div className="h-[5px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
                        <div
                          className="h-full rounded-full"
                          style={{
                            width: `${pct.toFixed(1)}%`,
                            minWidth: row.total > 0 ? "2px" : undefined,
                            background: row.isProxy ? "var(--u5-blue)" : "var(--u5-ok)",
                          }}
                        />
                      </div>
                    </td>
                    <td className="u5-mono whitespace-nowrap text-right text-[length:var(--u5-fs-sm)]">
                      <span className="text-[var(--rate-up)]">↑{fmtBytes(row.up)}</span>{" "}
                      <span className="text-[var(--rate-down)]">↓{fmtBytes(row.down)}</span>
                    </td>
                    <td className="u5-mono text-right text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
                      {row.conns > 0 ? fmtCount(row.conns) : "-"}
                    </td>
                    <td className="u5-mono text-right font-semibold text-[var(--u5-ink)]">{fmtBytes(row.total)}</td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function ProxyOverviewMobile({
  snap,
  analytics,
  analyticsWin,
  shownWin,
  setAnalyticsWin,
  reportFailed,
  proxyTotal,
  directTotal,
  proxyDownSeries,
  proxyUpSeries,
  liveSpanLabel,
  chartStartClock,
  peakUpMbps,
  peakDownMbps,
  totalPeriodBytes,
  selectedRegionCode,
  setSelectedRegionCode,
  rankTab,
  setRankTab,
  onSubTabChange,
  onInspectFlows,
}: {
  snap: NetworkSnapshot;
  analytics: LiveTrafficAnalyticsResponse | null;
  analyticsWin: AnalyticsWin;
  shownWin: AnalyticsWin;
  setAnalyticsWin: (w: AnalyticsWin) => void;
  reportFailed: boolean;
  proxyTotal: string;
  directTotal: string;
  proxyDownSeries: number[];
  proxyUpSeries: number[];
  liveSpanLabel: string;
  chartStartClock: string;
  peakUpMbps: number;
  peakDownMbps: number;
  totalPeriodBytes: number;
  selectedRegionCode: string;
  setSelectedRegionCode: (c: string) => void;
  rankTab: RankTab;
  setRankTab: (t: RankTab) => void;
  onSubTabChange: (tab: ProxySubTab) => void;
  onInspectFlows: (query: string) => void;
}) {
  const refreshing = shownWin !== analyticsWin;
  const mobileRankList = rankTab === "rules" ? analytics?.topRules ?? [] : analytics?.topDomains ?? [];

  const mobileRegionSubHeader = (
    <>
      <OutlineSeg
        ariaLabel={tr("代理统计周期")}
        value={analyticsWin}
        onChange={setAnalyticsWin}
        options={[
          { id: "24h", label: "24H" },
          { id: "7d", label: tr("7 天") },
          { id: "30d", label: tr("30 天") },
          { id: "90d", label: tr("90 天") },
        ]}
      />
      <div aria-busy={refreshing} className="u5-swap grid grid-cols-2 gap-2">
        <div className="flex items-center justify-between gap-2 rounded-[var(--u5-r-sm)] bg-[var(--u5-subtle)] px-3 py-2">
          <span className="inline-flex items-center gap-1.5 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-2)]">
            <span className="h-2 w-2 shrink-0 rounded-full bg-[var(--u5-blue)]" />
            {tr("代理累计")}
          </span>
          <span className="u5-mono text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-blue)]">{proxyTotal}</span>
        </div>
        <div className="flex items-center justify-between gap-2 rounded-[var(--u5-r-sm)] bg-[var(--u5-subtle)] px-3 py-2">
          <span className="inline-flex items-center gap-1.5 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-2)]">
            <span className="h-2 w-2 shrink-0 rounded-full bg-[var(--u5-ok)]" />
            {tr("直连累计")}
          </span>
          <span className="u5-mono text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-ok)]">{directTotal}</span>
        </div>
      </div>
      {reportFailed && (
        <span role="status" className="text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">
          {tr("该时段统计暂不可用")}
        </span>
      )}
    </>
  );

  return (
    <div className="flex w-full flex-col gap-3.5 px-4 py-3">
      <MobileGlassHeader
        title={tr("代理与连接")}
        right={
          <button
            type="button"
            onClick={() => window.dispatchEvent(new CustomEvent("homelab:open-search"))}
            aria-label={tr("全局搜索")}
            className="u5-glass-btn"
          >
            <Search size={17} strokeWidth={1.9} />
          </button>
        }
      />
      <OutlineSeg
        ariaLabel={tr("代理页面切换")}
        value="overview"
        onChange={onSubTabChange}
        options={[
          { id: "overview", label: tr("流向") },
          { id: "policy", label: tr("策略与节点") },
          { id: "flows", label: tr("实时连接") },
        ]}
      />

      <section className="u5-m-card flex flex-col gap-2.5 p-4">
        <div className="flex items-center justify-between gap-2">
          <span className="u5-sec-title">{tr("代理实时吞吐")}</span>
          <span className="u5-mono text-[length:var(--u5-fs-sm)] font-semibold text-[var(--u5-blue)]">
            {tr("实时代理 {0}", fmtMbps(snap.mihomo.proxyRateMbps))}
          </span>
        </div>
        <div className="u5-mono flex flex-wrap items-center justify-between gap-2 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
          <span>{liveSpanLabel}</span>
          <span className="inline-flex items-center gap-1.5">
            <span>{tr("峰值")}</span>
            <span className="text-[var(--rate-up)]">↑ {formatPeakMbpsLabel(peakUpMbps)}</span>
            <span>/</span>
            <span className="text-[var(--rate-down)]">↓ {formatPeakMbpsLabel(peakDownMbps)}</span>
          </span>
        </div>
        <div className="[&>div>div:nth-child(2)]:hidden">
          <DualAreaChart
            downSeries={proxyDownSeries}
            upSeries={proxyUpSeries}
            xLabels={[]}
            height={108}
          />
        </div>
        <div className="u5-mono flex items-center justify-between text-[length:var(--u5-fs-xs)] leading-none text-[var(--u5-ink-3)]">
          <span>{chartStartClock}</span>
          <span>{tr("现在")}</span>
        </div>
      </section>

      <section className="u5-m-card flex flex-col gap-3 p-4">
        {analytics ? (
          <>
            <TrafficRegions
              data={analytics}
              bare
              expandable
              busy={refreshing}
              hideWindowBadge
              subHeader={mobileRegionSubHeader}
              activeCode={selectedRegionCode}
              onSelectCode={setSelectedRegionCode}
            />
            <RegionDetailsGrid
              data={analytics}
              selectedCode={selectedRegionCode}
              onSelectCode={setSelectedRegionCode}
              onInspectDomain={onInspectFlows}
            />
          </>
        ) : (
          <div className="flex flex-col gap-2.5">
            <h2 className="text-[length:var(--u5-fs-md)] font-semibold text-[var(--u5-ink)]">{tr("访问地区")}</h2>
            {mobileRegionSubHeader}
            <div className="py-8 text-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              {reportFailed ? tr("该时段统计暂不可用") : tr("正在加载…")}
            </div>
          </div>
        )}
      </section>

      <section className="u5-m-card flex flex-col gap-3 p-4">
        <div className="flex items-center justify-between gap-2">
          <div className="w-[186px]">
            <OutlineSeg
              ariaLabel={tr("热门排行切换")}
              value={rankTab === "rules" ? "rules" : "domains"}
              onChange={(next) => setRankTab(next)}
              options={[
                { id: "domains", label: tr("热门域名") },
                { id: "rules", label: tr("规则命中") },
              ]}
            />
          </div>
          <span className="u5-mono text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{shownWin.toUpperCase()}</span>
        </div>
        <div aria-busy={refreshing} className="u5-swap flex flex-col gap-2.5">
          {mobileRankList.slice(0, 8).map((row) => {
            const sharePct = totalPeriodBytes > 0 ? Math.min(100, (row.total / totalPeriodBytes) * 100) : 0;
            return (
              <button
                key={row.key}
                type="button"
                onClick={() => onInspectFlows(row.label || row.key)}
                className="flex flex-col gap-1 text-left"
              >
                <div className="flex items-center justify-between gap-2 text-[length:var(--u5-fs-sm)]">
                  <span className="u5-mono min-w-0 flex-1 font-medium text-[var(--u5-ink)]">
                    <TargetLabel text={row.label || row.key} />
                  </span>
                  <span className="u5-mono shrink-0 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-2)]">{fmtBytes(row.total)}</span>
                </div>
                <div className="h-[4px] w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
                  <div
                    className="h-full rounded-full"
                    style={{
                      width: `${sharePct.toFixed(1)}%`,
                      minWidth: row.total > 0 ? "2px" : undefined,
                      background: row.isProxy ? "var(--u5-blue)" : "var(--u5-ok)",
                    }}
                  />
                </div>
              </button>
            );
          })}
        </div>
      </section>
    </div>
  );
}

interface ProxyOverviewTabProps {
  snap: NetworkSnapshot;
  compact: boolean;
  totalRules: number;
  busyAction: string | null;
  onSubTabChange: (tab: ProxySubTab) => void;
  onChangeMode: (mode: MihomoMode) => Promise<void>;
  onRunDelayTest: () => Promise<void>;
  onInspectFlows: (query: string) => void;
}

export function ProxyOverviewTab({
  snap,
  compact,
  totalRules,
  busyAction,
  onSubTabChange,
  onChangeMode,
  onRunDelayTest,
  onInspectFlows,
}: ProxyOverviewTabProps) {
  const [analyticsWin, setAnalyticsWin] = useState<AnalyticsWin>("24h");
  const [reportState, setReportState] = useState<{ data: LiveTrafficAnalyticsResponse | null; failed: boolean }>({
    data: null,
    failed: false,
  });
  const reportCache = useRef(new Map<AnalyticsWin, LiveTrafficAnalyticsResponse>());
  const [rankTab, setRankTab] = useState<RankTab>("domains");
  const [rankQuery, setRankQuery] = useState("");
  const [regionCode, setRegionCode] = useState({ selected: "", hovered: "" });

  useEffect(() => {
    setRegionCode({ selected: "", hovered: "" });
    // Keep the previous period on screen until the new one is ready; a period seen before shows at once.
    const cached = reportCache.current.get(analyticsWin);
    setReportState((prev) => ({ data: cached ?? prev.data, failed: false }));
    const ctrl = new AbortController();
    void fetchLiveTrafficAnalytics(analyticsWin, "", "", ctrl.signal).then((res) => {
      if (ctrl.signal.aborted) return;
      if (res && windowTotals(res, analyticsWin)) {
        reportCache.current.set(analyticsWin, res);
        setReportState({ data: res, failed: false });
      } else if (!cached) setReportState({ data: null, failed: true });
    });
    return () => ctrl.abort();
  }, [analyticsWin]);

  // Labels follow the period the figures belong to, not the one still loading.
  const shownWin = (reportState.data?.window as AnalyticsWin | undefined) ?? analyticsWin;
  const refreshing = shownWin !== analyticsWin;
  const totals = windowTotals(reportState.data, shownWin);
  const analytics = totals ? reportState.data : null;

  const protocolBreakdown = useMemo(() => computeProtocolBreakdown(snap.flows), [snap.flows]);
  const proxyDownSeries = useMemo(() => snap.mihomo.proxyRates.map((r) => (r.down * 8) / 1e6), [snap.mihomo.proxyRates]);
  const proxyUpSeries = useMemo(() => snap.mihomo.proxyRates.map((r) => (r.up * 8) / 1e6), [snap.mihomo.proxyRates]);
  const coreNodesList = useMemo(() => coreNodesForOverview(snap.usNodes), [snap.usNodes]);
  const liveSpanLabel = rateSpanLabel(snap.mihomo.proxyRates) || tr("近 40 分钟");
  const chartStartClock = useMemo(
    () => formatChartStartClock(snap.mihomo.proxyRates, snap.sampledAt),
    [snap.mihomo.proxyRates, snap.sampledAt],
  );
  const peakUpMbps = useMemo(
    () => (proxyUpSeries.length > 0 ? Math.max(...proxyUpSeries.filter(Number.isFinite), 0) : -1),
    [proxyUpSeries],
  );
  const peakDownMbps = useMemo(
    () => (proxyDownSeries.length > 0 ? Math.max(...proxyDownSeries.filter(Number.isFinite), 0) : -1),
    [proxyDownSeries],
  );

  const activeRankRows = useMemo(() => {
    const rawRankRows =
      rankTab === "domains"
        ? analytics?.topDomains ?? []
        : rankTab === "rules"
          ? analytics?.topRules ?? []
          : rankTab === "proxies"
            ? analytics?.topProxies ?? []
            : analytics?.topClients ?? [];
    const q = rankQuery.trim().toLowerCase();
    if (!q) return rawRankRows;
    return rawRankRows.filter((r) =>
      `${r.label || ""} ${r.key} ${r.rule || ""} ${r.egress || ""} ${r.country || ""}`.toLowerCase().includes(q),
    );
  }, [analytics, rankTab, rankQuery]);

  const totalPeriodBytes = useMemo(() => {
    if (analytics?.summary) {
      const sumTotal = (analytics.summary.totalUp || 0) + (analytics.summary.totalDown || 0);
      if (sumTotal > 0) return sumTotal;
    }
    return Math.max(1, activeRankRows.reduce((acc, r) => acc + r.total, 0));
  }, [analytics, activeRankRows]);

  const proxyTotal = totals ? fmtGb(totals.proxy) : "—";
  const directTotal = totals ? fmtGb(totals.direct) : "—";
  const proxySharePct =
    totals && totals.proxy + totals.direct > 0
      ? Math.round((totals.proxy / (totals.proxy + totals.direct)) * 1000) / 10
      : null;

  const appCategories =
    analytics?.appInsights?.categories && analytics.appInsights.categories.length > 0
      ? analytics.appInsights.categories.slice(0, 6).map((c) => ({
          id: c.id,
          label: c.label,
          gb: c.total / 1073741824,
        }))
      : [];

  if (compact) {
    return (
      <ProxyOverviewMobile
        snap={snap}
        analytics={analytics}
        analyticsWin={analyticsWin}
        shownWin={shownWin}
        setAnalyticsWin={setAnalyticsWin}
        reportFailed={reportState.failed}
        proxyTotal={proxyTotal}
        directTotal={directTotal}
        proxyDownSeries={proxyDownSeries}
        proxyUpSeries={proxyUpSeries}
        liveSpanLabel={liveSpanLabel}
        chartStartClock={chartStartClock}
        peakUpMbps={peakUpMbps}
        peakDownMbps={peakDownMbps}
        totalPeriodBytes={totalPeriodBytes}
        selectedRegionCode={regionCode.selected}
        setSelectedRegionCode={(selected) => setRegionCode((prev) => ({ ...prev, selected }))}
        rankTab={rankTab}
        setRankTab={setRankTab}
        onSubTabChange={onSubTabChange}
        onInspectFlows={onInspectFlows}
      />
    );
  }

  const periodSwitcher = (
    <CapsuleSeg
      value={analyticsWin}
      onChange={setAnalyticsWin}
      options={[
        { id: "24h", label: "24H" },
        { id: "7d", label: tr("7 天") },
        { id: "30d", label: tr("30 天") },
        { id: "90d", label: tr("90 天") },
      ]}
    />
  );

  return (
    <div className="grid min-h-0 flex-1 grid-cols-[268px_minmax(0,1fr)] overflow-hidden bg-[var(--u5-canvas)] lg:grid-cols-[312px_minmax(0,1fr)] xl:grid-cols-[328px_minmax(0,1fr)]">
      <ProxyOverviewRail
        snap={snap}
        analyticsWin={shownWin}
        refreshing={refreshing}
        totalRules={totalRules}
        proxyTotal={proxyTotal}
        directTotal={directTotal}
        proxySharePct={proxySharePct}
        busyAction={busyAction}
        coreNodesList={coreNodesList}
        protocolBreakdown={protocolBreakdown}
        appCategories={appCategories}
        analyticsLoaded={Boolean(analytics)}
        reportFailed={reportState.failed}
        onSubTabChange={onSubTabChange}
        onChangeMode={onChangeMode}
        onRunDelayTest={onRunDelayTest}
      />

      <main className="u5-pane-scroll flex min-h-0 min-w-0 flex-col gap-6 bg-[var(--u5-canvas)] px-4 py-6 lg:px-8">
        <section className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <span className="text-[length:var(--u5-fs-md)] font-semibold text-[var(--u5-ink)]">{tr("代理实时吞吐")}</span>
              <span className="u5-badge u5-mono bg-[var(--u5-subtle)] text-[var(--u5-ink-2)]">
                {liveSpanLabel}
              </span>
              <span className="u5-mono text-[length:var(--u5-fs-sm)] font-medium text-[var(--u5-blue)]">
                {tr("实时 {0}", fmtMbps(snap.mihomo.proxyRateMbps))}
              </span>
            </div>
            <div className="u5-mono flex flex-wrap items-center gap-2 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-2)]">
              <span className="text-[var(--u5-ink-3)]">{tr("峰值")}</span>
              <span className="text-[var(--rate-up)]">↑ {formatPeakMbpsLabel(peakUpMbps)}</span>
              <span className="text-[var(--u5-ink-3)]">/</span>
              <span className="text-[var(--rate-down)]">↓ {formatPeakMbpsLabel(peakDownMbps)}</span>
            </div>
          </div>
          <div className="[&>div>div:nth-child(2)]:hidden">
            <DualAreaChart
              downSeries={proxyDownSeries}
              upSeries={proxyUpSeries}
              xLabels={[]}
              height={164}
            />
          </div>
          <div className="u5-mono flex items-center justify-between text-[length:var(--u5-fs-xs)] leading-none text-[var(--u5-ink-3)]">
            <span>{chartStartClock}</span>
            <span>{tr("现在")}</span>
          </div>
        </section>

        <section className="flex flex-col gap-4 border-t border-[var(--u5-hairline)] pt-5">
          {analytics ? (
            <>
              <TrafficRegions
                data={analytics}
                bare
                expandable
                busy={refreshing}
                headerAction={periodSwitcher}
                activeCode={regionCode.hovered || regionCode.selected}
                onSelectCode={(selected) => setRegionCode((prev) => ({ ...prev, selected }))}
              />
              <RegionDetailsGrid
                data={analytics}
                selectedCode={regionCode.selected}
                onSelectCode={(selected) => setRegionCode((prev) => ({ ...prev, selected }))}
                onInspectDomain={onInspectFlows}
              />
            </>
          ) : (
            <div className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[length:var(--u5-fs-md)] font-semibold text-[var(--u5-ink)]">{tr("访问地区")}</span>
                {periodSwitcher}
              </div>
              <div className="flex h-[200px] items-center justify-center text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
                {reportState.failed ? tr("该时段统计暂不可用") : tr("正在加载…")}
              </div>
            </div>
          )}
        </section>

        <ProxyRankTable
          rankTab={rankTab}
          setRankTab={setRankTab}
          rankQuery={rankQuery}
          setRankQuery={setRankQuery}
          activeRankRows={activeRankRows}
          totalPeriodBytes={totalPeriodBytes}
          analyticsWin={shownWin}
          refreshing={refreshing}
          onInspectFlows={onInspectFlows}
        />
      </main>
    </div>
  );
}
