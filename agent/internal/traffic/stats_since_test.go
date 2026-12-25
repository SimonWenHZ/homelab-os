package traffic

import (
	"testing"
	"time"

	"homelab-agent/internal/config"
)

// A pinned counting start clips a window that would otherwise reach back past
// it, and an unset pin leaves the window untouched.
func TestStatsSinceClipsWindow(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	since := now.Add(-90 * time.Minute)
	site := config.Default()
	site.TrafficStatsSince = since.Format(time.RFC3339)
	tc := &Collector{SiteFn: func() *config.SiteConfig { return site }}

	got := tc.clampWindowStart(now.Add(-24*time.Hour).Unix(), now.Unix())
	if got != since.Unix() {
		t.Fatalf("window start not clamped: got %d want %d", got, since.Unix())
	}

	loose := config.Default()
	tc2 := &Collector{SiteFn: func() *config.SiteConfig { return loose }}
	raw := now.Add(-24 * time.Hour).Unix()
	if got := tc2.clampWindowStart(raw, now.Unix()); got != raw {
		t.Fatalf("unset pin changed the window: got %d want %d", got, raw)
	}
}

// A future pin reads as an empty window instead of a negative one, and a broken
// timestamp must not blank the panel.
func TestStatsSinceEdgeCases(t *testing.T) {
	now := time.Now().Truncate(time.Minute)
	future := config.Default()
	future.TrafficStatsSince = now.Add(2 * time.Hour).Format(time.RFC3339)
	tc := &Collector{SiteFn: func() *config.SiteConfig { return future }}
	if got := tc.clampWindowStart(now.Add(-24*time.Hour).Unix(), now.Unix()); got != now.Unix() {
		t.Fatalf("future pin should clamp to now: got %d", got)
	}

	broken := config.Default()
	broken.TrafficStatsSince = "2026-13-45 99:99"
	tc2 := &Collector{SiteFn: func() *config.SiteConfig { return broken }}
	raw := now.Add(-24 * time.Hour).Unix()
	if got := tc2.clampWindowStart(raw, now.Unix()); got != raw {
		t.Fatalf("broken pin should be ignored: got %d want %d", got, raw)
	}
}
