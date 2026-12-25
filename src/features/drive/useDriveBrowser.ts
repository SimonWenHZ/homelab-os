import { tr } from "../../i18n/index.ts";
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type Dispatch,
  type MouseEvent as ReactMouseEvent,
  type MutableRefObject,
  type SetStateAction,
} from "react";
import { useDeferPageUpdate } from "../../engine/pageUpdate.ts";
import { httpRaw } from "../../lib/http";
import type { DriveAction, DriveActionTarget } from "../../components/DriveActionDialog";
import {
  batchRenameDriveFiles,
  fetchDriveFileList,
  fetchDriveFileRoots,
  getDriveFileRawUrl,
  type LiveDriveFileEntry,
  type LiveDriveFileRoot,
} from "../../engine/liveAdapter";
import {
  computeRenamePlan,
  INITIAL_PREVIEW_STATE,
  INITIAL_RENAME_STATE,
  readHistoryDriveState,
  splitNameAndExt,
  type ContextMenuState,
  type DriveBanner,
  type DriveHistoryState,
  type DriveNavState,
  type DrivePreviewState,
  type DriveRenameState,
  type DriveSelectionState,
  type DriveSortCol,
  type DriveUiState,
} from "./driveTypes";
import { useDriveKeyboard } from "./useDriveKeyboard";

