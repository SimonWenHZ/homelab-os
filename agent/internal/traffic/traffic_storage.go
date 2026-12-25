package traffic

import (
	"bufio"
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (tc *Collector) segmentFileFor(minUnix int64) string {
	t := time.Unix(minUnix, 0).In(cstZone)
	return filepath.Join(tc.SegDir, t.Format("20060102-15")+".ndjson")
}

// Append a single sealed minute bucket to its hourly segment file (~10-20 KB once per minute).
func (tc *Collector) AppendSealedBucket(bk *TrafficMinuteBucket) error {
	if err := os.MkdirAll(tc.SegDir, 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(bk)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	segPath := tc.segmentFileFor(bk.MinuteUnix)
	f, err := os.OpenFile(segPath, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	// Protect against half-written trailing line after a power cut by ensuring newline boundary
	if st, serr := f.Stat(); serr == nil && st.Size() > 0 {
		var last [1]byte
		if _, rerr := f.ReadAt(last[:], st.Size()-1); rerr == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	_, werr := f.Write(line)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if serr != nil {
		return serr
	}
	return cerr
}

func (tc *Collector) pruneOldSegments() {
	entries, err := os.ReadDir(tc.SegDir)
	if err != nil {
		return
	}
	cutoffHour := time.Now().Add(-25 * time.Hour).In(cstZone).Format("20060102-15")
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".ndjson") {
			continue
		}
		stem := strings.TrimSuffix(name, ".ndjson")
		if len(stem) == 11 && stem < cutoffHour {
			_ = os.Remove(filepath.Join(tc.SegDir, name))
		}
	}
}

func (tc *Collector) loadFromDisk() {
	cutoff := time.Now().Add(-24 * time.Hour).Truncate(time.Minute).Unix()
	loaded := 0

	// 1. Load append-only hourly segment files
	if entries, err := os.ReadDir(tc.SegDir); err == nil {
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".ndjson") {
				continue
			}
			f, err := os.Open(filepath.Join(tc.SegDir, e.Name()))
			if err != nil {
				continue
			}
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
			for sc.Scan() {
				var bk TrafficMinuteBucket
				if json.Unmarshal(sc.Bytes(), &bk) == nil && bk.MinuteUnix >= cutoff {
					bcp := bk
					if bk.MinuteUnix < time.Now().Truncate(time.Hour).Unix() {
						bcp = *FreezeMinute(&bk)
					}
					if prev, exists := tc.Sealed[bk.MinuteUnix]; exists {
						// Last writer wins for exact duplicate timestamps or merge cleanly if partial restart flush
						if bcp.ProxyDown+bcp.DirectDown >= prev.ProxyDown+prev.DirectDown {
							tc.Sealed[bk.MinuteUnix] = &bcp
						}
					} else {
						tc.Sealed[bk.MinuteUnix] = &bcp
						loaded++
					}
				}
			}
			_ = f.Close()
		}
	}

	// 2. One-time migration from legacy monolithic traffic-stats.json (if present and segments empty)
	if loaded == 0 {
		if b, err := os.ReadFile(tc.legacyPath); err == nil && len(b) > 0 {
			tc.migrateLegacy(b, cutoff)
		}
	}
	tc.pruneOldSegments()
	tc.loadGaps()
	stored := tc.loadHourlyArchiveLocked()
	for m := range tc.Sealed {
		h := m - m%3600
		if !stored[h] && !tc.LostHours[h] {
			tc.DirtyHours[h] = true
		}
	}
	tc.FlushDirtyHours()
}

