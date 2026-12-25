package drive

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"homelab-agent/internal/config"
)

func mustWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesSwappedPath(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(base, "share/a/file"), "ok")
	mustWrite(t, filepath.Join(base, "apps/file"), "secret")
	f, err := OpenFile(base, filepath.Join(base, "share/a/file"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != "ok" {
		t.Fatalf("read %q", b)
	}
	// Another writer of the share swaps the validated directory for a link.
	if err := os.RemoveAll(filepath.Join(base, "share/a")); err != nil {
		t.Fatal(err)
	}
	for _, to := range []string{"../apps", filepath.Join(base, "apps"), "/etc"} {
		link := filepath.Join(base, "share/a")
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		if f, err := OpenFile(base, filepath.Join(link, "file")); err == nil {
			f.Close()
			t.Errorf("OpenFile followed a link to %s", to)
		}
		if _, _, err := PinDir(base, link); err == nil {
			t.Errorf("PinDir followed a link to %s", to)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := PinDir(base, filepath.Dir(base)); err == nil {
		t.Error("PinDir accepted a directory above the root")
	}
}

func TestPinnedDirSurvivesSwap(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("needs Linux procfs")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(base, "share/keep"), "")
	mustWrite(t, filepath.Join(base, "apps/keep"), "")
	pinned, release, err := PinDir(base, filepath.Join(base, "share"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.Rename(filepath.Join(base, "share"), filepath.Join(base, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("apps", filepath.Join(base, "share")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(pinned, "new"), "x")
	if _, err := os.Stat(filepath.Join(base, "old/new")); err != nil {
		t.Fatal("write did not land in the validated directory")
	}
	if _, err := os.Stat(filepath.Join(base, "apps/new")); err == nil {
		t.Fatal("write followed the swapped link")
	}
}

// Protection follows the configured paths, not the name a user gave the root.
func TestProtectionFollowsConfiguredPaths(t *testing.T) {
	site := &config.SiteConfig{
		DriveRoots: []config.DriveRoot{{Key: "data", Path: "/mnt/data"}, {Key: "media", Path: "/mnt/media"}},
		StorageMounts: config.StorageMountsConfig{
			PrimaryMount: "/mnt/data", RouterDataDir: "/mnt/data/srv/console",
		},
	}
	roots := RootsFromSite(site)
	data, media := roots[0], roots[1]
	for _, rel := range []string{"/apps/x", "/docker"} {
		if !IsProtectedRelPath(data, rel) {
			t.Errorf("%s must be protected on the application disk", rel)
		}
	}
	// The console's own data directory is open to the file manager: a LAN-only
	// panel needs to be able to manage its own deployment folder.
	for _, rel := range []string{"/srv/console", "/srv/console/dist/index.html"} {
		if IsProtectedRelPath(data, rel) {
			t.Errorf("%s must stay usable by the file manager", rel)
		}
	}
	// Secret file names stay blocked even inside the open data directory.
	if !IsProtectedRelPath(data, "/srv/console/agent.env") {
		t.Error("environment files must stay blocked")
	}
	if ProtectedEntry(data, "/", "srv") {
		t.Error("the data directory and its parents must be movable")
	}
	if ProtectedEntry(data, "/", "photos") || IsProtectedRelPath(data, "/srv/other") {
		t.Error("ordinary folders must stay usable")
	}
	if IsProtectedRelPath(media, "/docker/readme") || ProtectedEntry(media, "/", "srv") {
		t.Error("the media disk has no application folders to protect")
	}
	if !PrivateWANHistory(data, "/mnt/data", "/mnt/data/srv/console/audit/x") {
		t.Error("private history must follow the data directory")
	}
}
