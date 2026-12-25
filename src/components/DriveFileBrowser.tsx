import { tr } from "../i18n/index.ts";
import { memo } from "react";
import { keepPageFor } from "../engine/pageUpdate.ts";
import { uploadDriveFiles } from "../engine/liveAdapter";
import { DriveActionDialog, type DriveActionTarget } from "./DriveActionDialog";
import { IconCircleAlert as AlertCircle, IconCheck as Check, IconX as X } from "./v5/KubaiIcons";
import { useDriveBrowser } from "../features/drive/useDriveBrowser";
import { DriveRootCards } from "../features/drive/DriveShared";
import { DriveToolbar } from "../features/drive/DriveToolbar";
import { DriveEntryList } from "../features/drive/DriveEntryList";
import { DrivePreviewModal } from "../features/drive/DrivePreviewModal";
import {
  DriveBatchRenameModal,
  DriveContextMenu,
  DriveSelectionDock,
  DriveShortcutsModal,
} from "../features/drive/DriveActionModals";

export const DriveFileBrowser = memo(function DriveFileBrowser({
  initialRoot = "",
  hideRootCards = false,
  onRootRestored,
}: {
  initialRoot?: string;
  hideRootCards?: boolean;
  onRootRestored?: (root: string) => void;
}) {
  const b = useDriveBrowser(initialRoot, onRootRestored);

  const upload = async (files: File[]) => {
    if (!b.writable || !files.length || b.ui.action) return;
    if (files.length > 500) {
      b.setBanner({ tone: "err", text: tr("一次最多上传 500 个文件") });
      return;
    }
    const target: DriveActionTarget = { root: b.nav.activeRoot, path: b.nav.currentPath };
    if (!b.isCurrentTarget(target)) {
      b.setBanner({ tone: "err", text: tr("当前目录已切换，已取消上传") });
      return;
    }
    const names = files.map((f) => f.name);
    const actionId = b.setAction({ kind: "upload", names, progress: 0, root: target.root, path: target.path });
    const progress = (value: number) => b.updateUploadProgress(target, value, actionId);
    try {
      const result = await keepPageFor(uploadDriveFiles(target.root, target.path, files, progress));
      b.finishAction(
        result.ok
          ? tr("已上传 {0} 个文件", result.uploaded)
          : tr("已确认上传 {0} 个文件。{1}", result.uploaded, result.error),
        !result.ok,
        target,
        actionId,
      );
    } catch (err) {
      console.warn("Drive upload interrupted", err);
      b.finishAction(tr("上传中断，请检查目录"), true, target, actionId);
    }
  };

  return (
    <div className={`space-y-3 sm:space-y-4 ${b.sel.selectedNames.length > 0 ? "pb-20" : ""}`}>
      {!hideRootCards && (
        <DriveRootCards
          roots={b.nav.roots}
          rootsLoaded={b.nav.rootsLoaded}
          activeRoot={b.nav.activeRoot}
          onSelectRoot={(rootId) => b.navigateTo(rootId, "/", true)}
        />
      )}

      {b.ui.banner && (
        <div
          className={`flex items-center justify-between gap-2 rounded-[var(--u5-r-panel)] px-4 py-2.5 text-[length:var(--u5-fs-base)] font-medium ${
            b.ui.banner.tone === "ok"
              ? "bg-[var(--u5-ok-soft)] text-[var(--u5-ok)]"
              : "bg-[var(--u5-bad-soft)] text-[var(--u5-bad)]"
          }`}
        >
          <span className="flex items-center gap-2">
            {b.ui.banner.tone === "ok" ? <Check size={14} /> : <AlertCircle size={14} />}
            {b.ui.banner.text}
          </span>
          <button type="button" onClick={() => b.setBanner(null)} className="opacity-70 hover:opacity-100">
            <X size={14} />
          </button>
        </div>
      )}

      {b.ui.action && (
        <DriveActionDialog
          key={`${b.ui.action.actionId ?? ""}:${b.ui.action.kind}:${b.ui.action.root ?? b.nav.activeRoot}:${b.ui.action.path ?? b.nav.currentPath}`}
          action={b.ui.action}
          root={b.nav.activeRoot}
          label={b.getRootLabel(b.ui.action.root ?? b.nav.activeRoot)}
          path={b.nav.currentPath}
          hidden={b.nav.showHidden}
          writable={b.writable}
          verifyTarget={b.isCurrentTarget}
          onClose={() => b.setAction(null)}
          onDone={b.finishAction}
        />
      )}

      <input
        type="file"
        multiple
        hidden
        ref={b.uploadInput}
        onChange={(e) => {
          const files = Array.from(e.currentTarget.files ?? []);
          e.currentTarget.value = "";
          void upload(files);
        }}
      />

      <section
        className="ui-panel relative overflow-hidden"
        onContextMenu={(e) => b.openContextMenu(e, null)}
        onDragOver={(e) => {
          if (!e.dataTransfer.types.includes("Files")) return;
          e.preventDefault();
          e.dataTransfer.dropEffect = b.writable ? "copy" : "none";
          b.setDragging(b.writable);
        }}
        onDragLeave={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget as Node | null)) b.setDragging(false);
        }}
        onDrop={(e) => {
          e.preventDefault();
          b.setDragging(false);
          if (Array.from(e.dataTransfer.items).some((i) => i.webkitGetAsEntry?.()?.isDirectory)) {
            b.setBanner({ tone: "err", text: tr("请拖入文件，暂不支持上传整个文件夹") });
            return;
          }
          void upload(Array.from(e.dataTransfer.files));
        }}
      >
        {b.ui.dragging && (
          <div className="pointer-events-none absolute inset-0 z-10 flex items-start justify-center border-2 border-dashed border-[var(--u5-blue)] bg-[var(--u5-selected)]/90 p-10 text-[length:var(--u5-fs-base)] text-[var(--u5-blue)]">
            {tr("上传至 {0}", b.nav.currentPath)}
          </div>
        )}

        <DriveToolbar
          activeRoot={b.nav.activeRoot}
          activeRootObj={b.activeRootObj}
          currentPath={b.nav.currentPath}
          breadcrumbs={b.breadcrumbs}
          filteredCount={b.filteredEntries.length}
          hiddenCount={b.nav.hiddenCount}
          showHidden={b.nav.showHidden}
          loading={b.nav.loading}
          refreshing={b.nav.refreshing}
          error={b.nav.error}
          writable={b.writable}
          search={b.ui.search}
          sortBy={b.ui.sortBy}
          mobilePathOpen={b.ui.mobilePathOpen}
          shortcutsOpen={b.ui.shortcutsOpen}
          searchInputRef={b.searchInputRef}
          onGoParent={b.goParent}
          onNavigateTo={b.navigateTo}
          onSearchChange={(q) => {
            b.setSearch(q);
            b.setSelectedNames([]);
          }}
          onToggleSort={b.toggleSort}
          onToggleShowHidden={b.toggleShowHidden}
          onRefresh={() => void b.loadDir(b.nav.activeRoot, b.nav.currentPath, b.nav.showHidden, true)}
          onToggleMobilePath={b.setMobilePathOpen}
          onToggleShortcuts={() => b.setShortcutsOpen((v) => !v)}
          onNewFolder={() => b.setAction({ kind: "mkdir", names: [] })}
          onTriggerUpload={() => b.uploadInput.current?.click()}
          onOpenContextMenu={b.openContextMenu}
        />

        <DriveEntryList
          activeRoot={b.nav.activeRoot}
          loading={b.nav.loading}
          error={b.nav.error}
          search={b.ui.search}
          entries={b.filteredEntries}
          writable={b.writable}
          selectableCount={b.selectable.length}
          allVisibleSelected={b.allVisibleSelected}
          someVisibleSelected={b.someVisibleSelected}
          selectedSet={b.selectedSet}
          focusedName={b.sel.focusedName}
          sortBy={b.ui.sortBy}
          sortDir={b.ui.sortDir}
          rowRefs={b.rowRefs}
          onRetry={() => void b.loadDir(b.nav.activeRoot, b.nav.currentPath, b.nav.showHidden)}
          onToggleSort={b.toggleSort}
          onToggleSelectAll={b.toggleSelectAll}
          onToggleSelectName={b.toggleSelectName}
          onEntryClick={b.handleEntryClick}
          onOpenPreview={b.openPreview}
          onOpenContextMenu={b.openContextMenu}
        />
      </section>

      <DriveSelectionDock
        hideRootCards={hideRootCards}
        selectedNames={b.sel.selectedNames}
        writable={b.writable}
        selectableCount={b.selectable.length}
        allVisibleSelected={b.allVisibleSelected}
        singlePreviewableSelected={b.singlePreviewableSelected}
        downloadableCount={b.selectedDownloadableFiles.length}
        onToggleSelectAll={b.toggleSelectAll}
        onPreview={b.openPreview}
        onDownload={b.downloadSelectedFiles}
        onRename={() => b.openBatchRename()}
        onMove={() => b.setAction({ kind: "move", names: b.sel.selectedNames })}
        onCopyPaths={b.copySelectedPaths}
        onDelete={() => b.setAction({ kind: "delete", names: b.sel.selectedNames })}
        onClear={() => b.setSelectedNames([])}
      />

      <DriveShortcutsModal open={b.ui.shortcutsOpen} onClose={() => b.setShortcutsOpen(false)} />

      <DriveBatchRenameModal
        rename={b.rename}
        activeRoot={b.renameTargetRoot}
        activeRootObj={b.renameTargetRootObj}
        currentPath={b.renameTargetPath}
        targetCount={b.renameTargetEntries.length}
        renamePlan={b.renamePlan}
        changedCount={b.changedRenameItems.length}
        issueCount={b.renameIssueCount}
        singleRenameInputRef={b.singleRenameInputRef}
        onPatch={b.patchRename}
        onSubmit={() => void b.submitBatchRename()}
      />

      <DriveContextMenu
        contextMenu={b.sel.contextMenu}
        activeRoot={b.nav.activeRoot}
        activeRootObj={b.activeRootObj}
        breadcrumbs={b.breadcrumbs}
        writable={b.writable}
        selectableCount={b.selectable.length}
        allVisibleSelected={b.allVisibleSelected}
        showHidden={b.nav.showHidden}
        hiddenCount={b.nav.hiddenCount}
        selectedNames={b.sel.selectedNames}
        selectedSet={b.selectedSet}
        onClose={() => b.setContextMenu(null)}
        onOpenEntry={b.openEntry}
        onOpenPreview={b.openPreview}
        onOpenBatchRename={b.openBatchRename}
        onSetAction={b.setAction}
        onCopyFullPath={b.copyFullPath}
        onToggleSelectName={b.toggleSelectName}
        onToggleSelectAll={b.toggleSelectAll}
        onClearSelection={() => b.setSelectedNames([])}
        onTriggerUpload={() => b.uploadInput.current?.click()}
        onRefresh={() => void b.loadDir(b.nav.activeRoot, b.nav.currentPath, b.nav.showHidden)}
        onToggleShowHidden={b.toggleShowHidden}
      />

      <DrivePreviewModal
        activeRoot={b.nav.activeRoot}
        preview={b.preview}
        imageEntries={b.imageEntries}
        activeImageIdx={b.activeImageIdx}
        onOpenPreview={b.openPreview}
        onClose={b.closePreview}
      />
    </div>
  );
});
