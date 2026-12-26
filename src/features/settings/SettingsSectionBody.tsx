import { tr, trServer } from "../../i18n/index.ts";
import React, { useEffect, useState } from "react";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { IconArrowUpRight as ArrowUpRight, IconRefresh as RefreshCw } from "../../components/v5/KubaiIcons";
import type { NetworkSnapshot } from "../../types/network";
import type { ThemePreference } from "../../utils/theme";
import { fetchZoneFirewall, type ZoneFirewallRule } from "../../engine/policy6Api";
import {
  displayProtoPort,
  displayZoneRuleName,
  zoneActionBadgeClass,
  zoneActionLabel,
  zoneShortZh,
  zoneState,
  zoneStatusBadgeClass,
  zoneStatusTone,
} from "../policy/policyHelpers";
import { SqmControl, UpnpAudit } from "../../components/control/GatewayControls";
import { AuditLogPanel } from "../../components/tools/AuditLogPanel";
import { ExposurePanel } from "../../components/gateway/ExposurePanel";
import { NotifyPanel } from "../../components/gateway/NotifyPanel";
import { DhcpLedgerPanel } from "../../components/gateway/DhcpLedgerPanel";
import { WanEventsPanel } from "../../components/gateway/WanEventsPanel";
import { DnsObservePanel } from "../../components/observe/DnsObservePanel";
import { errorText, getJSON, postJSON } from "../../components/tools/toolsApi";
import { CapsuleSeg, OutlineSeg } from "../../components/v5/UniFiPrimitives";
import { PRODUCT } from "../../lib/version";
import { LanguageSetting } from "./LanguageSetting";
import { fmtKernel, type OtaStatus, type SettingKey } from "./SettingsNavConfig";

interface SettingsSectionBodyProps {
  active: SettingKey;
  snap: NetworkSnapshot;
  live: boolean;
  compact: boolean;
  themePref: ThemePreference;
  onChangeThemePref: (pref: ThemePreference) => void;
  armedKey: "wan" | "reboot" | null;
  busyKey: string | null;
  onWanReconnect: () => void;
  onSysMsg: (msg: { tone: "ok" | "err"; text: string } | null) => void;
  onSelectSection: (key: SettingKey) => void;
  portForwardSlot: React.ReactNode;
  crontabSlot: React.ReactNode;
  systemBackupSlot: React.ReactNode;
  systemMaintenanceSlot: React.ReactNode;
}

/**
 * Router-native (LuCI) page URL. The panel is served on a non-80 port, so a bare
 * relative path would resolve against the panel origin and get swallowed by the SPA
 * fallback. Always build an absolute URL against the router address.
 */
export function luciPageUrl(path: string, gatewayIp?: string): string {
  const host = gatewayIp || (typeof window !== "undefined" ? window.location.hostname : "");
  return host ? `http://${host}${path}` : path;
}

