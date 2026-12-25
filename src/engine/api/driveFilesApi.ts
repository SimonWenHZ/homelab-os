import { tr } from "../../i18n/index.ts";
import { expectObject, HttpError, httpRaw, httpUpload, isRecord } from "../../lib/http.ts";
import { requestToolsConfirm } from "../../lib/confirm.ts";

function warnNonAbort(scope: string, err: unknown): void {
  if (err instanceof DOMException && err.name === "AbortError") return;
  if (err instanceof Error && err.name === "AbortError") return;
  console.warn(`[${scope}]`, err);
}

export interface LiveDriveFileRoot {
  id: string;
  label: string;
  subtitle: string;
  mountPoint: string;
  filesystem: string;
  exists: boolean;
  readOnly: boolean;
  totalGb: number;
  usedGb: number;
  freeGb: number;
}

export interface LiveDriveFileEntry {
  protected?: boolean;
  name: string;
  path: string;
  isDir: boolean;
  size: number;
  modTime: string;
  modUnix: number;
  ext: string;
  previewable: "" | "image" | "video" | "audio" | "pdf" | "text";
}

export interface LiveDriveFileListResponse {
  readOnly?: boolean;
  ok: boolean;
  /** HTTP status of a failed list request, so callers can tell a bad volume from a network error. */
  status?: number;
  root: string;
  rootLabel: string;
  mountPoint: string;
  path: string;
  entries: LiveDriveFileEntry[];
  totalCount: number;
  hiddenCount: number;
  error?: string;
}

const PREVIEWABLE_TYPES = new Set<LiveDriveFileEntry["previewable"]>(["", "image", "video", "audio", "pdf", "text"]);

function parseDriveFileEntry(raw: unknown): LiveDriveFileEntry | null {
  if (!isRecord(raw)) return null;
  if (typeof raw.name !== "string" || !raw.name) return null;
  if (typeof raw.path !== "string" || !raw.path) return null;
  if (typeof raw.isDir !== "boolean") return null;
  const previewable =
    typeof raw.previewable === "string" && PREVIEWABLE_TYPES.has(raw.previewable as LiveDriveFileEntry["previewable"])
      ? (raw.previewable as LiveDriveFileEntry["previewable"])
      : "";
  return {
    name: raw.name,
    path: raw.path,
    isDir: raw.isDir,
    protected: typeof raw.protected === "boolean" ? raw.protected : undefined,
    size: typeof raw.size === "number" && Number.isFinite(raw.size) && raw.size >= 0 ? raw.size : 0,
    modTime: typeof raw.modTime === "string" ? raw.modTime : "",
    modUnix: typeof raw.modUnix === "number" && Number.isFinite(raw.modUnix) ? raw.modUnix : 0,
    ext: typeof raw.ext === "string" ? raw.ext : "",
    previewable,
  };
}

function parseFiniteNonNeg(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : 0;
}

function parseDriveFileRoot(raw: unknown): LiveDriveFileRoot | null {
  if (!isRecord(raw)) return null;
  const id =
    typeof raw.id === "string" && raw.id.trim()
      ? raw.id.trim()
      : typeof raw.key === "string" && raw.key.trim()
        ? raw.key.trim()
        : "";
  if (!id) return null;
  if (typeof raw.label !== "string" || !raw.label.trim()) return null;
  const mountPoint =
    typeof raw.mountPoint === "string" && raw.mountPoint.trim()
      ? raw.mountPoint.trim()
      : typeof raw.path === "string" && raw.path.trim()
        ? raw.path.trim()
        : "";
  if (!mountPoint) return null;
  if (raw.available !== undefined && typeof raw.available !== "boolean") return null;
  if (raw.exists !== undefined && typeof raw.exists !== "boolean") return null;
  const exists =
    typeof raw.exists === "boolean"
      ? raw.exists
      : typeof raw.available === "boolean"
        ? raw.available
        : true;
  const readOnly =
    typeof raw.readOnly === "boolean"
      ? raw.readOnly
      : typeof raw.writable === "boolean"
        ? !raw.writable
        : true;
  return {
    id,
    label: raw.label,
    subtitle: typeof raw.subtitle === "string" ? raw.subtitle : "",
    mountPoint,
    filesystem: typeof raw.filesystem === "string" ? raw.filesystem : "",
    exists,
    readOnly,
    totalGb: parseFiniteNonNeg(raw.totalGb),
    usedGb: parseFiniteNonNeg(raw.usedGb),
    freeGb: parseFiniteNonNeg(raw.freeGb),
  };
}

export async function fetchDriveFileRoots(signal?: AbortSignal): Promise<LiveDriveFileRoot[]> {
  try {
    const res = await httpRaw("/api/v1/files/roots", { cache: "no-store", signal });
    if (!res.ok) return [];
    const data = expectObject(await res.json(), tr("磁盘根目录"));
    if (data.ok !== true || !Array.isArray(data.roots)) return [];
    return data.roots
      .map(parseDriveFileRoot)
      .filter((item): item is LiveDriveFileRoot => item !== null);
  } catch (err) {
    warnNonAbort("fetchDriveFileRoots", err);
    return [];
  }
}

