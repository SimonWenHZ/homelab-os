package traffic

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

var ErrHistoryBudget = errors.New("历史数据量过大，请缩短查询时段")

// Charge retained strings and estimated map, struct and ranking overhead
// per distinct key. Repeated hours with the same key only update counters.
const (
	historyRankBudget  = 32 << 20
	historyLabelBudget = 4 << 20
)

func (d HourlyDomainStat) labelBytes() int {
	return len(d.Host) + len(d.Egress) + len(d.Rule)
}

func buildDeviceMatchKeys(clientFilter, macFilter string, ipToMac, macToIPv4 map[string]string) (string, map[string]bool) {
	targetMAC := strings.ToUpper(strings.TrimSpace(macFilter))
	if targetMAC == "" && clientFilter != "" {
		if m, ok := ipToMac[clientFilter]; ok {
			targetMAC = m
		}
	}
	matchKeys := make(map[string]bool)
	if clientFilter != "" {
		matchKeys[clientFilter] = true
	}
	if targetMAC != "" {
		matchKeys[targetMAC] = true
		for ip, m := range ipToMac {
			if m == targetMAC {
				matchKeys[ip] = true
			}
		}
		if v4, ok := macToIPv4[targetMAC]; ok && v4 != "" {
			matchKeys[v4] = true
		}
	}
	return targetMAC, matchKeys
}

func (tc *Collector) snapshotHotHours(startUnix, curHourUnix int64, hasRange bool, fromUnix, toUnix int64) ([]*HourlyTrafficRollup, int64, uint64) {
	tc.Mu.RLock()
	ver := tc.Version
	hotSince := tc.HotSince
	hours := make([]*HourlyTrafficRollup, 0, len(tc.Hourly)+1)
	for hUnix, hr := range tc.Hourly {
		if hasRange {
			if hUnix >= fromUnix && hUnix < toUnix && hUnix < curHourUnix {
				hours = append(hours, hr)
			}
		} else if hUnix >= startUnix && hUnix < curHourUnix {
			hours = append(hours, hr)
		}
	}
	// Include live current hour from minute buckets so today's traffic is 100% up-to-date
	curHourBks := make([]*TrafficMinuteBucket, 0, 60)
	if !hasRange || (curHourUnix >= fromUnix && curHourUnix < toUnix) {
		for mUnix, bk := range tc.Sealed {
			if mUnix >= curHourUnix {
				curHourBks = append(curHourBks, bk)
			}
		}
		if tc.Current != nil && tc.Current.MinuteUnix >= curHourUnix {
			curHourBks = append(curHourBks, cloneBucket(tc.Current))
		}
	}
	tc.Mu.RUnlock()

	if len(curHourBks) > 0 {
		hours = append(hours, buildHourlyRollup(curHourUnix, curHourBks))
	}
	return hours, hotSince, ver
}

type longWindowTrendSlot struct {
	proxyDown, proxyUp, directDown, directUp uint64
	conns                                    uint32
}

type longWindowAcc struct {
	proxyFilter       string
	deviceRequested   bool
	deviceMatchKeys   map[string]bool
	stepSec           int64
	totalProxyDown    uint64
	totalProxyUp      uint64
	totalDirectDown   uint64
	totalDirectUp     uint64
	totalConns        uint32
	tcpConns          uint32
	udpConns          uint32
	minSeenUnix       int64
	maxSeenUnix       int64
	matchedHours      int
	domainAgg         map[string]*DomainBucketStat
	clientAgg         map[string]*ClientBucketStat
	proxyAgg          map[string]*ProxyBucketStat
	ruleAgg           map[string]*DomainBucketStat
	regions           CountryStats
	domainsTruncated  bool
	legacyProxyTotals bool
	unknownDirection  map[string]uint64
	trendMap          map[int64]*longWindowTrendSlot
	remaining         int
}