function FirewallZoneSection({
  snap,
  onSelectSection,
}: {
  snap: NetworkSnapshot;
  onSelectSection: (key: SettingKey) => void;
}) {
  const [zoneStateData, setZoneStateData] = useState<{
    status: "loading" | "ok" | "failed";
    rules: ZoneFirewallRule[];
    iotCount: number;
  }>({ status: "loading", rules: [], iotCount: 0 });

  useEffect(() => {
    const ctrl = new AbortController();
    fetchZoneFirewall(ctrl.signal)
      .then((res) => {
        if (ctrl.signal.aborted) return;
        if (res && Array.isArray(res.rules)) {
          setZoneStateData({ status: "ok", rules: res.rules, iotCount: res.iotCount });
        } else {
          setZoneStateData({ status: "failed", rules: [], iotCount: 0 });
        }
      })
      .catch((err: unknown) => {
        if (!ctrl.signal.aborted) {
          if (!(err instanceof DOMException && err.name === "AbortError")) {
            console.warn("[FirewallZoneSection] failed to fetch zone rules:", err);
          }
          setZoneStateData({ status: "failed", rules: [], iotCount: 0 });
        }
      });
    return () => ctrl.abort();
  }, []);

  const hasZoneRules = zoneStateData.status === "ok";
  const enforcedCount = hasZoneRules
    ? zoneStateData.rules.filter((r) => r.enabled && r.kernelEnforced === true).length
    : null;
  const pendingCount = hasZoneRules
    ? zoneStateData.rules.filter((r) => (r.enabled && !r.kernelEnforced) || (!r.enabled && !!r.kernelEnforced)).length
    : null;
  const disabledCount = hasZoneRules
    ? zoneStateData.rules.filter((r) => !r.enabled && !r.kernelEnforced).length
    : null;

  const fallbackEnabled = snap.firewallRules.filter((r) => r.enabled).length;
  const fallbackDisabled = snap.firewallRules.filter((r) => !r.enabled).length;

  const visibleZoneRules = hasZoneRules
    ? [...zoneStateData.rules].sort((a, b) => Number(zoneStatusTone(b) === "warn") - Number(zoneStatusTone(a) === "warn"))
    : [];

  return (
    <div className="flex max-w-[840px] flex-col gap-5">
      <section className="u5-m-card flex flex-col gap-4 p-4 lg:!rounded-none lg:!border-0 lg:!bg-transparent lg:p-0 lg:!shadow-none">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-baseline gap-2.5">
            <span className="u5-sec-title">{tr("区域防火墙")}</span>
            <span className="u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              {hasZoneRules
                ? tr("已标记 IoT {0} 台", zoneStateData.iotCount)
                : snap.firewallRules.length > 0
                  ? tr("内核策略 {0} 条", snap.firewallRules.length)
                  : tr("fw4 默认区域基线")}
            </span>
          </div>
          <a href="/policy" className="u5-btn u5-btn-secondary">
            <span>{tr("管理安全域矩阵")}</span>
            <ArrowUpRight size={13} />
          </a>
        </div>

        <div className="grid grid-cols-3 gap-2.5">
          <div className="rounded-[var(--u5-r-panel)] border border-[var(--u5-hairline)] bg-[var(--u5-surface)] px-3.5 py-3">
            <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("已生效")}</div>
            <div className="u5-mono mt-1 text-[length:var(--u5-fs-lg)] font-semibold text-[var(--u5-ok)]">
              {enforcedCount !== null ? enforcedCount : snap.firewallRules.length > 0 ? fallbackEnabled : "—"}
            </div>
          </div>
          <div className="rounded-[var(--u5-r-panel)] border border-[var(--u5-hairline)] bg-[var(--u5-surface)] px-3.5 py-3">
            <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("待核实")}</div>
            <div className="u5-mono mt-1 text-[length:var(--u5-fs-lg)] font-semibold text-[var(--u5-warn)]">
              {pendingCount !== null ? pendingCount : "—"}
            </div>
          </div>
          <div className="rounded-[var(--u5-r-panel)] border border-[var(--u5-hairline)] bg-[var(--u5-surface)] px-3.5 py-3">
            <div className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("已停用")}</div>
            <div className="u5-mono mt-1 text-[length:var(--u5-fs-lg)] font-semibold text-[var(--u5-ink-2)]">
              {disabledCount !== null ? disabledCount : snap.firewallRules.length > 0 ? fallbackDisabled : "—"}
            </div>
          </div>
        </div>
      </section>

      <section className="u5-m-card flex flex-col gap-2.5 p-4 lg:!rounded-none lg:!border-0 lg:!border-t lg:!border-[var(--u5-hairline)] lg:!bg-transparent lg:px-0 lg:pb-0 lg:pt-5 lg:!shadow-none">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]">{tr("区域策略明细")}</span>
          <span className="u5-mono text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
            {hasZoneRules ? tr("{0} 条", visibleZoneRules.length) : snap.firewallRules.length > 0 ? tr("{0} 条", snap.firewallRules.length) : ""}
          </span>
        </div>

        {zoneStateData.status === "loading" ? (
          <div className="py-4 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{tr("正在读取安全域策略…")}</div>
        ) : hasZoneRules && visibleZoneRules.length > 0 ? (
          <div className="divide-y divide-[var(--u5-hairline)] border-t border-[var(--u5-hairline)]">
            {visibleZoneRules.map((r) => {
              const tone = zoneStatusTone(r);
              return (
                <div key={r.id} className="flex items-center justify-between gap-3 py-2.5 text-[length:var(--u5-fs-sm)] last:border-b-0">
                  <div className="min-w-0 flex-1">
                    <div className="truncate font-medium text-[var(--u5-ink)]">{displayZoneRuleName(r)}</div>
                    <div className="u5-mono mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
                      <span>
                        {zoneShortZh(r.srcZone)} → {zoneShortZh(r.dstZone)}
                      </span>
                      <span
                        className={`u5-badge rounded-[var(--u5-r-xs)] px-1.5 py-0.5 text-[length:var(--u5-fs-xs)] font-medium ${zoneActionBadgeClass(r.action)}`}
                      >
                        {zoneActionLabel(r.action)}
                      </span>
                      <span>{displayProtoPort(r)}</span>
                    </div>
                  </div>
                  <span
                    className={`u5-badge shrink-0 rounded-[var(--u5-r-xs)] px-2 py-0.5 text-[length:var(--u5-fs-xs)] font-medium ${zoneStatusBadgeClass(tone)}`}
                  >
                    {zoneState(r)}
                  </span>
                </div>
              );
            })}
          </div>
        ) : snap.firewallRules.length > 0 ? (
          <div className="divide-y divide-[var(--u5-hairline)] border-t border-[var(--u5-hairline)]">
            {snap.firewallRules.map((r) => (
              <div key={r.id} className="flex items-center justify-between gap-3 py-2.5 text-[length:var(--u5-fs-sm)] last:border-b-0">
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium text-[var(--u5-ink)]">{r.name}</div>
                  <div className="u5-mono mt-0.5 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">
                    {r.src} → {r.dst} / {r.action === "block" ? tr("拦截") : r.action === "return-only" ? tr("端口限制") : tr("允许")}
                  </div>
                </div>
                <span
                  className={`u5-badge ${
                    r.enabled
                      ? "bg-[var(--u5-ok-soft)] text-[var(--u5-ok)]"
                      : "bg-[var(--u5-subtle)] text-[var(--u5-ink-3)]"
                  }`}
                >
                  {r.enabled ? tr("已启用") : tr("已停用")}
                </span>
              </div>
            ))}
          </div>
        ) : (
          <div className="py-4 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
            {zoneStateData.status === "failed" ? tr("安全域状态读取失败，请前往安全域矩阵核对") : tr("当前仅按 fw4 默认区域基线运行")}
          </div>
        )}
      </section>

      <section className="u5-m-card flex flex-wrap items-center justify-between gap-3 p-4 lg:!rounded-none lg:!border-0 lg:!border-t lg:!border-[var(--u5-hairline)] lg:!bg-transparent lg:px-0 lg:pb-0 lg:pt-5 lg:!shadow-none">
        <span className="text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]">{tr("端口转发与 UPnP")}</span>
        <button
          type="button"
          onClick={() => onSelectSection("portforward")}
          className="u5-btn u5-btn-secondary"
        >
          <span>{tr("前往端口转发")}</span>
          <ArrowUpRight size={13} />
        </button>
      </section>
    </div>
  );
}