function useDriveHistorySync(params: {
  activeRootRef: MutableRefObject<string>;
  currentPathRef: MutableRefObject<string>;
  reqSeqRef: MutableRefObject<number>;
  listAbortRef: MutableRefObject<AbortController | null>;
  previewEntryRef: MutableRefObject<LiveDriveFileEntry | null>;
  previewPushedRef: MutableRefObject<boolean>;
  anchorNameRef: MutableRefObject<string | null>;
  rowRefs: MutableRefObject<Record<string, HTMLElement | null>>;
  cancelPendingRenameRef: MutableRefObject<() => void>;
  rootsRef: MutableRefObject<LiveDriveFileRoot[]>;
  setNav: Dispatch<SetStateAction<DriveNavState>>;
  setUi: Dispatch<SetStateAction<DriveUiState>>;
  setSel: Dispatch<SetStateAction<DriveSelectionState>>;
  setPreview: Dispatch<SetStateAction<DrivePreviewState>>;
  onRootRestored?: (root: string) => void;
}) {
  const {
    activeRootRef, currentPathRef, reqSeqRef, listAbortRef, previewEntryRef, previewPushedRef,
    anchorNameRef, rowRefs, cancelPendingRenameRef, rootsRef, setNav, setUi, setSel, setPreview, onRootRestored,
  } = params;

  // The page keeps its own drive selector: tell it which drive the history entry is on.
  useEffect(() => {
    onRootRestored?.(activeRootRef.current);
  }, [activeRootRef, onRootRestored]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const cur = window.history.state || {};
    if (!cur.hlDrive) {
      window.history.replaceState(
        { ...cur, hlDriveTab: "files", hlDrive: { root: activeRootRef.current, path: currentPathRef.current } },
        "",
      );
    }
    const onPopState = (e: PopStateEvent) => {
      const st = e.state?.hlDrive as DriveHistoryState | undefined;
      setSel((s) => ({ ...s, contextMenu: null }));
      setUi((u) => ({
        ...u,
        shortcutsOpen: false,
        action: u.action?.kind === "upload" ? u.action : null,
      }));
      cancelPendingRenameRef.current();
      if (!st) return;
      if (!st.preview && previewEntryRef.current) {
        previewPushedRef.current = false;
        setPreview(INITIAL_PREVIEW_STATE);
      }
      const known = rootsRef.current;
      const wanted = st.root || activeRootRef.current;
      const nextRoot = known.length > 0 && !known.some((r) => r.id === wanted) ? known[0].id : wanted;
      const nextPath = st.path || "/";
      if (nextRoot !== activeRootRef.current || nextPath !== currentPathRef.current) {
        reqSeqRef.current += 1;
        listAbortRef.current?.abort();
        activeRootRef.current = nextRoot;
        currentPathRef.current = nextPath;
        rowRefs.current = {};
        setNav((n) => ({ ...n, activeRoot: nextRoot, currentPath: nextPath, readOnly: true }));
        onRootRestored?.(nextRoot);
        setUi((u) => ({
          ...u,
          search: "",
          action: u.action?.kind === "upload" ? u.action : null,
        }));
        setSel({ selectedNames: [], focusedName: null, contextMenu: null });
        anchorNameRef.current = null;
      }
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, [
    activeRootRef,
    currentPathRef,
    reqSeqRef,
    listAbortRef,
    previewEntryRef,
    previewPushedRef,
    anchorNameRef,
    rowRefs,
    cancelPendingRenameRef,
    rootsRef,
    setNav,
    setUi,
    setSel,
    setPreview,
    onRootRestored,
  ]);
}

function useDriveTextPreview(
  entry: LiveDriveFileEntry | null,
  activeRoot: string,
  setPreview: Dispatch<SetStateAction<DrivePreviewState>>,
) {
  useEffect(() => {
    if (!entry || entry.previewable !== "text") {
      setPreview((p) => ({ ...p, textContent: null, textLoading: false, textTruncated: false, textError: null }));
      return;
    }
    const ctl = new AbortController();
    setPreview((p) => ({
      ...p,
      textLoading: true,
      textContent: null,
      textError: null,
      textTruncated: entry.size > 256 * 1024,
    }));
    const url = getDriveFileRawUrl(activeRoot, entry.path, false);
    httpRaw(url, { headers: { Range: "bytes=0-262143" }, signal: ctl.signal })
      .then(async (res) => {
        if (!res.ok && res.status !== 206) throw new Error(`HTTP ${res.status}`);
        const txt = await res.text();
        if (!ctl.signal.aborted) setPreview((p) => ({ ...p, textContent: txt }));
      })
      .catch((e) => {
        if (!ctl.signal.aborted) {
          setPreview((p) => ({ ...p, textError: e instanceof Error ? e.message : tr("读取文件内容失败") }));
        }
      })
      .finally(() => {
        if (!ctl.signal.aborted) setPreview((p) => ({ ...p, textLoading: false }));
      });
    return () => ctl.abort();
  }, [entry, activeRoot, setPreview]);
}

interface FrozenRenameTarget {
  root: string;
  path: string;
  entries: LiveDriveFileEntry[];
  allEntries: LiveDriveFileEntry[];
}

function useDriveRenameController(params: {
  activeRoot: string;
  currentPath: string;
  activeRootRef: MutableRefObject<string>;
  currentPathRef: MutableRefObject<string>;
  showHiddenRef: MutableRefObject<boolean>;
  roots: LiveDriveFileRoot[];
  entries: LiveDriveFileEntry[];
  filteredEntries: LiveDriveFileEntry[];
  selectedNames: string[];
  selectedSet: Set<string>;
  selectable: LiveDriveFileEntry[];
  writable: boolean;
  caseInsensitiveFS: boolean;
  setSelectedNames: (v: string[] | ((prev: string[]) => string[])) => void;
  setContextMenu: (menu: ContextMenuState | null) => void;
  setBanner: (banner: DriveBanner | null) => void;
  loadDir: (rootId: string, path: string, hidden: boolean, silent?: boolean) => Promise<void>;
}) {
  const {
    activeRoot, currentPath, activeRootRef, currentPathRef, showHiddenRef, roots,
    entries, filteredEntries, selectedNames, selectedSet, selectable, writable,
    caseInsensitiveFS, setSelectedNames, setContextMenu, setBanner, loadDir,
  } = params;
  const [rename, setRename] = useState<DriveRenameState>(INITIAL_RENAME_STATE);
  const [frozenTarget, setFrozenTarget] = useState<FrozenRenameTarget | null>(null);
  const renameRef = useRef(rename);
  renameRef.current = rename;
  const singleRenameInputRef = useRef<HTMLInputElement>(null);

  const patchRename = useCallback((patch: Partial<DriveRenameState>) => {
    setRename((r) => ({ ...r, ...patch }));
    if (patch.open === false) setFrozenTarget(null);
  }, []);

  const cancelPendingRename = useCallback(() => {
    if (renameRef.current.renaming) return;
    setFrozenTarget(null);
    setRename((r) => (r.open ? { ...r, open: false, manualOverrides: {}, error: null } : r));
  }, []);

  const openBatchRename = useCallback(
    (onlyEntry?: LiveDriveFileEntry) => {
      setContextMenu(null);
      let targets: LiveDriveFileEntry[];
      if (onlyEntry) {
        if (onlyEntry.protected || !writable) return;
        targets = [onlyEntry];
        setSelectedNames([onlyEntry.name]);
      } else if (selectedNames.length === 0) {
        if (!writable || selectable.length === 0) return;
        targets = [...selectable];
        setSelectedNames(selectable.map((e) => e.name));
      } else {
        if (!writable) return;
        targets = filteredEntries.filter((e) => selectedSet.has(e.name) && !e.protected);
        if (targets.length === 0) return;
      }
      setFrozenTarget({
        root: activeRootRef.current,
        path: currentPathRef.current,
        entries: targets,
        allEntries: [...entries],
      });
      setRename((r) => ({ ...r, manualOverrides: {}, error: null, open: true }));
    },
    [
      selectedNames.length,
      selectedSet,
      filteredEntries,
      entries,
      selectable,
      writable,
      activeRootRef,
      currentPathRef,
      setContextMenu,
      setSelectedNames,
    ],
  );

  const renameTargetEntries = useMemo(
    () => frozenTarget?.entries ?? filteredEntries.filter((e) => selectedSet.has(e.name)),
    [frozenTarget, filteredEntries, selectedSet],
  );
  const renameAllEntries = frozenTarget?.allEntries ?? entries;
  const renameTargetRoot = frozenTarget?.root ?? activeRoot;
  const renameTargetPath = frozenTarget?.path ?? currentPath;
  const renameTargetRootObj = useMemo(
    () => roots.find((r) => r.id === renameTargetRoot),
    [roots, renameTargetRoot],
  );
  const renameCaseInsensitive = frozenTarget
    ? (renameTargetRootObj?.filesystem || (renameTargetRoot === "sata" ? "exfat" : "ext4")) === "exfat"
    : caseInsensitiveFS;
  const renamePlan = useMemo(
    () => computeRenamePlan(renameTargetEntries, rename, renameAllEntries, renameCaseInsensitive),
    [renameTargetEntries, rename, renameAllEntries, renameCaseInsensitive],
  );
  const changedRenameItems = useMemo(() => renamePlan.filter((r) => r.changed), [renamePlan]);
  const renameIssueCount = useMemo(() => renamePlan.filter((r) => r.issue !== null).length, [renamePlan]);

  const submitBatchRename = useCallback(async () => {
    if (changedRenameItems.length === 0 || renameIssueCount > 0 || rename.renaming) return;
    const targetRoot = frozenTarget?.root ?? activeRootRef.current;
    const targetPath = frozenTarget?.path ?? currentPathRef.current;
    if (!frozenTarget || activeRootRef.current !== targetRoot || currentPathRef.current !== targetPath) {
      setFrozenTarget(null);
      setRename((r) => ({ ...r, renaming: false, open: false, manualOverrides: {}, error: null }));
      setBanner({ tone: "err", text: tr("当前目录已切换，已取消重命名操作以防误操作") });
      return;
    }
    const items = changedRenameItems.map((r) => ({ from: r.from, to: r.to }));
    setRename((r) => ({ ...r, renaming: true, error: null }));
    const res = await batchRenameDriveFiles(targetRoot, targetPath, items);
    const stillSameDir = activeRootRef.current === targetRoot && currentPathRef.current === targetPath;
    if (!res.ok) {
      if (stillSameDir) {
        setRename((r) => ({ ...r, renaming: false, error: res.error || tr("批量重命名失败") }));
      } else {
        setFrozenTarget(null);
        setRename((r) => ({ ...r, renaming: false, open: false, manualOverrides: {}, error: null }));
        setBanner({ tone: "err", text: res.error || tr("批量重命名失败") });
      }
      return;
    }
    setFrozenTarget(null);
    setRename((r) => ({ ...r, renaming: false, open: false, manualOverrides: {}, error: null }));
    setBanner({ tone: "ok", text: tr("已完成 {0} 项重命名", res.renamed) });
    if (stillSameDir) {
      setSelectedNames([]);
      void loadDir(targetRoot, targetPath, showHiddenRef.current, true);
    }
  }, [
    changedRenameItems,
    renameIssueCount,
    rename.renaming,
    frozenTarget,
    activeRootRef,
    currentPathRef,
    showHiddenRef,
    loadDir,
    setSelectedNames,
    setBanner,
  ]);

  const singleRenameTarget = renamePlan.length === 1 ? renamePlan[0] : null;
  useEffect(() => {
    if (!rename.open || !singleRenameTarget) return;
    const id = window.requestAnimationFrame(() => {
      const el = singleRenameInputRef.current;
      if (!el) return;
      el.focus();
      const { base } = splitNameAndExt(singleRenameTarget.from, singleRenameTarget.entry.isDir);
      el.setSelectionRange(0, base.length);
    });
    return () => window.cancelAnimationFrame(id);
  }, [rename.open, singleRenameTarget]);

  return {
    rename,
    singleRenameInputRef,
    patchRename,
    cancelPendingRename,
    openBatchRename,
    submitBatchRename,
    renameTargetRoot,
    renameTargetRootObj,
    renameTargetPath,
    renameTargetEntries,
    renamePlan,
    changedRenameItems,
    renameIssueCount,
  };
}

function useDriveBulkHelpers(params: {
  activeRoot: string;
  activeRootObj: LiveDriveFileRoot | undefined;
  filteredEntries: LiveDriveFileEntry[];
  selectedSet: Set<string>;
  setContextMenu: (menu: ContextMenuState | null) => void;
  setBanner: (banner: DriveBanner | null) => void;
}) {
  const { activeRoot, activeRootObj, filteredEntries, selectedSet, setContextMenu, setBanner } = params;
  const selectedEntries = useMemo(() => filteredEntries.filter((e) => selectedSet.has(e.name)), [filteredEntries, selectedSet]);
  const selectedDownloadableFiles = useMemo(() => selectedEntries.filter((e) => !e.isDir), [selectedEntries]);
  const singlePreviewableSelected = useMemo(
    () => (selectedEntries.length === 1 && !selectedEntries[0].isDir && selectedEntries[0].previewable ? selectedEntries[0] : null),
    [selectedEntries],
  );

  const copyFullPath = useCallback(
    (entry: LiveDriveFileEntry) => {
      const mount = activeRootObj?.mountPoint ?? "";
      const full = `${mount}${entry.path}`;
      setContextMenu(null);
      if (navigator.clipboard?.writeText) {
        void navigator.clipboard.writeText(full).then(
          () => setBanner({ tone: "ok", text: tr("已复制路径：{0}", full) }),
          () => setBanner({ tone: "err", text: tr("复制路径失败，请检查剪贴板权限") }),
        );
      } else {
        setBanner({ tone: "ok", text: full });
      }
    },
    [activeRootObj, setContextMenu, setBanner],
  );

  const downloadSelectedFiles = useCallback(() => {
    if (selectedDownloadableFiles.length === 0) return;
    selectedDownloadableFiles.forEach((entry, idx) => {
      window.setTimeout(() => {
        const a = document.createElement("a");
        a.href = getDriveFileRawUrl(activeRoot, entry.path, true);
        a.download = entry.name;
        a.rel = "noopener noreferrer";
        document.body.appendChild(a);
        a.click();
        a.remove();
      }, idx * 140);
    });
    setBanner({
      tone: "ok",
      text:
        selectedDownloadableFiles.length === 1
          ? tr("已开始下载 {0}", selectedDownloadableFiles[0].name)
          : tr("已触发 {0} 个文件的下载", selectedDownloadableFiles.length),
    });
  }, [selectedDownloadableFiles, activeRoot, setBanner]);

  const copySelectedPaths = useCallback(() => {
    if (selectedEntries.length === 0) return;
    const mount = activeRootObj?.mountPoint ?? "";
    const text = selectedEntries.map((e) => `${mount}${e.path}`).join("\n");
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text).then(
        () =>
          setBanner({
            tone: "ok",
            text: selectedEntries.length === 1 ? tr("已复制路径：{0}", text) : tr("已复制 {0} 条完整路径", selectedEntries.length),
          }),
        () => setBanner({ tone: "err", text: tr("复制路径失败，请检查剪贴板权限") }),
      );
    } else {
      setBanner({ tone: "ok", text });
    }
  }, [selectedEntries, activeRootObj, setBanner]);

  return { selectedDownloadableFiles, singlePreviewableSelected, copyFullPath, downloadSelectedFiles, copySelectedPaths };
}

