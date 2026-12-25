package traffic

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"
)

type ClientTimelineSlot struct {
	DomainsTruncated bool               `json:"domainsTruncated"`
	Ts               int64              `json:"ts"`
	Label            string             `json:"label"`
	Granularity      string             `json:"granularity"` // minute | hour
	DownBytes        uint64             `json:"downBytes"`
	UpBytes          uint64             `json:"upBytes"`
	ProxyBytes       uint64             `json:"proxyBytes"`
	DirectBytes      uint64             `json:"directBytes"`
	Conns            uint32             `json:"conns"`
	Domains          []HourlyDomainStat `json:"domains"`
}

// QueryClientTimeline returns chronological per-minute (24h) or per-hour (7d/30d/90d) domain visit slots for a device.
func (tc *Collector) QueryClientTimeline(mac, ip, window, q string, ipMac, macV4 map[string]string, from, to int64) []ClientTimelineSlot {
	slots, _, _ := tc.ClientTimeline(context.Background(), mac, ip, window, q, ipMac, macV4, from, to)
	return slots
}

func (tc *Collector) ClientTimeline(ctx context.Context,
	mac, ip, windowStr, queryFilter string,
	ipToMac map[string]string,
	macToIPv4 map[string]string,
	fromUnix, toUnix int64,
) ([]ClientTimelineSlot, bool, error) {
	tc.syncIn()
	_, matchKeys := buildDeviceMatchKeys(ip, mac, ipToMac, macToIPv4)
	q := strings.ToLower(strings.TrimSpace(queryFilter))
	now := time.Now()
	if windowStr == "24h" || windowStr == "6h" || windowStr == "1h" {
		return tc.clientTimelineMinutes(ctx, windowStr, q, matchKeys, now, fromUnix, toUnix)
	}
	return tc.clientTimelineHours(ctx, windowStr, q, matchKeys, now, fromUnix, toUnix)
}

func (tc *Collector) clientTimelineMinutes(ctx context.Context, windowStr, q string, matchKeys map[string]bool, now time.Time, fromUnix, toUnix int64) ([]ClientTimelineSlot, bool, error) {
	dur := 24 * time.Hour
	if windowStr == "6h" {
		dur = 6 * time.Hour
	} else if windowStr == "1h" {
		dur = 1 * time.Hour
	}
	startUnix := tc.clampWindowStart(now.Add(-dur).Truncate(time.Minute).Unix(), now.Unix())
	hasRange := fromUnix > 0 && toUnix > fromUnix

	tc.Mu.RLock()
	bks := make([]*TrafficMinuteBucket, 0, len(tc.Sealed)+1)
	for mUnix, bk := range tc.Sealed {
		if (hasRange && mUnix >= fromUnix && mUnix < toUnix) || (!hasRange && mUnix >= startUnix) {
			bks = append(bks, bk)
		}
	}
	if tc.Current != nil {
		if (hasRange && tc.Current.MinuteUnix >= fromUnix && tc.Current.MinuteUnix < toUnix) || (!hasRange && tc.Current.MinuteUnix >= startUnix) {
			bks = append(bks, cloneBucket(tc.Current))
		}
	}
	tc.Mu.RUnlock()

	sort.Slice(bks, func(i, j int) bool { return bks[i].MinuteUnix > bks[j].MinuteUnix })

	remaining := historyLabelBudget
	slots := make([]ClientTimelineSlot, 0, 120)
	var view minuteView
	for _, bk := range bks {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		bk = view.read(bk, matchKeys, "", false)
		slot, ok := buildMinuteTimelineSlot(bk, matchKeys, q)
		if !ok {
			continue
		}
		for _, d := range slot.Domains {
			remaining -= d.labelBytes()
		}
		if remaining < 0 {
			return nil, false, ErrHistoryBudget
		}
		slots = append(slots, slot)
		if len(slots) > 180 {
			return slots[:180], true, nil
		}
	}
	return slots, false, ctx.Err()
}

func buildMinuteTimelineSlot(bk *TrafficMinuteBucket, matchKeys map[string]bool, q string) (ClientTimelineSlot, bool) {
	var downB, upB, pB, dB uint64
	var conns uint32
	truncated := false
	domMap := make(map[string]*HourlyDomainStat)
	for ck, cs := range bk.Clients {
		if !matchKeys[ck] {
			continue
		}
		truncated = truncated || cs.DomainsTruncated
		downB += cs.ProxyDown + cs.DirectDown
		upB += cs.ProxyUp + cs.DirectUp
		pB += cs.ProxyDown + cs.ProxyUp
		dB += cs.DirectDown + cs.DirectUp
		conns += cs.Conns
	}
	for ck, dm := range bk.ClientDomains {
		if !matchKeys[ck] {
			continue
		}
		for host, ds := range dm {
			if q != "" && !strings.Contains(strings.ToLower(host), q) {
				continue
			}
			ent, ok := domMap[host]
			if !ok {
				ent = &HourlyDomainStat{Host: host, Egress: ds.Egress, Rule: ds.Rule, IsProxy: ds.IsProxy}
				domMap[host] = ent
			}
			ent.Down += ds.Down
			ent.Up += ds.Up
			ent.Conns += ds.Conns
		}
	}
	if (q != "" && len(domMap) == 0) || (downB+upB == 0 && len(domMap) == 0) {
		return ClientTimelineSlot{}, false
	}
	doms := sortTopHourlyDomains(domMap, 10)
	return ClientTimelineSlot{
		Ts:               bk.MinuteUnix,
		Label:            time.Unix(bk.MinuteUnix, 0).In(cstZone).Format("01-02 15:04"),
		Granularity:      "minute",
		DownBytes:        downB,
		UpBytes:          upB,
		ProxyBytes:       pB,
		DirectBytes:      dB,
		Conns:            conns,
		Domains:          doms,
		DomainsTruncated: truncated || len(domMap) > len(doms),
	}, true
}