func (tc *Collector) migrateLegacy(raw []byte, cutoff int64) {
	type legacyDim struct {
		Down       uint64 `json:"down"`
		Up         uint64 `json:"up"`
		Conns      int    `json:"conns"`
		Egress     string `json:"egress"`
		Rule       string `json:"rule"`
		IsProxy    bool   `json:"isProxy"`
		Extra      string `json:"extra"`
		ProxyBytes uint64 `json:"proxyBytes"`
		ProxyDown  uint64 `json:"proxyDown"`
		ProxyUp    uint64 `json:"proxyUp"`
		DirectDown uint64 `json:"directDown"`
		DirectUp   uint64 `json:"directUp"`
	}
	type legacyBucket struct {
		M    int64                            `json:"m"`
		PD   uint64                           `json:"pd"`
		PU   uint64                           `json:"pu"`
		DD   uint64                           `json:"dd"`
		DU   uint64                           `json:"du"`
		C    int                              `json:"c"`
		TCP  int                              `json:"tcp"`
		UDP  int                              `json:"udp"`
		Dom  map[string]*legacyDim            `json:"dom"`
		Cli  map[string]*legacyDim            `json:"cli"`
		Prx  map[string]*legacyDim            `json:"prx"`
		Rul  map[string]*legacyDim            `json:"rul"`
		Dip  map[string]*legacyDim            `json:"dip"`
		CDom map[string]map[string]*legacyDim `json:"cdom"`
		CPrx map[string]map[string]*legacyDim `json:"cprx"`
		PDom map[string]map[string]*legacyDim `json:"pdom"`
	}
	var saved struct {
		Buckets []*legacyBucket `json:"buckets"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return
	}
	migrated := 0
	for _, lb := range saved.Buckets {
		if lb == nil || lb.M < cutoff {
			continue
		}
		bk := NewActiveBucket(lb.M)
		bk.ProxyDown = lb.PD
		bk.ProxyUp = lb.PU
		bk.DirectDown = lb.DD
		bk.DirectUp = lb.DU
		bk.Conns = uint32(lb.C)
		bk.TCPConns = uint32(lb.TCP)
		bk.UDPConns = uint32(lb.UDP)
		for k, v := range lb.Dom {
			bk.Domains[k] = &DomainBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), Egress: v.Egress, Rule: v.Rule, IsProxy: v.IsProxy}
		}
		for k, v := range lb.Cli {
			pD, pU, dD, dU := v.ProxyDown, v.ProxyUp, v.DirectDown, v.DirectUp
			if pD == 0 && pU == 0 && dD == 0 && dU == 0 && (v.Down+v.Up) > 0 {
				all := v.Down + v.Up
				pt := v.ProxyBytes
				if pt > all {
					pt = all
				}
				r := float64(pt) / float64(all)
				pD = uint64(float64(v.Down) * r)
				pU = uint64(float64(v.Up) * r)
				dD = v.Down - pD
				dU = v.Up - pU
			}
			bk.Clients[k] = &ClientBucketStat{ProxyDown: pD, ProxyUp: pU, DirectDown: dD, DirectUp: dU, Conns: uint32(v.Conns)}
		}
		for k, v := range lb.Prx {
			bk.Proxies[k] = &ProxyBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), IsProxy: v.IsProxy, Chain: v.Extra}
		}
		for k, v := range lb.Rul {
			bk.Rules[k] = &RuleBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), Egress: v.Egress, IsProxy: v.IsProxy}
		}
		for k, v := range lb.Dip {
			bk.DstIPs[k] = &DstIPBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), Egress: v.Egress, Host: v.Extra, Proto: v.Rule, IsProxy: v.IsProxy}
		}
		for ck, dm := range lb.CDom {
			nm := make(map[string]*DomainBucketStat, len(dm))
			for k, v := range dm {
				nm[k] = &DomainBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), Egress: v.Egress, Rule: v.Rule, IsProxy: v.IsProxy}
			}
			bk.ClientDomains[ck] = nm
		}
		for ck, pm := range lb.CPrx {
			nm := make(map[string]*ProxyBucketStat, len(pm))
			for k, v := range pm {
				nm[k] = &ProxyBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), IsProxy: v.IsProxy, Chain: v.Extra}
			}
			bk.ClientProxies[ck] = nm
		}
		for pk, dm := range lb.PDom {
			nm := make(map[string]*DomainBucketStat, len(dm))
			for k, v := range dm {
				nm[k] = &DomainBucketStat{Down: v.Down, Up: v.Up, Conns: uint32(v.Conns), Egress: v.Egress, Rule: v.Rule, IsProxy: v.IsProxy}
			}
			bk.ProxyDomains[pk] = nm
		}
		compactBucket(bk)
		tc.Sealed[bk.MinuteUnix] = bk
		if err := tc.AppendSealedBucket(bk); err == nil {
			migrated++
		}
	}
	if migrated > 0 {
		log.Printf("migrated %d legacy traffic buckets to hourly append-only segments", migrated)
		_ = os.Remove(tc.legacyPath)
	}
}

// Keep retry work bounded even if the NVMe blocks for hours. Never hold
// the collector lock while calling fsync or encoding the archive.
const maxPendingMinutes = 120

func (tc *Collector) Queue(pending []*TrafficMinuteBucket, b *TrafficMinuteBucket) {
	tc.PendingSeal = pending
	tc.QueueMinuteLocked(b)
}

func (tc *Collector) QueueMinuteLocked(b *TrafficMinuteBucket) {
	if len(tc.PendingSeal) >= maxPendingMinutes {
		copy(tc.PendingSeal, tc.PendingSeal[1:])
		tc.PendingSeal = tc.PendingSeal[:maxPendingMinutes-1]
	}
	tc.PendingSeal = append(tc.PendingSeal, b)
	tc.notifyLocked()
}

func (tc *Collector) FlushPendingSealed() bool {
	tc.syncIn()
	tc.Mu.Lock()
	batch := tc.PendingSeal
	tc.PendingSeal = nil
	onSeal := tc.OnSeal
	tc.notifyLocked()
	tc.Mu.Unlock()

	var segmentErr string
	for i, bk := range batch {
		if tc.sqliteOnly {
			if onSeal != nil {
				if err := onSeal(bk); err != nil {
					segmentErr = err.Error()
					tc.Mu.Lock()
					if tc.sealFailMin == bk.MinuteUnix {
						tc.sealFailCount++
					} else {
						tc.sealFailMin = bk.MinuteUnix
						tc.sealFailCount = 1
					}
					poison := tc.sealFailCount >= 5 || strings.Contains(segmentErr, "CONSTRAINT") || strings.Contains(segmentErr, "constraint")
					if poison {
						log.Printf("traffic sqlite: dropping poison minute bucket %d after %d failures: %s", bk.MinuteUnix, tc.sealFailCount, segmentErr)
						tc.sealFailMin = 0
						tc.sealFailCount = 0
						segmentErr = ""
						tc.Mu.Unlock()
						continue
					}
					pending := append(batch[i:], tc.PendingSeal...)
					tc.PendingSeal = append([]*TrafficMinuteBucket(nil), pending[max(0, len(pending)-maxPendingMinutes):]...)
					tc.notifyLocked()
					tc.Mu.Unlock()
					break
				}
				tc.Mu.Lock()
				if tc.sealFailMin == bk.MinuteUnix {
					tc.sealFailMin = 0
					tc.sealFailCount = 0
				}
				tc.Mu.Unlock()
			}
			continue
		}
		if err := tc.AppendSealedBucket(bk); err != nil {
			// One failed write is enough to stop the batch. Don't issue
			// another 119 writes to a full or read-only filesystem.
			segmentErr = err.Error()
			tc.Mu.Lock()
			pending := append(batch[i:], tc.PendingSeal...)
			tc.PendingSeal = append([]*TrafficMinuteBucket(nil), pending[max(0, len(pending)-maxPendingMinutes):]...)
			tc.notifyLocked()
			tc.Mu.Unlock()
			break
		}
		if onSeal != nil {
			if err := onSeal(bk); err != nil {
				log.Printf("traffic sqlite mirror minute %d failed: %v", bk.MinuteUnix, err)
			}
		}
	}
	if len(batch) > 0 {
		tc.Mu.Lock()
		changed := tc.SegmentErr != segmentErr
		tc.SegmentErr = segmentErr
		tc.notifyLocked()
		tc.Mu.Unlock()
		if changed && segmentErr != "" {
			log.Printf("traffic persistence: %s, backing off", segmentErr)
		}
		if segmentErr == "" && !tc.sqliteOnly {
			tc.pruneOldSegments()
		}
	}
	tc.FlushWanSeries()
	return tc.FlushDirtyHours() && segmentErr == ""
}

func NextFlushDelay(previous time.Duration, ok bool) time.Duration {
	if ok {
		return 10 * time.Second
	}
	return min(5*time.Minute, previous*2)
}

func (tc *Collector) FlushLoop(ctx context.Context) {
	delay := 10 * time.Second
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			delay = NextFlushDelay(delay, tc.FlushPendingSealed())
			timer.Reset(delay)
		}
	}
}
