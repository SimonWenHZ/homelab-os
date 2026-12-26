package ops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteSnapshotRemovesRegularFile(t *testing.T) {
	dir := t.TempDir()
	id := "20261226-120000-abc123"
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(`{"id":"`+id+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSnapshot(dir, id); err != nil {
		t.Fatalf("DeleteSnapshot = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, id+".json")); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
	if err := DeleteSnapshot(dir, id); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("second delete = %v, want ErrSnapshotNotFound", err)
	}
}

func TestDeleteSnapshotRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "keep.json")
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "../../etc/passwd", "../keep", "keep", "20261226-120000-ABCDEF", "20261226-120000-abc1234"} {
		if err := DeleteSnapshot(dir, id); err == nil || errors.Is(err, ErrSnapshotNotFound) {
			t.Fatalf("id %q was not rejected: %v", id, err)
		}
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("unrelated file touched: %v", err)
	}
}

func TestDeleteSnapshotRefusesDirectory(t *testing.T) {
	dir := t.TempDir()
	id := "20261226-120000-def456"
	if err := os.Mkdir(filepath.Join(dir, id+".json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSnapshot(dir, id); !errors.Is(err, ErrSnapshotNotFound) {
		t.Fatalf("DeleteSnapshot on a directory = %v, want ErrSnapshotNotFound", err)
	}
}

func TestDeleteSnapshotWithoutDirectory(t *testing.T) {
	if err := DeleteSnapshot("", "20261226-120000-abc123"); !errors.Is(err, ErrSnapshotDirUnavailable) {
		t.Fatalf("empty dir = %v, want ErrSnapshotDirUnavailable", err)
	}
}