func (tc *Collector) clientTimelineHours(ctx context.Context, windowStr, q string, matchKeys map[string]bool, now time.Time, fromUnix, toUnix int64) ([]ClientTimelineSlot, bool, error) {
	days := 7
	if windowStr == "30d" {
		days = 30
	} else if windowStr == "90d" {
		days = 90
	}
	curHourUnix := now.Truncate(time.Hour).Unix()
	startUnix := tc.clampWindowStart(now.Add(-time.Duration(days)*24*time.Hour).Truncate(time.Hour).Unix(), now.Unix())
	hasRange := fromUnix > 0 && toUnix > fromUnix

	hours, hotSince, _ := tc.snapshotHotHours(startUnix, curHourUnix, hasRange, fromUnix, toUnix)
	endUnix := curHourUnix + 3600
	if hasRange {
		startUnix = fromUnix
		endUnix = toUnix
	}

	remaining := historyLabelBudget
	slots := make([]ClientTimelineSlot, 0, 120)
	var lastDay string
	for hr, err := range tc.ArchivedHours(ctx, hours, startUnix, endUnix, hotSince) {
		if err != nil {
			return nil, false, err
		}
		// Disk records within a day are in ascending order. Finish the day
		// containing the cutoff before selecting the newest 240 slots.
		day := time.Unix(hr.HourUnix, 0).In(cstZone).Format("2006-01-02")
		if len(slots) > 240 && day != lastDay {
			break
		}
		lastDay = day
		slot, ok := buildHourTimelineSlot(hr, matchKeys, q)
		if !ok {
			continue
		}
		for _, d := range slot.Domains {
			remaining -= d.labelBytes()
		}
		if remaining < 0 {
			return nil, false, ErrHistoryBudget
		}
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i].Ts > slots[j].Ts })
	if len(slots) > 240 {
		return slots[:240], true, ctx.Err()
	}
	return slots, false, ctx.Err()
}

func buildHourTimelineSlot(hr *HourlyTrafficRollup, matchKeys map[string]bool, q string) (ClientTimelineSlot, bool) {
	var downB, upB, pB, dB uint64
	var conns uint32
	truncated := false
	domMap := make(map[string]*HourlyDomainStat)
	for ck, cl := range hr.Clients {
		if !matchKeys[ck] {
			continue
		}
		truncated = truncated || cl.DomainsTruncated
		downB += cl.ProxyDown + cl.DirectDown
		upB += cl.ProxyUp + cl.DirectUp
		pB += cl.ProxyDown + cl.ProxyUp
		dB += cl.DirectDown + cl.DirectUp
		conns += cl.Conns
		for _, d := range cl.TopDomains {
			if q != "" && !strings.Contains(strings.ToLower(d.Host), q) {
				continue
			}
			ent, ok := domMap[d.Host]
			if !ok {
				cp := d
				domMap[d.Host] = &cp
			} else {
				ent.Down += d.Down
				ent.Up += d.Up
				ent.Conns += d.Conns
			}
		}
	}
	if (q != "" && len(domMap) == 0) || (downB+upB == 0 && len(domMap) == 0) {
		return ClientTimelineSlot{}, false
	}
	doms := sortTopHourlyDomains(domMap, 12)
	return ClientTimelineSlot{
		Ts:               hr.HourUnix,
		Label:            time.Unix(hr.HourUnix, 0).In(cstZone).Format("01-02 15:00"),
		Granularity:      "hour",
		DownBytes:        downB,
		UpBytes:          upB,
		ProxyBytes:       pB,
		DirectBytes:      dB,
		Conns:            conns,
		Domains:          doms,
		DomainsTruncated: truncated || len(domMap) > len(doms),
	}, true
}

func sortTopHourlyDomains(domMap map[string]*HourlyDomainStat, limit int) []HourlyDomainStat {
	doms := make([]HourlyDomainStat, 0, len(domMap))
	for _, v := range domMap {
		doms = append(doms, *v)
	}
	sort.Slice(doms, func(i, j int) bool { return (doms[i].Down + doms[i].Up) > (doms[j].Down + doms[j].Up) })
	if len(doms) > limit {
		doms = slices.Clone(doms[:limit])
	}
	return doms
}