func newLongWindowAcc(proxyFilter string, deviceRequested bool, deviceMatchKeys map[string]bool, stepSec int64) *longWindowAcc {
	return &longWindowAcc{
		proxyFilter:      proxyFilter,
		deviceRequested:  deviceRequested,
		deviceMatchKeys:  deviceMatchKeys,
		stepSec:          stepSec,
		domainAgg:        make(map[string]*DomainBucketStat, 64),
		clientAgg:        make(map[string]*ClientBucketStat, 32),
		proxyAgg:         make(map[string]*ProxyBucketStat, 16),
		ruleAgg:          make(map[string]*DomainBucketStat, 32),
		unknownDirection: make(map[string]uint64),
		trendMap:         make(map[int64]*longWindowTrendSlot),
		remaining:        historyRankBudget,
	}
}

func (a *longWindowAcc) mergeDomains(domains []HourlyDomainStat) bool {
	for _, d := range domains {
		if a.proxyFilter != "" && d.Egress != a.proxyFilter {
			continue
		}
		da := a.domainAgg[d.Host]
		if da == nil {
			a.remaining -= 256 + d.labelBytes()
			if a.remaining < 0 {
				return false
			}
			da = &DomainBucketStat{Egress: d.Egress, Rule: d.Rule, IsProxy: d.IsProxy}
			a.domainAgg[d.Host] = da
		}
		da.Down += d.Down
		da.Up += d.Up
		da.Conns += d.Conns
		if d.Rule != "" {
			ra := a.ruleAgg[d.Rule]
			if ra == nil {
				a.remaining -= 256 + len(d.Rule)
				if a.remaining < 0 {
					return false
				}
				ra = &DomainBucketStat{IsProxy: d.IsProxy}
				a.ruleAgg[d.Rule] = ra
			}
			ra.Down += d.Down
			ra.Up += d.Up
			ra.Conns += d.Conns
		}
	}
	return true
}

func (a *longWindowAcc) mergeProxies(cl HourlyClientRollup) bool {
	add := func(eg string, ps HourlyProxyStat) bool {
		pa := a.proxyAgg[eg]
		if pa == nil {
			a.remaining -= 320 + len(eg)
			if a.remaining < 0 {
				return false
			}
			pa = &ProxyBucketStat{IsProxy: eg != "DIRECT" && eg != "REJECT" && eg != "REJECT-DROP"}
			a.proxyAgg[eg] = pa
		}
		pa.Down += ps.Down
		pa.Up += ps.Up
		pa.Conns += ps.Conns
		return true
	}
	if cl.ProxyStats != nil {
		for eg, v := range cl.ProxyStats {
			if !add(eg, v) {
				return false
			}
		}
		return true
	}
	legacy := cl.TopProxies
	if legacy == nil {
		legacy = cl.LegacyProxies
	}
	for eg, b := range legacy {
		a.legacyProxyTotals = true
		if !add(eg, HourlyProxyStat{}) {
			return false
		}
		a.unknownDirection[eg] += b
	}
	return true
}

