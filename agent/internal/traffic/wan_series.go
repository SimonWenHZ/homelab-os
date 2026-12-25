package traffic

import (
	"bufio"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// wanMinute is the line-counter delta booked for a single minute. The line
// numbers are kept on their own file instead of riding along with the minute
// buckets: buckets are rebuilt from the per-client rows in SQLite after a
// restart, and those rows only describe attribution, never the interface
// counters. Without this file every restart would truncate the 24h line total
// to "since the service started".
type wanMinute struct {
	Minute int64  `json:"m"`
	Down   uint64 `json:"d,omitempty"`
	Up     uint64 `json:"u,omitempty"`
}

// wanSeriesRetention keeps enough history for a rolling 24h window plus slack.
const wanSeriesRetention = 30 * time.Hour

func (tc *Collector) wanSeriesFile() string {
	if tc.WanSeriesPath != "" {
		return tc.WanSeriesPath
	}
	if tc.SegDir == "" {
		return ""
	}
	return filepath.Join(tc.SegDir, "wan-series.ndjson")
}

// LoadWanSeries restores the retained line deltas. Call once at startup.
func (tc *Collector) LoadWanSeries() {
	path := tc.wanSeriesFile()
	if path == "" {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	series := make(map[int64]*wanMinute, 2048)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m wanMinute
		if json.Unmarshal([]byte(line), &m) != nil || m.Minute <= 0 {
			continue
		}
		cur := series[m.Minute]
		if cur == nil {
			cur = &wanMinute{Minute: m.Minute}
			series[m.Minute] = cur
		}
		cur.Down += m.Down
		cur.Up += m.Up
	}
	cutoff := time.Now().Add(-wanSeriesRetention).Unix()
	for k := range series {
		if k < cutoff {
			delete(series, k)
		}
	}
	tc.Mu.Lock()
	tc.wanSeries = series
	tc.Mu.Unlock()
	if len(series) > 0 {
		log.Printf("wan series: restored %d minutes", len(series))
	}
}

// recordWANSeriesLocked books one sample's line delta. Caller holds Mu.
func (tc *Collector) recordWANSeriesLocked(minute int64, down, up uint64) {
	if minute <= 0 || (down == 0 && up == 0) {
		return
	}
	if tc.wanSeries == nil {
		tc.wanSeries = make(map[int64]*wanMinute, 2048)
	}
	cur := tc.wanSeries[minute]
	if cur == nil {
		cur = &wanMinute{Minute: minute}
		tc.wanSeries[minute] = cur
	}
	cur.Down += down
	cur.Up += up
	tc.wanPending = append(tc.wanPending, wanMinute{Minute: minute, Down: down, Up: up})
	// Bound the in-memory write buffer when the disk is slow or full.
	if len(tc.wanPending) > 4000 {
		tc.wanPending = append([]wanMinute(nil), tc.wanPending[len(tc.wanPending)-2000:]...)
	}
}

// wanTotalsLocked sums the line deltas in [startUnix, endUnix]. Caller holds Mu.
func (tc *Collector) wanTotalsLocked(startUnix, endUnix int64) (down, up uint64) {
	for minute, m := range tc.wanSeries {
		if m == nil || minute < startUnix || minute > endUnix {
			continue
		}
		down += m.Down
		up += m.Up
	}
	return down, up
}

// WanTotalsLocked exposes wanTotalsLocked to the agent layer that already holds
// the collector lock while assembling the 24h totals.
func (tc *Collector) WanTotalsLocked(startUnix, endUnix int64) (uint64, uint64) {
	return tc.wanTotalsLocked(startUnix, endUnix)
}

// FlushWanSeries appends the buffered line deltas and prunes expired minutes.
func (tc *Collector) FlushWanSeries() {
	tc.Mu.Lock()
	pending := tc.wanPending
	tc.wanPending = nil
	cutoff := time.Now().Add(-wanSeriesRetention).Unix()
	for k := range tc.wanSeries {
		if k < cutoff {
			delete(tc.wanSeries, k)
		}
	}
	rewrite := tc.wanFileAt.IsZero() || time.Since(tc.wanFileAt) > 6*time.Hour
	if rewrite {
		tc.wanFileAt = time.Now()
	}
	var snapshot []wanMinute
	if rewrite {
		snapshot = make([]wanMinute, 0, len(tc.wanSeries))
		for _, m := range tc.wanSeries {
			snapshot = append(snapshot, *m)
		}
	}
	tc.Mu.Unlock()
	if len(pending) == 0 && !rewrite {
		return
	}

	path := tc.wanSeriesFile()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if rewrite {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		log.Printf("wan series: open %s: %v", path, err)
		return
	}
	w := bufio.NewWriter(f)
	write := func(m wanMinute) {
		b, err := json.Marshal(m)
		if err != nil {
			return
		}
		_, _ = w.Write(b)
		_ = w.WriteByte('\n')
	}
	if rewrite {
		// The snapshot already carries every buffered minute, so appending the
		// pending batch too would double-count it.
		for _, m := range snapshot {
			write(m)
		}
	} else {
		for _, m := range pending {
			write(m)
		}
	}
	ferr := w.Flush()
	if ferr == nil {
		ferr = f.Sync()
	}
	if cerr := f.Close(); ferr == nil {
		ferr = cerr
	}
	if ferr != nil {
		log.Printf("wan series: write %s: %v", path, ferr)
	}
}
