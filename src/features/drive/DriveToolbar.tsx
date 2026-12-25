import { tr } from "../../i18n/index.ts";
import type { MouseEvent as ReactMouseEvent, RefObject } from "react";
import type { LiveDriveFileEntry, LiveDriveFileRoot } from "../../engine/liveAdapter";
import type { DriveSortCol } from "./driveTypes";
import { CapsuleSeg } from "../../components/v5/UniFiPrimitives";
import {
  IconArrowLeft as ArrowLeft,
  IconArrowRight as ArrowRight,
  IconArrowUp as ArrowUp,
  IconChevronDown as ChevronDown,
  IconChevronLeft as ChevronLeft,
  IconChevronRight as ChevronRight,
  IconMore as Ellipsis,
  IconEye as Eye,
  IconEyeOff as EyeOff,
  IconFolder as Folder,
  IconFolderPlus as FolderPlus,
  IconHardDrive as HardDrive,
  IconKeyboard as Keyboard,
  IconRefresh as RefreshCw,
  IconSearch as Search,
  IconUpload as Upload,
  IconX as X,
} from "../../components/v5/KubaiIcons";

export interface DriveToolbarProps {
  activeRoot: string;
  activeRootObj: LiveDriveFileRoot | undefined;
  currentPath: string;
  breadcrumbs: Array<{ name: string; path: string }>;
  filteredCount: number;
  hiddenCount: number;
  showHidden: boolean;
  loading: boolean;
  refreshing: boolean;
  error: string | null;
  writable: boolean;
  search: string;
  sortBy: DriveSortCol;
  mobilePathOpen: boolean;
  shortcutsOpen: boolean;
  searchInputRef: RefObject<HTMLInputElement | null>;
  onGoParent: () => void;
  onNavigateTo: (root: string, path: string, push?: boolean) => void;
  onSearchChange: (q: string) => void;
  onToggleSort: (col: DriveSortCol) => void;
  onToggleShowHidden: () => void;
  onRefresh: () => void;
  onToggleMobilePath: (open: boolean) => void;
  onToggleShortcuts: () => void;
  onNewFolder: () => void;
  onTriggerUpload: () => void;
  onOpenContextMenu: (e: ReactMouseEvent, entry: LiveDriveFileEntry | null) => void;
}