func (a *longWindowAcc) ingestHour(hr *HourlyTrafficRollup) bool {
	if a.minSeenUnix == 0 || hr.HourUnix < a.minSeenUnix {
		a.minSeenUnix = hr.HourUnix
	}
	if hr.HourUnix > a.maxSeenUnix {
		a.maxSeenUnix = hr.HourUnix
	}
	a.matchedHours++

	slotKey := hr.HourUnix - (hr.HourUnix % a.stepSec)
	ts, ok := a.trendMap[slotKey]
	if !ok {
		ts = &longWindowTrendSlot{}
		a.trendMap[slotKey] = ts
	}

	if a.deviceRequested {
		for ck, cl := range hr.Clients {
			if !a.deviceMatchKeys[ck] {
				continue
			}
			a.totalProxyDown += cl.ProxyDown
			a.totalProxyUp += cl.ProxyUp
			a.totalDirectDown += cl.DirectDown
			a.totalDirectUp += cl.DirectUp
			a.totalConns += cl.Conns
			a.tcpConns += cl.TCPConns
			a.udpConns += cl.UDPConns
			a.domainsTruncated = a.domainsTruncated || cl.DomainsTruncated
			ts.proxyDown += cl.ProxyDown
			ts.proxyUp += cl.ProxyUp
			ts.directDown += cl.DirectDown
			ts.directUp += cl.DirectUp
			ts.conns += cl.Conns

			if !a.mergeDomains(cl.TopDomains) || !a.mergeProxies(cl) {
				return false
			}
		}
		return true
	}

	a.totalProxyDown += hr.ProxyDown
	a.totalProxyUp += hr.ProxyUp
	a.totalDirectDown += hr.DirectDown
	a.totalDirectUp += hr.DirectUp
	a.totalConns += hr.Conns
	a.domainsTruncated = a.domainsTruncated || hr.DomainsTruncated
	a.tcpConns += hr.TCPConns
	a.udpConns += hr.UDPConns
	if a.proxyFilter == "" {
		a.regions.merge(hr.Countries)
	}
	ts.proxyDown += hr.ProxyDown
	ts.proxyUp += hr.ProxyUp
	ts.directDown += hr.DirectDown
	ts.directUp += hr.DirectUp
	ts.conns += hr.Conns

	if !a.mergeDomains(hr.TopDomains) {
		return false
	}
	for ck, cl := range hr.Clients {
		ca, ok := a.clientAgg[ck]
		if !ok {
			a.remaining -= 320 + len(ck)
			if a.remaining < 0 {
				return false
			}
			ca = &ClientBucketStat{}
			a.clientAgg[ck] = ca
		}
		ca.ProxyDown += cl.ProxyDown
		ca.ProxyUp += cl.ProxyUp
		ca.DirectDown += cl.DirectDown
		ca.DirectUp += cl.DirectUp
		ca.Conns += cl.Conns
		if !a.mergeProxies(cl) {
			return false
		}
	}
	return true
}

func (a *longWindowAcc) buildRankings(ipNames, macToIPv4 map[string]string) ([]TrafficRankRow, []TrafficRankRow, []TrafficRankRow, []TrafficRankRow, bool) {
	topDomains := make([]TrafficRankRow, 0, len(a.domainAgg))
	for host, ds := range a.domainAgg {
		topDomains = append(topDomains, TrafficRankRow{
			Key: host, Label: host, Down: ds.Down, Up: ds.Up, Total: ds.Down + ds.Up,
			Conns: ds.Conns, Egress: ds.Egress, Rule: ds.Rule, IsProxy: ds.IsProxy,
		})
	}
	sort.Slice(topDomains, func(i, j int) bool { return topDomains[i].Total > topDomains[j].Total })
	if len(topDomains) > 40 {
		topDomains = slices.Clone(topDomains[:40])
	}

	topProxies := make([]TrafficRankRow, 0, len(a.proxyAgg))
	for eg, ps := range a.proxyAgg {
		topProxies = append(topProxies, TrafficRankRow{
			Key: eg, Label: eg, Down: ps.Down, Up: ps.Up, Total: ps.Down + ps.Up + a.unknownDirection[eg], Conns: ps.Conns, IsProxy: ps.IsProxy,
		})
	}
	sort.Slice(topProxies, func(i, j int) bool { return topProxies[i].Total > topProxies[j].Total })

	topRules := make([]TrafficRankRow, 0, len(a.ruleAgg))
	for rk, rs := range a.ruleAgg {
		topRules = append(topRules, TrafficRankRow{
			Key: rk, Label: rk, Down: rs.Down, Up: rs.Up, Total: rs.Down + rs.Up, Conns: rs.Conns, IsProxy: rs.IsProxy,
		})
	}
	sort.Slice(topRules, func(i, j int) bool { return topRules[i].Total > topRules[j].Total })
	if len(topRules) > 20 {
		topRules = slices.Clone(topRules[:20])
	}

	topClients := make([]TrafficRankRow, 0, len(a.clientAgg))
	for ck, cs := range a.clientAgg {
		lbl := ck
		ip, mac := "", ""
		if strings.Count(ck, ":") == 5 && len(ck) == 17 {
			mac = ck
			if v4 := macToIPv4[ck]; v4 != "" {
				ip = v4
			}
		} else {
			ip = ck
		}
		if ip != "" && ipNames[ip] != "" {
			lbl = ipNames[ip]
		}
		topClients = append(topClients, TrafficRankRow{
			Key: ck, Label: lbl, MAC: mac, Down: cs.ProxyDown + cs.DirectDown, Up: cs.ProxyUp + cs.DirectUp,
			Total: cs.ProxyDown + cs.ProxyUp + cs.DirectDown + cs.DirectUp, Conns: cs.Conns,
			ProxyBytes: cs.ProxyDown + cs.ProxyUp,
		})
	}
	sort.Slice(topClients, func(i, j int) bool { return topClients[i].Total > topClients[j].Total })
	if len(topClients) > 30 {
		topClients = slices.Clone(topClients[:30])
	}

	// Bound the retained response before JSON encoding duplicates labels.
	labels := historyLabelBudget
	for _, rows := range [][]TrafficRankRow{topDomains, topRules, topClients, topProxies} {
		for _, r := range rows {
			labels -= len(r.Key) + len(r.Label) + len(r.MAC) + len(r.Egress) + len(r.Rule)
			if labels < 0 {
				return nil, nil, nil, nil, false
			}
		}
	}
	return topDomains, topProxies, topRules, topClients, true
}

