package quickstart

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const profilesFixture = `{"version":3,"records":{
  "mac:02:00:00:00:00:01":{"alias":"Living Room TV","brand":"Sony","category":"media"},
  "mac:02-00-00-00-00-02":{"alias":"Laptop","brand":"Apple","category":"computer"},
  "mac:02:00:00:00:00:03":{"alias":"","brand":"","category":""},
  "mac:02:00:00:00:00:04":{"alias":"02:00:00:00:00:04"}
}}`

func TestParseKeepsOnlyRealAliases(t *testing.T) {
	names, err := Parse([]byte(profilesFixture))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(names) != 2 {
		t.Fatalf("got %d names, want 2 (empty and MAC-copy aliases drop): %v", len(names), names)
	}
	if names["02:00:00:00:00:01"] != "Living Room TV" {
		t.Errorf("dashed record key not normalized: %v", names)
	}
	if names["02:00:00:00:00:02"] != "Laptop" {
		t.Errorf("dash-separated key not normalized: %v", names)
	}
}

func TestParseRejectsBrokenJSON(t *testing.T) {
	if _, err := Parse([]byte(`{"records":`)); err == nil {
		t.Fatal("expected an error for truncated JSON")
	}
}

func TestAliasFollowsFileChangesAndRemoval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "device-profiles.json")
	if err := os.WriteFile(path, []byte(profilesFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	src := New(path)
	if got := src.Alias("02:00:00:00:00:01"); got != "Living Room TV" {
		t.Fatalf("Alias = %q", got)
	}
	if got := src.Alias("02:00:00:00:00:09"); got != "" {
		t.Fatalf("unknown MAC Alias = %q, want empty", got)
	}

	// A rewritten file must be picked up despite the recheck throttle.
	updated := `{"version":3,"records":{"mac:02:00:00:00:00:01":{"alias":" renamed "}}}`
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.checked = time.Time{}
	src.mu.Unlock()
	if got := src.Alias("02:00:00:00:00:01"); got != "renamed" {
		t.Fatalf("Alias after rewrite = %q, want trimmed new name", got)
	}

	// Deleting the file clears the overlay instead of serving stale names.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.checked = time.Time{}
	src.mu.Unlock()
	if got := src.Alias("02:00:00:00:00:01"); got != "" {
		t.Fatalf("Alias after removal = %q, want empty", got)
	}
}

func TestAliasWithoutPathIsDisabled(t *testing.T) {
	if got := New("").Alias("02:00:00:00:00:01"); got != "" {
		t.Fatalf("Alias = %q, want empty", got)
	}
	var nilSrc *Source
	if got := nilSrc.Alias("02:00:00:00:00:01"); got != "" {
		t.Fatalf("nil source Alias = %q, want empty", got)
	}
}