function DriveMobileToolbar(p: DriveToolbarProps) {
  return (
    <div className="flex flex-col gap-2 md:hidden">
      <div className="flex min-w-0 items-center gap-1 text-[length:var(--u5-fs-base)]">
        {p.currentPath !== "/" && (
          <button
            type="button"
            className="-ml-2 inline-flex h-9 w-9 shrink-0 items-center justify-center text-[var(--u5-blue)]"
            aria-label={tr("返回上级目录")}
            onClick={p.onGoParent}
          >
            <ChevronLeft size={18} />
          </button>
        )}
        <div className="relative flex min-w-0 flex-1 items-center gap-1.5">
          <button
            type="button"
            disabled={p.breadcrumbs.length === 0}
            onClick={() => p.onToggleMobilePath(!p.mobilePathOpen)}
            className="inline-flex min-w-0 items-center gap-1 truncate font-semibold text-[var(--u5-ink)] disabled:cursor-default"
          >
            <span className="truncate">
              {p.breadcrumbs.at(-1)?.name ?? p.activeRootObj?.label ?? p.activeRoot}
            </span>
            {p.breadcrumbs.length > 0 && (
              <ChevronDown
                size={13}
                className={`shrink-0 text-[var(--u5-ink-3)] transition-transform ${p.mobilePathOpen ? "rotate-180" : ""}`}
              />
            )}
          </button>
          <span className="shrink-0 u5-mono text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("{0} 项", p.filteredCount)}</span>
          {p.showHidden && <Eye size={13} aria-label={tr("已显示隐藏文件")} className="shrink-0 text-[var(--u5-blue)]" />}
          {p.mobilePathOpen && p.breadcrumbs.length > 0 && (
            <div
              role="dialog"
              aria-modal="true"
              aria-label={tr("跳转到上级路径")}
              onClick={() => p.onToggleMobilePath(false)}
              className="u5-modal-backdrop !items-end !px-3 !pb-[calc(76px+env(safe-area-inset-bottom))]"
            >
              <div
                onClick={(e) => e.stopPropagation()}
                className="w-full rounded-[var(--u5-r-modal)] border border-[var(--u5-border)] bg-[var(--u5-surface)] p-1.5 shadow-[var(--u5-shadow-modal)]"
              >
                <div className="px-2.5 py-1.5 text-[length:var(--u5-fs-xs)] font-medium text-[var(--u5-ink-3)]">{tr("跳转到上级路径")}</div>
                <button
                  type="button"
                  onClick={() => {
                    p.onToggleMobilePath(false);
                    p.onNavigateTo(p.activeRoot, "/", true);
                  }}
                  className="flex min-h-10 w-full items-center gap-2 rounded-[var(--u5-r-panel)] px-2.5 py-2 text-left text-[length:var(--u5-fs-base)] text-[var(--u5-ink)] hover:bg-[var(--u5-hover)]"
                >
                  <HardDrive size={14} className="shrink-0 text-[var(--u5-ink-3)]" />
                  <span className="truncate">{p.activeRootObj?.label ?? p.activeRoot}</span>
                </button>
                {p.breadcrumbs.map((c, idx) => (
                  <button
                    key={c.path}
                    type="button"
                    onClick={() => {
                      p.onToggleMobilePath(false);
                      p.onNavigateTo(p.activeRoot, c.path, true);
                    }}
                    className={`flex min-h-10 w-full items-center gap-2 rounded-[var(--u5-r-panel)] px-2.5 py-2 text-left text-[length:var(--u5-fs-base)] ${
                      idx === p.breadcrumbs.length - 1
                        ? "bg-[var(--u5-selected)] text-[var(--u5-blue)]"
                        : "text-[var(--u5-ink)] hover:bg-[var(--u5-hover)]"
                    }`}
                  >
                    <Folder size={14} className="shrink-0 opacity-70" />
                    <span className="truncate">{c.name}</span>
                  </button>
                ))}
              </div>
            </div>
          )}
        </div>
        {p.writable ? (
          <button
            type="button"
            onClick={p.onTriggerUpload}
            className="u5-btn u5-btn-primary shrink-0"
          >
            <Upload size={13.5} variant="fill" />{" "}{tr("上传")}
          </button>
        ) : (
          !p.loading && !p.error && <span className="text-[length:var(--u5-fs-xs)] text-[var(--u5-ink-3)]">{tr("只读")}</span>
        )}
        <button
          type="button"
          aria-label={tr("目录操作")}
          aria-haspopup="menu"
          onClick={(e) => p.onOpenContextMenu(e, null)}
          className="-mr-1 inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-[var(--u5-r-sm)] text-[var(--u5-ink-2)] hover:bg-[var(--u5-subtle)]"
        >
          <Ellipsis size={18} />
        </button>
      </div>

      <div className="flex items-center gap-2">
        <div className="u5-search min-w-0 flex-1">
          <Search size={13} className="shrink-0 text-[var(--u5-ink-3)]" />
          <input
            type="text"
            value={p.search}
            onChange={(e) => p.onSearchChange(e.target.value)}
            aria-label={tr("筛选文件名")}
            placeholder={tr("搜索文件")}
          />
          {p.search && (
            <button
              type="button"
              aria-label={tr("清空搜索")}
              onClick={() => p.onSearchChange("")}
              className="shrink-0 text-[var(--u5-ink-3)]"
            >
              <X size={13} />
            </button>
          )}
        </div>
        <CapsuleSeg<DriveSortCol>
          className="shrink-0 [&>button]:!px-2"
          ariaLabel={tr("排序方式")}
          value={p.sortBy}
          onChange={p.onToggleSort}
          options={[
            { id: "name", label: tr("名称") },
            { id: "size", label: tr("大小") },
            { id: "time", label: tr("时间") },
          ]}
        />
      </div>
    </div>
  );
}