export function SettingsSectionBody({
  active,
  snap,
  live,
  compact,
  themePref,
  onChangeThemePref,
  armedKey,
  busyKey,
  onWanReconnect,
  onSysMsg,
  onSelectSection,
  portForwardSlot,
  crontabSlot,
  systemBackupSlot,
  systemMaintenanceSlot,
}: SettingsSectionBodyProps) {
  const [ota, setOta] = useState<OtaStatus | null>(null);
  const [checkingOta, setCheckingOta] = useState(false);
  useDeferPageUpdate(checkingOta);

  useEffect(() => {
    const ctrl = new AbortController();
    getJSON<OtaStatus>("/api/v1/system/ota", ctrl.signal)
      .then((res) => {
        if (!ctrl.signal.aborted) setOta(res);
      })
      .catch((err: unknown) => {
        if (!ctrl.signal.aborted) {
          if (!(err instanceof DOMException && err.name === "AbortError")) {
            console.warn("[SettingsSectionBody] OTA check failed:", err);
          }
          setOta(null);
        }
      });
    return () => ctrl.abort();
  }, []);

  const checkOta = async () => {
    if (checkingOta) return;
    setCheckingOta(true);
    onSysMsg(null);
    // The router answers from its five-minute cache, so a check can finish
    // before the spinner is even painted; hold the busy state briefly so the
    // click always produces visible feedback.
    const startedAt = Date.now();
    try {
      const res = await postJSON<OtaStatus>("/api/v1/system/ota", {});
      setOta(res);
      if (res.status === "error" && res.error) onSysMsg({ tone: "err", text: trServer(res.error) });
    } catch (e) {
      setOta({ currentVersion: snap.router.osVersion, status: "error", error: errorText(e) });
    } finally {
      const spent = Date.now() - startedAt;
      if (spent < 600) await new Promise((resolve) => setTimeout(resolve, 600 - spent));
      setCheckingOta(false);
    }
  };

  // A short, human clock for "last checked"; the router reports milliseconds.
  const otaCheckedAt = ota?.checkedAt ? new Date(ota.checkedAt) : null;
  const otaCheckedLabel = otaCheckedAt
    ? `${String(otaCheckedAt.getHours()).padStart(2, "0")}:${String(otaCheckedAt.getMinutes()).padStart(2, "0")}`
    : "";
  // The router always fills error text for a failed check, so no local fallback.
  const otaFailed = ota?.status === "error" && ota.error ? trServer(ota.error) : "";

  if (active === "firewall") {
    return <FirewallZoneSection snap={snap} onSelectSection={onSelectSection} />;
  }

  if (active === "wan") {
    return (
      <>
        <section className="u5-m-card flex flex-col gap-4 p-4 lg:!rounded-none lg:!border-0 lg:!bg-transparent lg:p-0 lg:!shadow-none">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="u5-sec-title">{tr("外网宽带")}</span>
            <button
              type="button"
              disabled={busyKey === "wan"}
              onClick={onWanReconnect}
              className={`u5-btn ${armedKey === "wan" ? "u5-btn-danger" : "u5-btn-secondary"}`}
            >
              <RefreshCw size={13} className={busyKey === "wan" ? "animate-spin" : ""} />
              <span>{armedKey === "wan" ? tr("确认重拨") : tr("PPPoE 重拨")}</span>
            </button>
          </div>
          <div className="grid grid-cols-1 gap-x-8 gap-y-2.5 py-1 text-[length:var(--u5-fs-sm)] sm:grid-cols-2">
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("运营商线路")}</span>
              <span className="font-medium text-[var(--u5-ink)]">{snap.router.ispDisplay || snap.router.ispName}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("公网 IPv4")}</span>
              <span className="u5-mono font-medium text-[var(--u5-ink)]">{snap.router.wanIp || "—"}</span>
            </div>
            <div className="flex flex-col justify-between gap-1 [overflow-wrap:anywhere] md:flex-row">
              <span className="text-[var(--u5-ink-3)]">{tr("IPv6 前缀")}</span>
              <span className="u5-mono font-medium text-[var(--u5-ink)]">{snap.router.wanAddress?.ipv6Prefix || "—"}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("当前拨号状态")}</span>
              <span className="font-medium text-[var(--u5-ok)]">{snap.router.publicState}</span>
            </div>
          </div>
        </section>
        <WanEventsPanel />
      </>
    );
  }

  if (active === "lan") return <DhcpLedgerPanel />;

  if (active === "dns") {
    return (
      <div className="flex flex-col gap-6">
        <section className="u5-m-card flex flex-col gap-4 p-4 lg:!rounded-none lg:!border-0 lg:!bg-transparent lg:p-0 lg:!shadow-none">
          <span className="u5-sec-title">{tr("DNS 上游")}</span>
          <div className="grid grid-cols-1 gap-x-8 gap-y-3 py-1 text-[length:var(--u5-fs-sm)] sm:grid-cols-2">
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("运行模式")}</span>
              <span className="u5-mono font-medium text-[var(--u5-ink)]">{snap.dns.mode}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("缓存命中率")}</span>
              <span className="u5-mono font-medium text-[var(--u5-ok)]">
                {snap.dns.cacheHitPct > 0 ? `${snap.dns.cacheHitPct.toFixed(1)}%` : "—"}
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("国内上游 DNS")}</span>
              <span className="u5-mono text-[var(--u5-ink)]">{snap.dns.upstreamCn}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[var(--u5-ink-3)]">{tr("境外加密上游")}</span>
              <span className="u5-mono text-[var(--u5-ink)]">{snap.dns.upstreamGlobal}</span>
            </div>
          </div>
        </section>
        <DnsObservePanel snap={snap} live={live} />
      </div>
    );
  }

  if (active === "portforward") return <>{portForwardSlot}</>;

  if (active === "ddns") {
    return (
      <>
        <ExposurePanel />
        <NotifyPanel />
      </>
    );
  }

  if (active === "sqm") {
    return (
      <>
        <SqmControl preview={snap.sqm.enabled ? "both" : "off"} />
        <UpnpAudit />
      </>
    );
  }

  if (active === "crontab") return <>{crontabSlot}</>;

  return (
    <div className="flex w-full max-w-[960px] flex-col gap-4 lg:gap-6">
      <section className="u5-m-card flex flex-col gap-4 p-4 lg:!rounded-none lg:!border-0 lg:!bg-transparent lg:p-0 lg:!shadow-none">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="u5-sec-title">{tr("外观与固件")}</span>
          {compact ? (
            <div className="w-full">
              <OutlineSeg
                ariaLabel={tr("外观主题")}
                value={themePref}
                onChange={onChangeThemePref}
                options={[
                  { id: "light", label: tr("浅色") },
                  { id: "dark", label: tr("深色") },
                  { id: "system", label: tr("自动") },
                ]}
              />
            </div>
          ) : (
            <CapsuleSeg
              value={themePref}
              onChange={onChangeThemePref}
              options={[
                { id: "light", label: tr("浅色") },
                { id: "dark", label: tr("深色") },
                { id: "system", label: tr("自动") },
              ]}
            />
          )}
        </div>

        <LanguageSetting compact={compact} />

        <div className="flex flex-wrap items-center justify-between gap-3 py-1 text-[length:var(--u5-fs-sm)]">
          <div>
            <div className="font-medium text-[var(--u5-ink)]">
              {PRODUCT}
              <span className="block [overflow-wrap:anywhere] sm:inline">
                <span className="hidden sm:inline"> / </span>
                {snap.router.osVersion}
              </span>
            </div>
            <div className="u5-mono mt-0.5 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              {fmtKernel(snap.router.kernelVersion)}
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[length:var(--u5-fs-sm)]">
              {ota?.status === "update_available" && ota.latestVersion ? (
                <>
                  <span className="font-medium text-[var(--u5-warn)]">
                    {tr("发现新版本 {0}", ota.latestVersion)}
                  </span>
                  <a
                    href={luciPageUrl("/cgi-bin/luci/admin/system/ota/index", snap.router.gatewayIp)}
                    target="_blank"
                    rel="noreferrer noopener"
                    className="inline-flex items-center gap-0.5 text-[var(--u5-ink)] underline decoration-[var(--u5-hairline)] underline-offset-2"
                  >
                    {tr("前往固件升级页")}
                    <ArrowUpRight size={12} />
                  </a>
                </>
              ) : ota?.status === "up_to_date" ? (
                <span className="text-[var(--u5-ink-2)]">{tr("已是最新固件")}</span>
              ) : ota?.status === "error" ? (
                <span className="text-[var(--u5-bad)]">{otaFailed}</span>
              ) : (
                <span className="text-[var(--u5-ink-3)]">{tr("尚未检查固件更新")}</span>
              )}
              {otaCheckedLabel && (
                <span className="text-[var(--u5-ink-3)]">{tr("上次检查 {0}", otaCheckedLabel)}</span>
              )}
            </div>
            <div className="mt-1 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              {tr("源自")}{" "}
              <a
                href="https://github.com/imetn/homelab-os"
                target="_blank"
                rel="noreferrer noopener"
                className="text-[var(--u5-ink)] underline decoration-[var(--u5-hairline)] underline-offset-2"
              >
                imetn/homelab-os
              </a>
            </div>
            <div className="mt-0.5 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              {tr("按这台机器改过：GK41 机箱与面板、TP-Link 易展 AP 的 Wi-Fi 采集")}
            </div>
          </div>
          <button
            type="button"
            disabled={checkingOta}
            onClick={() => void checkOta()}
            className="u5-btn u5-btn-secondary"
          >
            <RefreshCw size={13} className={checkingOta ? "animate-spin" : ""} />
            <span>{checkingOta ? tr("检查中…") : tr("检查更新")}</span>
          </button>
        </div>
      </section>

      {systemBackupSlot}

      {systemMaintenanceSlot}

      <section className="u5-m-card p-4 lg:!rounded-none lg:!border-0 lg:!border-t lg:!border-[var(--u5-hairline)] lg:!bg-transparent lg:px-0 lg:pb-0 lg:pt-5 lg:!shadow-none">
        <div className="mb-3 flex items-center justify-between">
          <span className="u5-sec-title">{tr("审计日志")}</span>
        </div>
        <AuditLogPanel
          devices={snap.clients.map((c) => ({
            name: c.alias || c.name,
            ip: c.ip,
            mac: c.mac,
          }))}
        />
      </section>
    </div>
  );
}