export async function fetchDriveFileList(
  root: string,
  path: string,
  showHidden = false,
  signal?: AbortSignal
): Promise<LiveDriveFileListResponse> {
  try {
    const qs = new URLSearchParams({
      root,
      path: path || "/",
      ...(showHidden ? { hidden: "1" } : {}),
    });
    const res = await httpRaw(`/api/v1/files/list?${qs.toString()}`, { cache: "no-store", signal });
    if (!res.ok) {
      const msg = (
        await res.text().catch((err) => {
          warnNonAbort("fetchDriveFileList.text", err);
          return "";
        })
      ).trim();
      // A missing volume is an operator-level mismatch, not a bug report: say so plainly
      // instead of dropping the raw {"code":"bad_request"} body on the page.
      const friendly = res.status === 400 || res.status === 503 ? tr("该存储卷不存在，请切换上方槽位") : "";
      return {
        ok: false,
        readOnly: true,
        root,
        rootLabel: "",
        mountPoint: "",
        path: path || "/",
        entries: [],
        totalCount: 0,
        hiddenCount: 0,
        status: res.status,
        error: friendly || msg || `HTTP ${res.status}`,
      };
    }
    const data = expectObject(await res.json(), tr("目录列表"));
    if (typeof data.root === "string" && data.root !== root) {
      return {
        ok: false,
        readOnly: true,
        root,
        rootLabel: "",
        mountPoint: "",
        path: path || "/",
        entries: [],
        totalCount: 0,
        hiddenCount: 0,
        error: tr("目录响应盘符不匹配"),
      };
    }
    const safeRoot = typeof data.root === "string" ? data.root : root;
    const safeRootLabel = typeof data.rootLabel === "string" ? data.rootLabel : "";
    const safeMountPoint = typeof data.mountPoint === "string" ? data.mountPoint : "";
    const safePath = typeof data.path === "string" && data.path ? data.path : path || "/";
    const readOnly = typeof data.readOnly === "boolean" ? data.readOnly : true;
    if (data.ok !== true) {
      return {
        ok: false,
        readOnly,
        root: safeRoot,
        rootLabel: safeRootLabel,
        mountPoint: safeMountPoint,
        path: safePath,
        entries: [],
        totalCount: 0,
        hiddenCount: 0,
        error: typeof data.error === "string" && data.error ? data.error : tr("目录读取失败"),
      };
    }
    if (!Array.isArray(data.entries)) {
      return {
        ok: false,
        readOnly,
        root: safeRoot,
        rootLabel: safeRootLabel,
        mountPoint: safeMountPoint,
        path: safePath,
        entries: [],
        totalCount: 0,
        hiddenCount: 0,
        error: tr("目录列表格式无效"),
      };
    }
    const entries = data.entries
      .map(parseDriveFileEntry)
      .filter((entry): entry is LiveDriveFileEntry => entry !== null);
    return {
      ok: true,
      readOnly,
      root: safeRoot,
      rootLabel: safeRootLabel,
      mountPoint: safeMountPoint,
      path: safePath,
      entries,
      totalCount: typeof data.totalCount === "number" && Number.isFinite(data.totalCount) ? data.totalCount : entries.length,
      hiddenCount: typeof data.hiddenCount === "number" && Number.isFinite(data.hiddenCount) ? data.hiddenCount : 0,
    };
  } catch (e) {
    warnNonAbort("fetchDriveFileList", e);
    return {
      ok: false,
      readOnly: true,
      root,
      rootLabel: "",
      mountPoint: "",
      path: path || "/",
      entries: [],
      totalCount: 0,
      hiddenCount: 0,
      error: e instanceof Error ? e.message : tr("网络请求失败"),
    };
  }
}

export function getDriveFileRawUrl(root: string, path: string, download = false): string {
  const qs = new URLSearchParams({ root, path });
  if (download) qs.set("download", "1");
  return `/api/v1/files/raw?${qs.toString()}`;
}