function DriveDesktopToolbar(p: DriveToolbarProps) {
  return (
    <div className="hidden items-center justify-between gap-3 md:flex">
      <div className="flex min-w-0 flex-1 items-center gap-2.5">
        <div className="inline-flex h-[var(--u5-ctrl-h)] shrink-0 items-center overflow-hidden rounded-[var(--u5-r-ctrl)] border border-[var(--u5-border)] bg-[var(--u5-surface)] divide-x divide-[var(--u5-border)]">
          <button
            type="button"
            onClick={() => window.history.back()}
            className="inline-flex h-full w-7 items-center justify-center text-[var(--u5-ink-2)] transition hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
            title={tr("后退 (鼠标侧键 / ⌘[ / Alt+←)")}
            aria-label={tr("后退")}
          >
            <ArrowLeft size={13.5} />
          </button>
          <button
            type="button"
            onClick={() => window.history.forward()}
            className="inline-flex h-full w-7 items-center justify-center text-[var(--u5-ink-2)] transition hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
            title={tr("前进 (鼠标侧键 / ⌘] / Alt+→)")}
            aria-label={tr("前进")}
          >
            <ArrowRight size={13.5} />
          </button>
          <button
            type="button"
            onClick={p.onGoParent}
            disabled={p.currentPath === "/"}
            className="inline-flex h-full w-7 items-center justify-center text-[var(--u5-ink-2)] transition hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)] disabled:opacity-30"
            title={tr("返回上级目录 (Backspace / ⌘↑)")}
            aria-label={tr("返回上级目录")}
          >
            <ArrowUp size={13.5} />
          </button>
        </div>

        <nav aria-label={tr("目录路径")} className="flex min-w-0 items-center gap-1 overflow-hidden text-[length:var(--u5-fs-base)]">
          <button
            type="button"
            onClick={() => p.onNavigateTo(p.activeRoot, "/", true)}
            className={`shrink-0 rounded-[var(--u5-r-xs)] px-2 py-1 font-medium whitespace-nowrap transition ${
              p.currentPath === "/"
                ? "bg-[var(--u5-selected)] text-[var(--u5-blue)]"
                : "text-[var(--u5-ink-2)] hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
            }`}
          >
            {p.activeRootObj?.label || (p.activeRoot === "sata" ? tr("数据盘") : tr("应用盘"))}
          </button>
          {p.breadcrumbs.map((crumb, idx) => (
            <div key={crumb.path} className="flex min-w-0 items-center gap-1">
              <ChevronRight size={13} className="shrink-0 text-[var(--u5-ink-3)]" />
              <button
                type="button"
                onClick={() => p.onNavigateTo(p.activeRoot, crumb.path, true)}
                title={crumb.name}
                className={`max-w-[160px] truncate rounded-[var(--u5-r-xs)] px-2 py-1 font-medium transition ${
                  idx === p.breadcrumbs.length - 1
                    ? "bg-[var(--u5-selected)] text-[var(--u5-blue)]"
                    : "text-[var(--u5-ink-2)] hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
                }`}
              >
                {crumb.name}
              </button>
            </div>
          ))}
          <span className="ml-1 shrink-0 u5-mono text-[length:var(--u5-fs-sm)] text-[var(--u5-ink-3)]">{tr("{0} 项", p.filteredCount)}</span>
        </nav>
      </div>

      <div className="flex shrink-0 items-center gap-2">
        <div className="u5-search w-[176px] xl:w-[216px]">
          <Search size={15} className="shrink-0 text-[var(--u5-ink-3)]" />
          <input
            ref={p.searchInputRef}
            type="text"
            value={p.search}
            onChange={(e) => p.onSearchChange(e.target.value)}
            aria-label={tr("筛选文件名")}
            placeholder={tr("搜索文件…")}
          />
          {p.search && (
            <button
              type="button"
              aria-label={tr("清空搜索")}
              onClick={() => p.onSearchChange("")}
              className="shrink-0 text-[var(--u5-ink-3)] hover:text-[var(--u5-ink)]"
            >
              <X size={13} />
            </button>
          )}
        </div>

        <div className="inline-flex h-[var(--u5-ctrl-h)] shrink-0 items-center overflow-hidden rounded-[var(--u5-r-ctrl)] border border-[var(--u5-border)] bg-[var(--u5-surface)] divide-x divide-[var(--u5-border)]">
          <button
            type="button"
            onClick={p.onToggleShowHidden}
            className={`inline-flex h-full items-center gap-1 px-2 text-[length:var(--u5-fs-sm)] font-medium whitespace-nowrap transition ${
              p.showHidden
                ? "bg-[var(--u5-selected)] text-[var(--u5-blue)]"
                : "text-[var(--u5-ink-2)] hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
            }`}
            title={p.showHidden ? tr("已显示隐藏项，点击隐藏") : tr("显示隐藏项 ({0})", p.hiddenCount)}
            aria-label={tr("切换隐藏文件显示")}
          >
            {p.showHidden ? <Eye size={13.5} /> : <EyeOff size={13.5} />}
            {p.hiddenCount > 0 && <span className="u5-mono text-[length:var(--u5-fs-xs)]">{p.hiddenCount}</span>}
          </button>
          <button
            type="button"
            onClick={p.onRefresh}
            className="inline-flex h-full w-8 items-center justify-center text-[var(--u5-ink-2)] transition hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
            title={tr("刷新目录 (R)")}
            aria-label={tr("刷新目录")}
          >
            <RefreshCw size={13} className={p.loading || p.refreshing ? "animate-spin" : ""} />
          </button>
          <button
            type="button"
            onClick={p.onToggleShortcuts}
            className={`inline-flex h-full w-8 items-center justify-center transition ${
              p.shortcutsOpen
                ? "bg-[var(--u5-selected)] text-[var(--u5-blue)]"
                : "text-[var(--u5-ink-2)] hover:bg-[var(--u5-hover)] hover:text-[var(--u5-ink)]"
            }`}
            title={tr("快捷键说明 (?)")}
            aria-label={tr("快捷键说明")}
          >
            <Keyboard size={13.5} />
          </button>
        </div>

        {p.writable ? (
          <>
            <button
              type="button"
              onClick={p.onNewFolder}
              title={tr("新建文件夹 (⌘⇧N)")}
              className="u5-btn u5-btn-secondary shrink-0"
            >
              <FolderPlus size={13.5} className="text-[var(--u5-ink-2)]" />
              <span>{tr("新建文件夹")}</span>
            </button>
            <button
              type="button"
              onClick={p.onTriggerUpload}
              className="u5-btn u5-btn-primary shrink-0"
            >
              <Upload size={13.5} variant="fill" />
              <span>{tr("上传")}</span>
            </button>
          </>
        ) : (
          !p.loading &&
          !p.error && (
            <span className="u5-badge bg-[var(--u5-subtle)] text-[var(--u5-ink-3)]">
              {tr("只读目录")}
            </span>
          )
        )}
      </div>
    </div>
  );
}

export function DriveToolbar(props: DriveToolbarProps) {
  return (
    <div className="px-3 py-2.5 ui-hairline-b sm:px-4">
      <DriveMobileToolbar {...props} />
      <DriveDesktopToolbar {...props} />
    </div>
  );
}