function useDriveInteractionHandlers(params: {
  activeRoot: string;
  currentPath: string;
  breadcrumbs: Array<{ name: string; path: string }>;
  filteredEntries: LiveDriveFileEntry[];
  selectable: LiveDriveFileEntry[];
  selectedNames: string[];
  selectedSet: Set<string>;
  contextMenu: ContextMenuState | null;
  writable: boolean;
  anchorNameRef: MutableRefObject<string | null>;
  navigateTo: (root: string, path: string, push?: boolean) => void;
  openPreview: (entry: LiveDriveFileEntry) => void;
  setSelectedNames: (v: string[] | ((prev: string[]) => string[])) => void;
  setFocusedName: (name: string | null) => void;
  setContextMenu: (menu: ContextMenuState | null) => void;
  setShortcutsOpen: (v: boolean | ((prev: boolean) => boolean)) => void;
}) {
  const {
    activeRoot, currentPath, breadcrumbs, filteredEntries, selectable, selectedNames, selectedSet,
    contextMenu, writable, anchorNameRef, navigateTo, openPreview,
    setSelectedNames, setFocusedName, setContextMenu, setShortcutsOpen,
  } = params;

  const toggleSelectName = useCallback(
    (name: string, shiftKey = false) => {
      const target = filteredEntries.find((e) => e.name === name);
      if (!target || target.protected) return;
      setFocusedName(name);
      if (shiftKey && anchorNameRef.current) {
        const startIdx = filteredEntries.findIndex((e) => e.name === anchorNameRef.current);
        const endIdx = filteredEntries.findIndex((e) => e.name === name);
        if (startIdx >= 0 && endIdx >= 0) {
          const [lo, hi] = startIdx <= endIdx ? [startIdx, endIdx] : [endIdx, startIdx];
          const rangeNames = filteredEntries.slice(lo, hi + 1).filter((e) => !e.protected).map((e) => e.name);
          setSelectedNames((prev) => Array.from(new Set([...prev, ...rangeNames])));
          return;
        }
      }
      anchorNameRef.current = name;
      setSelectedNames((prev) => (prev.includes(name) ? prev.filter((n) => n !== name) : [...prev, name]));
    },
    [filteredEntries, anchorNameRef, setFocusedName, setSelectedNames],
  );

  const toggleSelectAll = useCallback(() => {
    const visibleNames = selectable.map((e) => e.name);
    const allSelected = visibleNames.length > 0 && visibleNames.every((n) => selectedSet.has(n));
    setSelectedNames(
      allSelected
        ? selectedNames.filter((n) => !visibleNames.includes(n))
        : Array.from(new Set([...selectedNames, ...visibleNames])),
    );
  }, [selectable, selectedSet, selectedNames, setSelectedNames]);

  const goParent = useCallback(() => {
    if (currentPath === "/" || breadcrumbs.length === 0) return;
    navigateTo(activeRoot, breadcrumbs.length === 1 ? "/" : breadcrumbs[breadcrumbs.length - 2].path, true);
  }, [currentPath, activeRoot, breadcrumbs, navigateTo]);

  const openEntry = useCallback(
    (entry: LiveDriveFileEntry) => {
      setContextMenu(null);
      if (entry.isDir) return navigateTo(activeRoot, entry.path, true);
      if (entry.previewable) return openPreview(entry);
      window.open(getDriveFileRawUrl(activeRoot, entry.path, true), "_blank", "noopener,noreferrer");
    },
    [activeRoot, navigateTo, openPreview, setContextMenu],
  );

  const handleEntryClick = useCallback(
    (entry: LiveDriveFileEntry, e?: ReactMouseEvent) => {
      setContextMenu(null);
      setFocusedName(entry.name);
      if (e && (e.metaKey || e.ctrlKey || e.shiftKey)) {
        if (!writable || entry.protected) return;
        e.preventDefault();
        toggleSelectName(entry.name, e.shiftKey);
        return;
      }
      openEntry(entry);
    },
    [writable, toggleSelectName, openEntry, setContextMenu, setFocusedName],
  );

  const openContextMenu = useCallback(
    (e: ReactMouseEvent, entry: LiveDriveFileEntry | null) => {
      e.preventDefault();
      e.stopPropagation();
      setShortcutsOpen(false);
      if (entry) setFocusedName(entry.name);
      const x = Math.max(8, Math.min(e.clientX, window.innerWidth - 236));
      const y = Math.max(8, Math.min(e.clientY, window.innerHeight - (entry ? 318 : 228)));
      setContextMenu({ x, y, entry });
    },
    [setShortcutsOpen, setFocusedName, setContextMenu],
  );

  useEffect(() => {
    if (!contextMenu) return;
    const close = (e: Event) => {
      if (e.target instanceof Element && e.target.closest('[role="menu"]')) return;
      setContextMenu(null);
    };
    window.addEventListener("click", close);
    window.addEventListener("scroll", close, true);
    window.addEventListener("resize", close);
    return () => {
      window.removeEventListener("click", close);
      window.removeEventListener("scroll", close, true);
      window.removeEventListener("resize", close);
    };
  }, [contextMenu, setContextMenu]);

  return { toggleSelectName, toggleSelectAll, goParent, openEntry, handleEntryClick, openContextMenu };
}