export async function batchRenameDriveFiles(
  root: string,
  dir: string,
  items: Array<{ from: string; to: string }>
): Promise<{ ok: boolean; renamed: number; error?: string }> {
  try {
    const res = await httpRaw("/api/v1/files/batch-rename", {
      method: "POST",
      body: { root, dir: dir || "/", items },
    });
    let data: Record<string, unknown>;
    try {
      data = expectObject(await res.json(), tr("批量重命名"));
    } catch (err) {
      warnNonAbort("batchRenameDriveFiles.json", err);
      return { ok: false, renamed: 0, error: tr("重命名失败 (HTTP {0})", res.status) };
    }
    if (!res.ok || data.ok !== true) {
      return {
        ok: false,
        renamed: 0,
        error: (typeof data.error === "string" && data.error) || tr("重命名失败 (HTTP {0})", res.status),
      };
    }
    return { ok: true, renamed: typeof data.renamed === "number" ? data.renamed : items.length };
  } catch (e) {
    warnNonAbort("batchRenameDriveFiles", e);
    return { ok: false, renamed: 0, error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function deleteDriveFiles(
  root: string,
  dir: string,
  names: string[]
): Promise<{ ok: boolean; deleted: number; error?: string }> {
  try {
    const cleanDir = dir || "/";
    const token = await requestToolsConfirm("drive-delete", "", undefined, {
      root,
      dir: cleanDir,
      names,
    });
    const res = await httpRaw("/api/v1/files/delete", {
      method: "POST",
      body: { root, dir: cleanDir, names },
      confirmToken: token,
    });
    let data: Record<string, unknown>;
    try {
      data = expectObject(await res.json(), tr("删除文件"));
    } catch (err) {
      warnNonAbort("deleteDriveFiles.json", err);
      return { ok: false, deleted: 0, error: tr("删除失败 (HTTP {0})", res.status) };
    }
    if (!res.ok || data.ok !== true) {
      return {
        ok: false,
        deleted: typeof data.deleted === "number" ? data.deleted : 0,
        error: (typeof data.error === "string" && data.error) || tr("删除失败 (HTTP {0})", res.status),
      };
    }
    return { ok: true, deleted: typeof data.deleted === "number" ? data.deleted : names.length };
  } catch (e) {
    warnNonAbort("deleteDriveFiles", e);
    return { ok: false, deleted: 0, error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function mkdirDriveFolder(
  root: string,
  dir: string,
  name: string
): Promise<{ ok: boolean; path?: string; error?: string }> {
  try {
    const res = await httpRaw("/api/v1/files/mkdir", {
      method: "POST",
      body: { root, dir: dir || "/", name },
    });
    let data: Record<string, unknown>;
    try {
      data = expectObject(await res.json(), tr("新建文件夹"));
    } catch (err) {
      warnNonAbort("mkdirDriveFolder.json", err);
      return { ok: false, error: tr("新建文件夹失败 (HTTP {0})", res.status) };
    }
    if (!res.ok || data.ok !== true) {
      return { ok: false, error: (typeof data.error === "string" && data.error) || tr("新建文件夹失败 (HTTP {0})", res.status) };
    }
    return { ok: true, path: typeof data.path === "string" ? data.path : undefined };
  } catch (e) {
    warnNonAbort("mkdirDriveFolder", e);
    return { ok: false, error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function moveDriveFiles(
  root: string,
  fromDir: string,
  toDir: string,
  names: string[]
): Promise<{ ok: boolean; moved: number; rolledBack?: boolean; error?: string }> {
  try {
    const res = await httpRaw("/api/v1/files/move", {
      method: "POST",
      body: { root, fromDir: fromDir || "/", toDir: toDir || "/", names },
    });
    let data: Record<string, unknown>;
    try {
      data = expectObject(await res.json(), tr("移动文件"));
    } catch (err) {
      warnNonAbort("moveDriveFiles.json", err);
      return { ok: false, moved: 0, error: tr("移动失败 (HTTP {0})", res.status) };
    }
    if (!res.ok || data.ok !== true) {
      return {
        ok: false,
        moved: 0,
        rolledBack: typeof data.rolledBack === "boolean" ? data.rolledBack : undefined,
        error: (typeof data.error === "string" && data.error) || tr("移动失败 (HTTP {0})", res.status),
      };
    }
    return { ok: true, moved: typeof data.moved === "number" ? data.moved : names.length };
  } catch (e) {
    warnNonAbort("moveDriveFiles", e);
    return { ok: false, moved: 0, error: e instanceof Error ? e.message : tr("网络请求失败") };
  }
}

export async function uploadDriveFiles(
  root: string,
  dir: string,
  files: File[],
  onProgress?: (pct: number) => void,
  signal?: AbortSignal
): Promise<{ ok: boolean; uploaded: number; error?: string }> {
  const form = new FormData();
  for (const f of files) {
    form.append("file", f, f.name);
  }
  const url = `/api/v1/files/upload?root=${encodeURIComponent(root)}&dir=${encodeURIComponent(dir || "/")}`;
  try {
    const data = await httpUpload<{ ok?: boolean; uploaded?: number; error?: string }>(url, form, {
      onProgress: onProgress ? (pct) => onProgress(pct) : undefined,
      signal,
      parse: (raw) => expectObject(raw, tr("文件上传")),
    });
    if (data.ok === true) {
      return { ok: true, uploaded: typeof data.uploaded === "number" ? data.uploaded : files.length };
    }
    return {
      ok: false,
      uploaded: typeof data.uploaded === "number" ? data.uploaded : 0,
      error: data.error || tr("上传失败"),
    };
  } catch (err) {
    if (err instanceof HttpError) {
      const body = isRecord(err.body) ? err.body : undefined;
      return {
        ok: false,
        uploaded: typeof body?.uploaded === "number" ? body.uploaded : 0,
        error: err.message || tr("上传失败 (HTTP {0})", err.status),
      };
    }
    warnNonAbort("uploadDriveFiles", err);
    return { ok: false, uploaded: 0, error: err instanceof Error && err.message ? err.message : tr("上传网络中断") };
  }
}
