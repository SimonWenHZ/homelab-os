package traffic

import (
	"testing"
	"time"
)

func wanSample(down, up uint64) PollDeps {
	return PollDeps{ReadWANCounters: func() (uint64, uint64, bool) { return down, up, true }}
}

// The 24h line total must survive an agent restart; without the persisted
// series every restart would truncate it to "since start".
func TestWanSeriesSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	minute := time.Now().Truncate(time.Minute).Unix()

	tc := NewCollectorWithMode(dir, true)
	tc.Mu.Lock()
	tc.Current = NewActiveBucket(minute)
	tc.recordWANCountersLocked(wanSample(1_000, 100), false, false) // baseline only
	tc.recordWANCountersLocked(wanSample(5_000, 400), false, false) // books 4000/300
	tc.Mu.Unlock()
	tc.FlushWanSeries()

	restored := NewCollectorWithMode(dir, true)
	restored.LoadWanSeries()
	restored.Mu.RLock()
	down, up := restored.wanTotalsLocked(minute-60, minute+60)
	restored.Mu.RUnlock()
	if down != 4_000 || up != 300 {
		t.Fatalf("wan series not restored: down=%d up=%d", down, up)
	}
}

// A counter reset (reboot) must only re-baseline, never book a spike.
func TestWanSeriesIgnoresCounterReset(t *testing.T) {
	dir := t.TempDir()
	minute := time.Now().Truncate(time.Minute).Unix()

	tc := NewCollectorWithMode(dir, true)
	tc.Mu.Lock()
	tc.Current = NewActiveBucket(minute)
	tc.recordWANCountersLocked(wanSample(9_000_000, 900_000), false, false)
	tc.recordWANCountersLocked(wanSample(200, 20), false, false) // counters went backwards
	down, up := tc.wanTotalsLocked(minute-60, minute+60)
	tc.Mu.Unlock()
	if down != 0 || up != 0 {
		t.Fatalf("counter reset booked traffic: down=%d up=%d", down, up)
	}
}