export function useDriveBrowser(initialRoot: string, onRootRestored?: (root: string) => void) {
  const [nav, setNav] = useState<DriveNavState>(() => {
    const hist = readHistoryDriveState();
    const activeRoot = hist?.root || initialRoot;
    const currentPath = hist?.path || "/";
    return {
      roots: [], rootsLoaded: false, activeRoot, currentPath,
      entries: [], hiddenCount: 0, showHidden: false,
      loading: true, refreshing: false, error: null, readOnly: true,
    };
  });
  const [ui, setUi] = useState<DriveUiState>({
    search: "", sortBy: "name", sortDir: "asc",
    mobilePathOpen: false, banner: null, action: null, dragging: false, shortcutsOpen: false,
  });
  const [sel, setSel] = useState<DriveSelectionState>({ selectedNames: [], focusedName: null, contextMenu: null });
  const [preview, setPreview] = useState<DrivePreviewState>(INITIAL_PREVIEW_STATE);

  const loadedDirKeyRef = useRef("");
  const uploadInput = useRef<HTMLInputElement>(null);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const rowRefs = useRef<Record<string, HTMLElement | null>>({});
  const anchorNameRef = useRef<string | null>(null);
  const reqSeqRef = useRef(0);
  const actionIdRef = useRef(0);
  const listAbortRef = useRef<AbortController | null>(null);
  const rootsRef = useRef<LiveDriveFileRoot[]>([]);
  const prevInitialRootRef = useRef(initialRoot);
  const activeRootRef = useRef(nav.activeRoot);
  activeRootRef.current = nav.activeRoot;
  const currentPathRef = useRef(nav.currentPath);
  currentPathRef.current = nav.currentPath;
  const showHiddenRef = useRef(nav.showHidden);
  showHiddenRef.current = nav.showHidden;
  const previewEntryRef = useRef(preview.entry);
  previewEntryRef.current = preview.entry;
  const previewPushedRef = useRef(false);
  const cancelPendingRenameRef = useRef<() => void>(() => {});

  const writable = !nav.readOnly && !nav.loading && !nav.error;
  const writableRef = useRef(writable);
  writableRef.current = writable;

  const isCurrentTarget = useCallback(
    (target: DriveActionTarget) =>
      activeRootRef.current === target.root &&
      currentPathRef.current === target.path &&
      writableRef.current,
    [],
  );

  const setBanner = useCallback((banner: DriveBanner | null) => setUi((u) => ({ ...u, banner })), []);
  const setAction = useCallback((action: DriveAction | null): number | undefined => {
    if (!action) {
      setUi((u) => ({ ...u, action: null }));
      return undefined;
    }
    const nextId = ++actionIdRef.current;
    const frozen: DriveAction = {
      ...action,
      actionId: nextId,
      names: [...action.names],
      root: action.root ?? activeRootRef.current,
      path: action.path ?? currentPathRef.current,
    };
    setUi((u) => ({ ...u, action: frozen }));
    return nextId;
  }, []);
  const updateUploadProgress = useCallback((target: DriveActionTarget, progress: number, actionId?: number) => {
    setUi((u) => {
      if (u.action?.kind !== "upload") return u;
      if (actionId !== undefined && u.action.actionId !== actionId) return u;
      if (u.action.root !== target.root || u.action.path !== target.path) return u;
      return { ...u, action: { ...u.action, progress } };
    });
  }, []);
  const setDragging = useCallback((dragging: boolean) => setUi((u) => ({ ...u, dragging })), []);
  const setSearch = useCallback((search: string) => setUi((u) => ({ ...u, search })), []);
  const setMobilePathOpen = useCallback(
    (v: boolean | ((prev: boolean) => boolean)) =>
      setUi((u) => ({ ...u, mobilePathOpen: typeof v === "function" ? v(u.mobilePathOpen) : v })),
    [],
  );
  const setShortcutsOpen = useCallback(
    (v: boolean | ((prev: boolean) => boolean)) =>
      setUi((u) => ({ ...u, shortcutsOpen: typeof v === "function" ? v(u.shortcutsOpen) : v })),
    [],
  );
  const setSelectedNames = useCallback(
    (v: string[] | ((prev: string[]) => string[])) =>
      setSel((s) => ({ ...s, selectedNames: typeof v === "function" ? v(s.selectedNames) : v })),
    [],
  );
  const setFocusedName = useCallback((focusedName: string | null) => setSel((s) => ({ ...s, focusedName })), []);
  const setContextMenu = useCallback((contextMenu: ContextMenuState | null) => setSel((s) => ({ ...s, contextMenu })), []);
  const toggleShowHidden = useCallback(() => setNav((n) => ({ ...n, showHidden: !n.showHidden })), []);

  const navigateTo = useCallback((nextRoot: string, nextPath: string, push = true) => {
    const cleanPath = nextPath || "/";
    const changed = nextRoot !== activeRootRef.current || cleanPath !== currentPathRef.current;
    if (changed) {
      reqSeqRef.current += 1;
      listAbortRef.current?.abort();
      rowRefs.current = {};
    }
    activeRootRef.current = nextRoot;
    currentPathRef.current = cleanPath;
    cancelPendingRenameRef.current();
    setNav((n) => ({ ...n, activeRoot: nextRoot, currentPath: cleanPath, ...(changed ? { readOnly: true } : {}) }));
    setUi((u) => ({
      ...u,
      search: "",
      action: u.action?.kind === "upload" ? u.action : null,
    }));
    setSel({ selectedNames: [], focusedName: null, contextMenu: null });
    anchorNameRef.current = null;
    if (previewPushedRef.current) previewPushedRef.current = false;
    setPreview(INITIAL_PREVIEW_STATE);
    if (push && changed && typeof window !== "undefined") {
      const cur = window.history.state || {};
      window.history.pushState({ ...cur, hlDriveTab: "files", hlDrive: { root: nextRoot, path: cleanPath } }, "");
    }
  }, []);

  const openPreview = useCallback((entry: LiveDriveFileEntry) => {
    setSel((s) => ({ ...s, contextMenu: null }));
    setPreview((p) => ({ ...p, entry }));
    if (typeof window !== "undefined") {
      const cur = window.history.state || {};
      const nextState = {
        ...cur,
        hlDriveTab: "files",
        hlDrive: { root: activeRootRef.current, path: currentPathRef.current, preview: entry.path },
      };
      if (previewPushedRef.current) window.history.replaceState(nextState, "");
      else {
        previewPushedRef.current = true;
        window.history.pushState(nextState, "");
      }
    }
  }, []);

  const closePreview = useCallback(() => {
    setPreview(INITIAL_PREVIEW_STATE);
    if (previewPushedRef.current && typeof window !== "undefined") {
      previewPushedRef.current = false;
      window.history.back();
    }
  }, []);

  useDriveHistorySync({
    activeRootRef,
    currentPathRef,
    reqSeqRef,
    listAbortRef,
    previewEntryRef,
    previewPushedRef,
    anchorNameRef,
    rowRefs,
    cancelPendingRenameRef,
    rootsRef,
    setNav,
    setUi,
    setSel,
    setPreview,
    onRootRestored,
  });
  useDriveTextPreview(preview.entry, nav.activeRoot, setPreview);

  useEffect(() => {
    if (prevInitialRootRef.current !== initialRoot) {
      prevInitialRootRef.current = initialRoot;
      if (initialRoot !== activeRootRef.current) navigateTo(initialRoot, "/", true);
    }
  }, [initialRoot, navigateTo]);

  rootsRef.current = nav.roots;

  useEffect(() => {
    const ctl = new AbortController();
    fetchDriveFileRoots(ctl.signal).then((list) => {
      if (ctl.signal.aborted) return;
      rootsRef.current = list;
      setNav((n) => {
        if (list.length === 0) {
          // Nothing to browse at all: say it once instead of spinning forever.
          return { ...n, roots: list, rootsLoaded: true, loading: false, error: tr("未检测到可浏览的存储卷，请确认硬盘已挂载") };
        }
        const usable = list.length > 0 && !list.some((r) => r.id === n.activeRoot);
        if (!usable) return { ...n, roots: list, rootsLoaded: true };
        // The remembered root belongs to some other machine (or was never there):
        // fall back to a volume that actually exists instead of asking for it.
        return {
          ...n,
          roots: list,
          rootsLoaded: true,
          activeRoot: list[0].id,
          currentPath: "/",
          entries: [],
          hiddenCount: 0,
          error: null,
          readOnly: true,
          loading: true,
        };
      });
    });
    return () => ctl.abort();
  }, []);

  const loadDir = useCallback(async (rootId: string, path: string, hidden: boolean, silent = false) => {
    if (!rootId) return; // no volume known yet: stay on the loading state, do not ask
    listAbortRef.current?.abort();
    const ctl = new AbortController();
    listAbortRef.current = ctl;
    const seq = ++reqSeqRef.current;
    const requestedPath = path || "/";
    const keepListMounted = silent || loadedDirKeyRef.current === `${rootId}:${requestedPath}`;

    setNav((n) => ({ ...n, loading: !keepListMounted, refreshing: keepListMounted, error: null }));
    setSel({ selectedNames: [], focusedName: null, contextMenu: null });
    anchorNameRef.current = null;

    const res = await fetchDriveFileList(rootId, requestedPath, hidden, ctl.signal);
    if (
      ctl.signal.aborted ||
      seq !== reqSeqRef.current ||
      rootId !== activeRootRef.current ||
      requestedPath !== currentPathRef.current
    ) {
      return;
    }
    if (!res.ok) {
      setNav((n) => ({
        ...n,
        readOnly: true,
        entries: keepListMounted ? n.entries : [],
        hiddenCount: keepListMounted ? n.hiddenCount : 0,
        error: res.error || tr("无法读取磁盘目录"),
        loading: false,
        refreshing: false,
      }));
      setUi((u) =>
        u.action && u.action.kind !== "upload"
          ? { ...u, action: null, banner: { tone: "err", text: tr("目录读取失败，已取消未提交操作") } }
          : u,
      );
      cancelPendingRenameRef.current();
    } else {
      const resolvedPath = res.path || "/";
      loadedDirKeyRef.current = `${rootId}:${resolvedPath}`;
      currentPathRef.current = resolvedPath;
      setNav((n) => ({
        ...n,
        readOnly: !!res.readOnly,
        entries: res.entries,
        hiddenCount: res.hiddenCount,
        currentPath: resolvedPath,
        loading: false,
        refreshing: false,
      }));
      if (res.readOnly) {
        setUi((u) =>
          u.action && u.action.kind !== "upload"
            ? { ...u, action: null, banner: { tone: "err", text: tr("当前目录已变为只读，已取消未提交操作") } }
            : u,
        );
        cancelPendingRenameRef.current();
      }
      setSel((s) => ({ ...s, selectedNames: [] }));
    }
  }, []);

  useEffect(() => {
    rowRefs.current = {};
  }, [nav.activeRoot, nav.currentPath]);

  useEffect(() => {
    void loadDir(nav.activeRoot, nav.currentPath, nav.showHidden);
    return () => listAbortRef.current?.abort();
  }, [nav.activeRoot, nav.currentPath, nav.showHidden, loadDir]);

  useEffect(() => {
    if (!ui.banner || ui.banner.tone === "err") return;
    const t = window.setTimeout(() => setUi((u) => ({ ...u, banner: null })), 4500);
    return () => window.clearTimeout(t);
  }, [ui.banner]);

  const toggleSort = useCallback((col: DriveSortCol) => {
    setUi((u) =>
      u.sortBy === col
        ? { ...u, sortDir: u.sortDir === "asc" ? "desc" : "asc" }
        : { ...u, sortBy: col, sortDir: col === "name" ? "asc" : "desc" },
    );
  }, []);

  const filteredEntries = useMemo(() => {
    const q = ui.search.trim().toLowerCase();
    const list = q ? nav.entries.filter((e) => e.name.toLowerCase().includes(q)) : [...nav.entries];
    const dirSign = ui.sortDir === "asc" ? 1 : -1;
    list.sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
      if (ui.sortBy === "size") return (a.size - b.size) * dirSign;
      if (ui.sortBy === "time") return (a.modUnix - b.modUnix) * dirSign;
      return a.name.localeCompare(b.name, "zh-CN", { numeric: true, sensitivity: "base" }) * dirSign;
    });
    return list;
  }, [nav.entries, ui.search, ui.sortBy, ui.sortDir]);

  const previewableEntries = useMemo(() => filteredEntries.filter((e) => !e.isDir && !!e.previewable), [filteredEntries]);
  const imageEntries = useMemo(() => filteredEntries.filter((e) => !e.isDir && e.previewable === "image"), [filteredEntries]);
  const activePreviewIdx = useMemo(
    () => (preview.entry ? previewableEntries.findIndex((e) => e.path === preview.entry?.path) : -1),
    [previewableEntries, preview.entry],
  );
  const activeImageIdx = useMemo(
    () => (preview.entry?.previewable === "image" ? imageEntries.findIndex((e) => e.path === preview.entry?.path) : -1),
    [imageEntries, preview.entry],
  );
  const breadcrumbs = useMemo(() => {
    const parts = nav.currentPath.split("/").filter(Boolean);
    return parts.map((name, idx) => ({ name, path: "/" + parts.slice(0, idx + 1).join("/") }));
  }, [nav.currentPath]);

  const selectedSet = useMemo(() => new Set(sel.selectedNames), [sel.selectedNames]);
  const selectable = useMemo(() => filteredEntries.filter((e) => !e.protected), [filteredEntries]);
  const activeRootObj = useMemo(() => nav.roots.find((r) => r.id === nav.activeRoot), [nav.roots, nav.activeRoot]);
  const getRootLabel = useCallback(
    (rootId: string) => nav.roots.find((r) => r.id === rootId)?.label ?? rootId,
    [nav.roots],
  );
  const caseInsensitiveFS = (activeRootObj?.filesystem || (nav.activeRoot === "sata" ? "exfat" : "ext4")) === "exfat";

  const renameCtrl = useDriveRenameController({
    activeRoot: nav.activeRoot,
    currentPath: nav.currentPath,
    activeRootRef,
    currentPathRef,
    showHiddenRef,
    roots: nav.roots,
    entries: nav.entries,
    filteredEntries,
    selectedNames: sel.selectedNames,
    selectedSet,
    selectable,
    writable,
    caseInsensitiveFS,
    setSelectedNames,
    setContextMenu,
    setBanner,
    loadDir,
  });
  cancelPendingRenameRef.current = renameCtrl.cancelPendingRename;
  useDeferPageUpdate(!!ui.action || ui.dragging || renameCtrl.rename.open || renameCtrl.rename.renaming || sel.selectedNames.length > 0);

  const bulk = useDriveBulkHelpers({ activeRoot: nav.activeRoot, activeRootObj, filteredEntries, selectedSet, setContextMenu, setBanner });

  const interactions = useDriveInteractionHandlers({
    activeRoot: nav.activeRoot, currentPath: nav.currentPath, breadcrumbs, filteredEntries,
    selectable, selectedNames: sel.selectedNames, selectedSet, contextMenu: sel.contextMenu,
    writable, anchorNameRef, navigateTo, openPreview, setSelectedNames, setFocusedName,
    setContextMenu, setShortcutsOpen,
  });

  useDriveKeyboard({
    action: ui.action, renameOpen: renameCtrl.rename.open, renaming: renameCtrl.rename.renaming,
    setRenameOpen: (open) => renameCtrl.patchRename({ open }), submitBatchRename: renameCtrl.submitBatchRename,
    previewEntry: preview.entry, closePreview, previewableEntries, activePreviewIdx, openPreview,
    contextMenu: sel.contextMenu, setContextMenu, search: ui.search, setSearch, searchInputRef,
    filteredEntries, writable, selectable, goParent: interactions.goParent, selectedNames: sel.selectedNames,
    setSelectedNames, focusedName: sel.focusedName, setFocusedName, anchorNameRef, rowRefs, setAction,
    openBatchRename: renameCtrl.openBatchRename, toggleSelectName: interactions.toggleSelectName,
    openEntry: interactions.openEntry,
    refreshDir: () => void loadDir(nav.activeRoot, nav.currentPath, nav.showHidden),
    shortcutsOpen: ui.shortcutsOpen, toggleShortcuts: () => setShortcutsOpen((v) => !v), closeShortcuts: () => setShortcutsOpen(false),
  });

  const allVisibleSelected = selectable.length > 0 && selectable.every((e) => selectedSet.has(e.name));
  const someVisibleSelected = sel.selectedNames.length > 0 && !allVisibleSelected;

  const finishAction = useCallback(
    (text: string, failed = false, target?: DriveActionTarget, actionId?: number) => {
      setUi((u) => {
        if (!u.action) return { ...u, banner: { tone: failed ? "err" : "ok", text } };
        const sameAction = actionId !== undefined && u.action.actionId === actionId;
        return {
          ...u,
          action: sameAction ? null : u.action,
          banner: { tone: failed ? "err" : "ok", text },
        };
      });
      const stillSameDir =
        !target || (activeRootRef.current === target.root && currentPathRef.current === target.path);
      if (stillSameDir) {
        setSelectedNames([]);
        void loadDir(activeRootRef.current, currentPathRef.current, showHiddenRef.current, true);
      }
      void fetchDriveFileRoots().then((list) => {
        if (list.length) setNav((n) => ({ ...n, roots: list }));
      });
    },
    [setSelectedNames, loadDir],
  );

  return {
    nav, ui, sel, preview, writable,
    ...renameCtrl,
    ...bulk,
    ...interactions,
    uploadInput, searchInputRef, rowRefs,
    filteredEntries, imageEntries, activeImageIdx, breadcrumbs,
    selectedSet, selectable, activeRootObj, getRootLabel,
    allVisibleSelected, someVisibleSelected,
    isCurrentTarget, updateUploadProgress,
    setBanner, setAction, setDragging, setSearch, setMobilePathOpen, setShortcutsOpen,
    setSelectedNames, setContextMenu, toggleShowHidden,
    navigateTo, openPreview, closePreview, loadDir, toggleSort, finishAction,
  };
}