// queryLongWindow serves 7d / 30d / 90d from hourly rollups and the current hour.
func (tc *Collector) queryLongWindow(ctx context.Context,
	windowStr, clientFilter, macFilter, proxyFilter, scope string,
	ipNames map[string]string,
	ipToMac map[string]string,
	macToIPv4 map[string]string,
) (map[string]any, uint64) {
	days := 7
	switch windowStr {
	case "30d":
		days = 30
	case "90d":
		days = 90
	default:
		windowStr = "7d"
		days = 7
	}

	now := time.Now()
	curHourUnix := now.Truncate(time.Hour).Unix()
	startUnix := tc.clampWindowStart(now.Add(-time.Duration(days)*24*time.Hour).Truncate(time.Hour).Unix(), now.Unix())

	deviceRequested := clientFilter != "" || macFilter != ""
	targetMAC, deviceMatchKeys := buildDeviceMatchKeys(clientFilter, macFilter, ipToMac, macToIPv4)
	hours, hotSince, ver := tc.snapshotHotHours(startUnix, curHourUnix, false, 0, 0)

	// Trend buckets: 7d -> 14x12h or 7 daily bars; 30d -> 30 daily bars; 90d -> 30x3d bars
	var stepHours int64 = 24
	if days == 7 {
		stepHours = 12
	} else if days == 90 {
		stepHours = 72
	}
	stepSec := stepHours * 3600
	acc := newLongWindowAcc(proxyFilter, deviceRequested, deviceMatchKeys, stepSec)

	for hr, err := range tc.ArchivedHours(ctx, hours, startUnix, curHourUnix+3600, hotSince) {
		if err != nil {
			return map[string]any{"ok": false, "error": "历史归档不完整"}, ver
		}
		if hr == nil {
			continue
		}
		if !acc.ingestHour(hr) {
			return map[string]any{"ok": false, "error": ErrHistoryBudget.Error()}, ver
		}
	}

	resolver := tc.countries.Load()
	if !deviceRequested && proxyFilter == "" {
		backfillRegionStats(
			&acc.regions,
			acc.totalProxyDown+acc.totalProxyUp,
			acc.totalDirectDown+acc.totalDirectUp,
			acc.proxyAgg,
			acc.unknownDirection,
			acc.domainAgg,
			resolver,
		)
	}
	timeline := buildLongWindowTimeline(acc.trendMap, startUnix, curHourUnix, stepSec, days)
	topDomains, topProxies, topRules, topClients, ok := acc.buildRankings(ipNames, macToIPv4)
	if !ok {
		return map[string]any{"ok": false, "error": ErrHistoryBudget.Error()}, ver
	}
	enrichTopDomainCountries(topDomains, nil, resolver)

	dataSince, dataUntil := "", ""
	if acc.minSeenUnix > 0 {
		dataSince = time.Unix(acc.minSeenUnix, 0).In(cstZone).Format("01-02 15:04")
		dataUntil = time.Unix(acc.maxSeenUnix, 0).In(cstZone).Format("01-02 15:04")
	}
	matchedIPs := make([]string, 0, len(deviceMatchKeys))
	for k := range deviceMatchKeys {
		if k != targetMAC {
			matchedIPs = append(matchedIPs, k)
		}
	}
	sort.Strings(matchedIPs)

	return map[string]any{
		"ok":            true,
		"window":        windowStr,
		"clientFilter":  clientFilter,
		"macFilter":     targetMAC,
		"matchedIps":    matchedIPs,
		"proxyFilter":   proxyFilter,
		"dataSince":     dataSince,
		"dataUntil":     dataUntil,
		"bucketCount":   acc.matchedHours,
		"retentionDays": AuditRetentionDays,
		"countries":     acc.regions,
		"summary": map[string]any{
			"totalDown":     acc.totalProxyDown + acc.totalDirectDown,
			"totalUp":       acc.totalProxyUp + acc.totalDirectUp,
			"proxyDown":     acc.totalProxyDown,
			"proxyUp":       acc.totalProxyUp,
			"directDown":    acc.totalDirectDown,
			"directUp":      acc.totalDirectUp,
			"totalConns":    acc.totalConns,
			"tcpConns":      acc.tcpConns,
			"udpConns":      acc.udpConns,
			"activeConns":   0,
			"uniqueDomains": len(acc.domainAgg),
			"uniqueClients": len(acc.clientAgg),
			"uniqueProxies": len(acc.proxyAgg),
			"uniqueRules":   len(acc.ruleAgg),
			"proxyDownBps":  0,
			"proxyUpBps":    0,
			"directDownBps": 0,
			"directUpBps":   0,
		},
		"timeline":            timeline,
		"topDomains":          topDomains,
		"topDomainsLimit":     40,
		"topDomainsTruncated": acc.domainsTruncated || len(acc.domainAgg) > len(topDomains),
		"legacyProxyTotals":   acc.legacyProxyTotals,
		"topProxies":          topProxies,
		"topRules":            topRules,
		"liveRates":           []TrafficRatePoint{},
		"topClients":          topClients,
		"topDstIps":           []TrafficRankRow{},
	}, ver
}

func buildLongWindowTimeline(trendMap map[int64]*longWindowTrendSlot, startUnix, curHourUnix, stepSec int64, days int) []TrafficTimelinePoint {
	timeline := make([]TrafficTimelinePoint, 0, 32)
	startSlot := startUnix - (startUnix % stepSec)
	endSlot := curHourUnix - (curHourUnix % stepSec)
	for s := startSlot; s <= endSlot; s += stepSec {
		sl := trendMap[s]
		var pd, pu, dd, du uint64
		var cns uint32
		if sl != nil {
			pd, pu, dd, du, cns = sl.proxyDown, sl.proxyUp, sl.directDown, sl.directUp, sl.conns
		}
		lbl := time.Unix(s, 0).In(cstZone).Format("01-02")
		if days == 7 {
			lbl = time.Unix(s, 0).In(cstZone).Format("01-02 15h")
		}
		timeline = append(timeline, TrafficTimelinePoint{
			Label:      lbl,
			Ts:         s,
			ProxyDown:  pd,
			ProxyUp:    pu,
			DirectDown: dd,
			DirectUp:   du,
			Conns:      cns,
		})
	}
	return timeline
}
