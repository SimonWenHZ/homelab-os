package drive

import (
	"net/http"
	"path/filepath"
	"strings"
)

const (
	// WANJournalDirName is the private WAN address history directory under hl-home.
	WANJournalDirName = "wan-addresses"
	// SnapshotDirName is the private config snapshot directory under hl-home.
	SnapshotDirName = "config-snapshots"
	// AuditDirName is the private audit log directory under hl-home.
	AuditDirName = "audit"
)

// PrivateWANHistory reports whether target points into private router history directories.
// Address history stays on the router, even when showing hidden files.
func PrivateWANHistory(root Root, base, target string) bool {
	home := filepath.Join(base, "apps", "hl-home")
	if rel := root.dataRel(); rel != "" {
		home = filepath.Join(base, rel)
	}
	return root.isSystem() && (IsSubpath(filepath.Join(home, WANJournalDirName), target) ||
		IsSubpath(filepath.Join(home, SnapshotDirName), target) ||
		IsSubpath(filepath.Join(home, AuditDirName), target))
}

func (r Root) isSystem() bool { return r.System || r.ID == "nvme" }

// dataRel is the agent's data directory relative to the root, or "" when it is elsewhere.
func (r Root) dataRel() string {
	if r.DataDir == "" {
		return ""
	}
	rel, err := filepath.Rel(r.MountPoint, r.DataDir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel)
}

// isProtectedSegment reports whether a lowercased path segment matches a global
// secret filename, key material, database file, or private state directory.
func isProtectedSegment(seg string) bool {
	switch seg {
	case ".storage", "auth.json", "config.json", "caddyfile", "site.json",
		"aliases.json", "notify.json", ".env",
		"id_rsa", "id_ed25519", "authorized_keys", "known_hosts":
		return true
	}
	if strings.HasPrefix(seg, ".env.") || strings.HasSuffix(seg, ".env") ||
		strings.HasPrefix(seg, "id_rsa.") ||
		strings.HasPrefix(seg, "id_ed25519.") ||
		strings.HasPrefix(seg, "id_ecdsa") {
		return true
	}
	for _, suf := range []string{".db", ".db-wal", ".db-shm", ".sqlite", ".sqlite3", ".pem", ".key", ".p12", ".pfx"} {
		if strings.HasSuffix(seg, suf) {
			return true
		}
	}
	return false
}

// IsProtectedRelPath enforces the unified read/write secret denylist on a root-relative path.
func IsProtectedRelPath(root Root, rel string) bool {
	clean := filepath.ToSlash(filepath.Clean("/" + strings.ReplaceAll(rel, "\\", "/")))
	trimmed := strings.TrimPrefix(clean, "/")
	if trimmed == "" || trimmed == "." {
		return false
	}
	segs := strings.Split(strings.ToLower(trimmed), "/")
	for _, seg := range segs {
		if isProtectedSegment(seg) {
			return true
		}
	}
	// The agent's own data directory is deliberately not on this denylist: the
	// file manager is the only way into the volume for a LAN-only console, so
	// its contents stay listable and writable. Only the secret file names above
	// and the router system folders below stay blocked.
	if root.isSystem() {
		switch segs[0] {
		case "apps", "hl-home", "homeassistant", "caddy", "docker", "openlist":
			return true
		}
	}
	return false
}

// IsProtectedDrivePath checks both resolved absolute target paths and private router history.
func IsProtectedDrivePath(root Root, base, target string) bool {
	if PrivateWANHistory(root, base, target) {
		return true
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == "" {
		return false
	}
	if strings.HasPrefix(rel, "..") {
		return true
	}
	return IsProtectedRelPath(root, "/"+rel)
}

// ProtectedEntry applies one policy to all write paths, including new names and destinations.
// Never follow a directory alias for a destructive operation.
func ProtectedEntry(root Root, dir, name string) bool {
	if strings.HasPrefix(name, ".hl_up_") {
		return true
	}
	rel := filepath.Join("/", dir, name)
	if IsProtectedRelPath(root, rel) {
		return true
	}
	// The data directory and its parents are usable like any other folder; only
	// the secret file names and system folders below stay blocked.
	if !root.isSystem() {
		return false
	}
	top := strings.SplitN(strings.TrimPrefix(strings.ToLower(rel), "/"), "/", 2)[0]
	switch top {
	case "apps", "docker", "lost+found", "hl-home", "caddy", "homeassistant", "openlist":
		return true
	}
	return false
}

func isProtectedOrSymlinkWriteTarget(root Root, base, clean string) bool {
	if ProtectedEntry(root, clean, "") {
		return true
	}
	if base == "" {
		return false
	}
	joined := filepath.Join(base, strings.TrimPrefix(clean, "/"))
	if resolved, err := filepath.EvalSymlinks(joined); err == nil {
		if resolved != joined || IsProtectedDrivePath(root, base, resolved) {
			return true
		}
	}
	return false
}

// WritableDriveDir resolves rel under rootID and verifies the directory is writable.
func WritableDriveDir(roots []Root, rootID, rel string, mounts map[string]bool) (Root, string, string, string, int, string) {
	root, base, dir, clean, status, msg := ResolveSafeDrivePath(roots, rootID, rel)
	if msg != "" {
		if status == http.StatusNotFound && clean != "" && isProtectedOrSymlinkWriteTarget(root, base, clean) {
			return root, base, dir, clean, http.StatusForbidden, "受保护的目录或链接目录，禁止写入"
		}
		return root, base, dir, clean, status, msg
	}
	if code, why := DriveWriteRestriction(root, base, dir, clean, mounts); code != 0 {
		return root, base, dir, clean, code, why
	}
	return root, base, dir, clean, 0, ""
}

// DriveWriteRestriction enforces symlink-alias, protected-entry, mount-presence,
// and nested-mount write restrictions.
func DriveWriteRestriction(root Root, base, dir, clean string, mounts map[string]bool) (int, string) {
	if filepath.Join(base, clean) != dir || ProtectedEntry(root, clean, "") {
		return http.StatusForbidden, "受保护的目录或链接目录，禁止写入"
	}
	if root.RequireMount && (!mounts[base] || base != root.MountPoint) {
		return http.StatusServiceUnavailable, "磁盘未挂载，写入已停止"
	}
	for mount := range mounts {
		if mount != base && IsSubpath(base, mount) && IsSubpath(mount, dir) {
			return http.StatusForbidden, "嵌套挂载点禁止写入"
		}
	}
	return 0, ""
}

// ContainsMount reports whether dir equals or is an ancestor of any active mount point.
func ContainsMount(dir string, mounts map[string]bool) bool {
	for mount := range mounts {
		if IsSubpath(dir, mount) {
			return true
		}
	}
	return false
}
