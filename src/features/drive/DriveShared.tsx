import { tr } from "../../i18n/index.ts";
import type { MouseEvent as ReactMouseEvent } from "react";
import type { LiveDriveFileEntry, LiveDriveFileRoot } from "../../engine/liveAdapter";
import { fmtGb } from "../../lib/format";
import {
  IconArchive as Archive,
  IconCheck as Check,
  IconFile as File,
  IconFileCode as FileCode2,
  IconFileText as FileText,
  IconFilm as Film,
  IconFolder as Folder,
  IconHardDrive as HardDrive,
  IconImage as ImageIcon,
  IconMinus as Minus,
  IconMusic as Music,
} from "../../components/v5/KubaiIcons";

export function DriveCheckbox({
  checked,
  indeterminate = false,
  disabled = false,
  ariaLabel,
  title,
  onClick,
}: {
  checked: boolean;
  indeterminate?: boolean;
  disabled?: boolean;
  ariaLabel: string;
  title?: string;
  onClick: (e: ReactMouseEvent<HTMLButtonElement>) => void;
}) {
  const active = checked || indeterminate;
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={indeterminate ? "mixed" : checked}
      aria-label={ariaLabel}
      title={title}
      disabled={disabled}
      onClick={onClick}
      className={`inline-flex h-[16px] w-[16px] shrink-0 items-center justify-center rounded-[var(--u5-r-xs)] border transition ${
        active
          ? "border-[var(--u5-blue)] bg-[var(--u5-blue)] text-white"
          : "border-[var(--u5-border)] bg-[var(--u5-surface)] text-transparent hover:border-[var(--u5-blue)]/70"
      } ${disabled ? "cursor-not-allowed opacity-35" : "cursor-pointer"}`}
    >
      {indeterminate ? (
        <Minus size={11} strokeWidth={3} />
      ) : (
        <Check size={11} strokeWidth={3} />
      )}
    </button>
  );
}

export function renderEntryIcon(entry: LiveDriveFileEntry) {
  if (entry.isDir) {
    return <Folder size={17} className="shrink-0 text-[var(--u5-blue)]" />;
  }
  if (entry.previewable === "image") {
    return <ImageIcon size={16} className="shrink-0 text-[var(--u5-ok)]" />;
  }
  if (entry.previewable === "video" || entry.ext === "mkv" || entry.ext === "avi" || entry.ext === "ts") {
    return <Film size={16} className="shrink-0 text-[var(--u5-blue)]" />;
  }
  if (entry.previewable === "audio") {
    return <Music size={16} className="shrink-0 text-[var(--u5-warn)]" />;
  }
  if (["zip", "tar", "gz", "7z", "rar", "xz", "dmg", "iso"].includes(entry.ext)) {
    return <Archive size={16} className="shrink-0 text-[var(--u5-warn)]" />;
  }
  if (["json", "yaml", "yml", "sh", "conf", "toml", "ini", "js", "ts"].includes(entry.ext)) {
    return <FileCode2 size={16} className="shrink-0 text-[var(--u5-blue)]" />;
  }
  if (
    entry.previewable === "text" ||
    entry.previewable === "pdf" ||
    ["doc", "docx", "xls", "xlsx", "ppt", "pptx"].includes(entry.ext)
  ) {
    return <FileText size={16} className="shrink-0 text-[var(--u5-ink-2)]" />;
  }
  return <File size={16} className="shrink-0 text-[var(--u5-ink-3)]" />;
}

export function DriveRootCards({
  roots,
  rootsLoaded,
  activeRoot,
  onSelectRoot,
}: {
  roots: LiveDriveFileRoot[];
  rootsLoaded: boolean;
  activeRoot: string;
  onSelectRoot: (rootId: string) => void;
}) {
  if (roots.length === 0) {
    return (
      <div className="ui-panel flex items-center gap-2 px-4 py-3 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
        <HardDrive size={15} className="shrink-0" />
        <span>{rootsLoaded ? tr("未检测到可浏览的存储卷，请确认硬盘已挂载") : tr("正在读取挂载卷列表…")}</span>
      </div>
    );
  }
  return (
    <div className="grid grid-cols-2 gap-2 sm:gap-3">
      {roots.map((root) => {
        const selected = root.id === activeRoot;
        const pct = root.totalGb > 0 ? Math.min(100, (root.usedGb / root.totalGb) * 100) : 0;
        return (
          <button
            key={root.id}
            type="button"
            onClick={() => {
              if (activeRoot !== root.id) onSelectRoot(root.id);
            }}
            aria-pressed={selected}
            className={`ui-panel flex min-w-0 flex-col gap-1.5 p-2.5 text-left transition sm:gap-2 sm:p-3.5 ${
              selected
                ? "!border-[var(--u5-blue)] bg-[var(--u5-selected)]/45"
                : "hover:bg-[var(--u5-hover)]"
            }`}
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-2">
                <HardDrive size={16} className={selected ? "text-[var(--u5-blue)]" : "text-[var(--u5-ink-3)]"} />
                <span className="truncate text-[length:var(--u5-fs-base)] font-semibold text-[var(--u5-ink)]">
                  <span className="sm:hidden">{root.id.toLowerCase().includes("nvme") ? "NVMe" : root.id.toUpperCase()}</span>
                  <span className="hidden sm:inline">{root.label}</span>
                </span>
              </div>
              <span className="shrink-0 text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)] max-[370px]:hidden sm:rounded-full sm:bg-[var(--u5-subtle)] sm:px-2 sm:py-0.5">
                {root.filesystem.toUpperCase()}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2 text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">
              <span className="hidden truncate font-code sm:block">{root.mountPoint}</span>
              {root.totalGb > 0 && (
                <span className="shrink-0 u5-mono text-[var(--u5-ink-2)]">
                  <span className="sm:hidden">{tr("可用 {0}", fmtGb(root.freeGb))}</span>
                  <span className="hidden sm:inline">{tr("已用 {0} / {1}", fmtGb(root.usedGb), fmtGb(root.totalGb))}</span>
                </span>
              )}
            </div>
            {root.totalGb > 0 && (
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-[var(--u5-subtle)]">
                <div className="h-full rounded-full bg-[var(--u5-blue)]" style={{ width: `${pct}%` }} />
              </div>
            )}
          </button>
        );
      })}
    </div>
  );
}
