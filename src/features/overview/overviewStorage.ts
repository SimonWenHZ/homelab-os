import { tr } from "../../i18n/index.ts";
import type { StorageDrive } from "../../types/network";
import { isSystemOverlayDrive } from "../drive/DriveOverviewSection";

/**
 * Bus name as it reads on the overview row. The bay shape written by the operator
 * wins over the kernel bus, because "M.2 2280 SATA" is how the slot is actually wired.
 */
export function storageBusLabel(d: StorageDrive): string {
  const hay = `${d.formFactor ?? ""} ${d.interface ?? ""}`.toLowerCase();
  if (hay.includes("nvme")) return "NVMe";
  if (hay.includes("sata")) return "SATA";
  if (hay.includes("usb")) return "USB";
  return (d.formFactor || d.interface || "").trim();
}

/** Sleeping is more useful to read than a temperature measured before the platters stopped. */
export function storageTempText(d: StorageDrive): string {
  if (d.state === "standby") return tr("休眠");
  return typeof d.tempC === "number" && d.tempC > 0 ? `${Math.round(d.tempC)}°C` : "—";
}

/**
 * Volumes a person thinks of as "the disk": the system overlay lives on the same
 * physical device as the data volume, so counting both would invent a second drive.
 */
export function dataDrives(storage: StorageDrive[]): StorageDrive[] {
  const filtered = storage.filter((d) => !isSystemOverlayDrive(d));
  return filtered.length > 0 ? filtered : storage;
}

/**
 * Overview summary for every drive the machine really has. Never assume an NVMe
 * and a SATA bay both exist: one disk must read as one disk.
 */
export function storageSummary(drives: StorageDrive[]): string {
  if (drives.length === 0) return "-";
  const parts = drives.map((d) => `${storageBusLabel(d)} ${storageTempText(d)}`.trim()).filter((s) => s !== "");
  return parts.length > 0 ? parts.join("  ") : "-";
}
