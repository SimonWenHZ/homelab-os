import { tr } from "../../i18n/index.ts";
import type React from "react";
import {
  IconActivity as Activity,
  IconArrowUpRight as ArrowUpRight,
  IconClock as Clock,
  IconGlobe as Globe,
  IconLock as Lock,
  IconNetwork as Network,
  IconServer as Server,
  IconShield as Shield,
  IconSliders as Sliders,
} from "../../components/v5/KubaiIcons";

export type SettingKey =
  | "firewall"
  | "wan"
  | "lan"
  | "dns"
  | "portforward"
  | "ddns"
  | "sqm"
  | "crontab"
  | "system";

export interface SettingsNavItem {
  id: SettingKey;
  label: string;
  icon: React.ComponentType<{ size?: number }>;
}

export interface OtaStatus {
  currentVersion: string;
  status: "idle" | "up_to_date" | "update_available" | "error";
  latestVersion?: string;
  summary?: string;
  downloadUrl?: string;
  checkedAt?: number;
  error?: string;
}

export const SETTINGS_NAV: SettingsNavItem[] = [
  { id: "firewall", label: tr("安全与区域防火墙"), icon: Shield },
  { id: "wan", label: tr("外网宽带 WAN"), icon: Globe },
  { id: "lan", label: tr("局域网与 DHCP"), icon: Network },
  { id: "dns", label: tr("自定义 DNS"), icon: Sliders },
  { id: "portforward", label: tr("端口转发"), icon: ArrowUpRight },
  { id: "ddns", label: tr("对外暴露与通知"), icon: Lock },
  { id: "sqm", label: tr("SQM 流量整形"), icon: Activity },
  { id: "crontab", label: tr("定时任务"), icon: Clock },
  { id: "system", label: tr("系统与固件"), icon: Server },
];

export const MOBILE_SETTING_GROUPS: Array<{ label: string; ids: SettingKey[] }> = [
  { label: tr("网络与接入"), ids: ["wan", "lan", "dns"] },
  { label: tr("安全与转发"), ids: ["firewall", "portforward", "ddns", "sqm"] },
  { label: tr("运维与系统"), ids: ["crontab", "system"] },
];

export function fmtKernel(v?: string): string {
  const s = String(v ?? "").trim();
  if (!s) return "Linux";
  return /^linux\b/i.test(s) ? s : `Linux ${s}`;
}
