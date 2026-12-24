package main

import (
	"os"
	"path/filepath"
	"testing"

	"homelab-agent/internal/quickstart"
)

// writeQuickstartProfiles drops a profile file with one named device.
func writeQuickstartProfiles(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "device-profiles.json")
	body := `{"version":3,"records":{
  "mac:02:00:00:00:00:01":{"alias":"Router Name"},
  "mac:02:00:00:00:00:02":{"alias":"Second"}
}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestClientAliasPrefersConsoleAliasThenQuickstart(t *testing.T) {
	a := &Agent{clients: agentClientIdentity{
		aliases:         map[string]string{"02:00:00:00:00:01": "Console Name"},
		quickstartNames: quickstart.New(writeQuickstartProfiles(t)),
	}}
	if got := a.clientAliasLocked("02:00:00:00:00:01"); got != "Console Name" {
		t.Errorf("alias = %q, want the console alias to win", got)
	}
	if got := a.clientAliasLocked("02:00:00:00:00:02"); got != "Second" {
		t.Errorf("alias = %q, want the quickstart name", got)
	}
	if got := a.clientAliasLocked("02:00:00:00:00:03"); got != "" {
		t.Errorf("alias = %q, want empty for an unnamed device", got)
	}
}

func TestClientAliasWithoutQuickstartFile(t *testing.T) {
	a := &Agent{clients: agentClientIdentity{
		aliases:         map[string]string{},
		quickstartNames: quickstart.New(filepath.Join(t.TempDir(), "missing.json")),
	}}
	if got := a.clientAliasLocked("02:00:00:00:00:01"); got != "" {
		t.Errorf("alias = %q, want empty when the profile file is absent", got)
	}
}
