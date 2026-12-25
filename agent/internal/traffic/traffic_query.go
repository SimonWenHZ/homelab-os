package traffic

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// QueryJSON executes lock-minimal aggregation and caches unfiltered window results by version.
func (tc *Collector) QueryJSON(ctx context.Context,
	windowStr, clientFilter, macFilter, proxyFilter, scope string,
	ipNames map[string]string,
	ipToMac map[string]string,
	macToIPv4 map[string]string,
) []byte {
	tc.syncIn()
	if ctx.Err() != nil {
		return nil
	}
	switch windowStr {
	case "15m", "1h", "6h", "24h", "7d", "30d", "90d":
	default:
		windowStr = "1h"
	}

	isUnfiltered := clientFilter == "" && macFilter == "" && proxyFilter == "" && scope == ""
	if isUnfiltered {
		tc.Mu.RLock()
		curVer := tc.Version
		tc.Mu.RUnlock()

		tc.cacheMu.RLock()
		if ent, ok := tc.QueryCache[windowStr]; ok && ent.version == curVer && len(ent.payload) > 0 {
			tc.cacheMu.RUnlock()
			return ent.payload
		}
		tc.cacheMu.RUnlock()
	}

	res, ver := tc.Query(ctx, windowStr, clientFilter, macFilter, proxyFilter, scope, ipNames, ipToMac, macToIPv4)
	if ctx.Err() != nil {
		return nil
	}
	encoded, _ := json.Marshal(res)

	if isUnfiltered && res["ok"] == true && len(encoded) > 0 && len(encoded) <= 1<<20 {
		tc.cacheMu.Lock()
		tc.QueryCache[windowStr] = CachedAnalyticsEntry{version: ver, payload: encoded}
		tc.cacheMu.Unlock()
	}
	return encoded
}

type shortWindowSnapshot struct {
	ver              uint64
	activeConns      int
	buckets          []*TrafficMinuteBucket
	ratesCopy        []TrafficRatePoint
	latestRate       TrafficRatePoint
	countryRatesCopy map[string]CountryLiveRate
	countryRatesAtMs int64
}

func resolveShortWindowSpec(windowStr string) (string, time.Duration, int64) {
	switch windowStr {
	case "15m":
		return "15m", 15 * time.Minute, 1
	case "6h":
		return "6h", 6 * time.Hour, 15
	case "24h":
		return "24h", 24 * time.Hour, 60
	default:
		return "1h", 1 * time.Hour, 3
	}
}

func resolveShortDeviceFilter(clientFilter, macFilter string, ipToMac, macToIPv4 map[string]string) (string, map[string]bool, map[string]bool) {
	targetMAC := strings.ToUpper(strings.TrimSpace(macFilter))
	if targetMAC == "" && clientFilter != "" {
		if m, ok := ipToMac[clientFilter]; ok {
			targetMAC = m
		}
	}
	deviceIPSet := make(map[string]bool)
	if clientFilter != "" {
		deviceIPSet[clientFilter] = true
	}
	if targetMAC != "" {
		for ip, m := range ipToMac {
			if m == targetMAC {
				deviceIPSet[ip] = true
			}
		}
		if v4, ok := macToIPv4[targetMAC]; ok && v4 != "" {
			deviceIPSet[v4] = true
		}
	}
	deviceMatchKeys := make(map[string]bool, len(deviceIPSet)+1)
	for ip := range deviceIPSet {
		deviceMatchKeys[ip] = true
	}
	if targetMAC != "" {
		deviceMatchKeys[targetMAC] = true
	}
	return targetMAC, deviceIPSet, deviceMatchKeys
}

func (tc *Collector) snapshotShortWindow(startUnix int64, isDeviceSlim bool, proxyFilter string) shortWindowSnapshot {
	tc.Mu.RLock()
	defer tc.Mu.RUnlock()

	snap := shortWindowSnapshot{
		ver:         tc.Version,
		activeConns: tc.ActiveConns,
		buckets:     make([]*TrafficMinuteBucket, 0, len(tc.Sealed)+1),
	}
	for mUnix, bk := range tc.Sealed {
		if mUnix >= startUnix {
			snap.buckets = append(snap.buckets, bk)
		}
	}
	if tc.Current != nil && tc.Current.MinuteUnix >= startUnix {
		snap.buckets = append(snap.buckets, cloneBucket(tc.Current))
	}
	if len(tc.Rates) > 0 {
		snap.latestRate = tc.Rates[len(tc.Rates)-1]
		if !isDeviceSlim {
			snap.ratesCopy = make([]TrafficRatePoint, len(tc.Rates))
			copy(snap.ratesCopy, tc.Rates)
		}
	}
	if !isDeviceSlim && proxyFilter == "" && !tc.countryLiveAt.IsZero() && time.Since(tc.countryLiveAt) <= 12*time.Second && len(tc.countryLive) > 0 {
		snap.countryRatesCopy = make(map[string]CountryLiveRate, len(tc.countryLive))
		for cc, lr := range tc.countryLive {
			snap.countryRatesCopy[cc] = lr
		}
		snap.countryRatesAtMs = tc.countryLiveAt.UnixMilli()
	}
	return snap
}

func (tc *Collector) Query(ctx context.Context,
	windowStr, clientFilter, macFilter, proxyFilter, scope string,
	ipNames map[string]string,
	ipToMac map[string]string,
	macToIPv4 map[string]string,
) (map[string]any, uint64) {
	tc.syncIn()
	if windowStr == "7d" || windowStr == "30d" || windowStr == "90d" {
		return tc.queryLongWindow(ctx, windowStr, clientFilter, macFilter, proxyFilter, scope, ipNames, ipToMac, macToIPv4)
	}
	windowStr, dur, stepMin := resolveShortWindowSpec(windowStr)
	now := time.Now().Truncate(time.Minute)
	// A pinned counting start clips the window: the panel then reports "since
	// that moment" instead of a partial-looking 24h number.
	startUnix := tc.clampWindowStart(now.Add(-dur).Unix(), now.Unix())

	deviceRequested := clientFilter != "" || macFilter != ""
	targetMAC, deviceIPSet, deviceMatchKeys := resolveShortDeviceFilter(clientFilter, macFilter, ipToMac, macToIPv4)
	isDeviceSlim := scope == "device" || deviceRequested

	snap := tc.snapshotShortWindow(startUnix, isDeviceSlim, proxyFilter)
	acc := newShortWindowAcc(startUnix, now.Unix(), stepMin, scope, proxyFilter, deviceRequested, isDeviceSlim, deviceMatchKeys, ipToMac, macToIPv4, tc.siteConfig())

	var view minuteView
	for _, rawBk := range snap.buckets {
		if ctx.Err() != nil {
			return nil, snap.ver
		}
		bk := view.read(rawBk, deviceMatchKeys, proxyFilter, false)
		slotTs := (bk.MinuteUnix / acc.stepSec) * acc.stepSec
		slot := acc.slotMap[slotTs]
		if deviceRequested {
			acc.ingestDeviceBucket(bk, slotTs, slot)
		} else if proxyFilter != "" {
			acc.ingestProxyBucket(bk, slotTs, slot)
		} else {
			acc.ingestGlobalBucket(rawBk, bk, slotTs, slot)
		}
	}

	resolver := tc.countries.Load()
	if !deviceRequested && proxyFilter == "" {
		backfillRegionStats(
			&acc.regions,
			acc.totalProxyDown+acc.totalProxyUp,
			acc.totalDirectDown+acc.totalDirectUp,
			acc.prxAgg,
			nil,
			acc.domAgg,
			resolver,
		)
	}
	topDomains, topProxies, topRules, topClients, topDstIps := acc.buildRankings(resolver, ipNames)
	timeline := make([]TrafficTimelinePoint, 0, len(acc.timelineOrder))
	if !(deviceRequested && acc.matchedBuckets == 0) {
		for _, ts := range acc.timelineOrder {
			if pt := acc.slotMap[ts]; pt != nil {
				timeline = append(timeline, *pt)
			}
		}
	}

	dataSince, dataUntil := "", ""
	if acc.minSeenUnix > 0 {
		dataSince = time.Unix(acc.minSeenUnix, 0).In(cstZone).Format("15:04")
		dataUntil = time.Unix(acc.maxSeenUnix, 0).In(cstZone).Format("15:04")
	}
	matchedIPs := make([]string, 0, len(deviceIPSet))
	for ip := range deviceIPSet {
		matchedIPs = append(matchedIPs, ip)
	}
	sort.Strings(matchedIPs)

	summaryActiveConns, summaryRate := snap.activeConns, snap.latestRate
	if deviceRequested || proxyFilter != "" {
		summaryActiveConns = 0
		summaryRate = TrafficRatePoint{}
	}
	ratesCopy := snap.ratesCopy
	if ratesCopy == nil {
		ratesCopy = []TrafficRatePoint{}
	}

	// The unfiltered window reports the line counters: on a router every packet
	// leaves through pppoe-wan, so attribution can only ever be a subset. A
	// device or proxy filtered window keeps pure attribution, because the line
	// counters cannot be split by client.
	totalDown := acc.totalProxyDown + acc.totalDirectDown
	totalUp := acc.totalProxyUp + acc.totalDirectUp
	if !deviceRequested && proxyFilter == "" {
		wanDown, wanUp := acc.totalWANDown, acc.totalWANUp
		// Buckets rebuilt from SQLite after a restart carry no line counters, so
		// prefer the persisted line series when it covers this window.
		tc.Mu.RLock()
		seriesDown, seriesUp := tc.wanTotalsLocked(startUnix, now.Unix())
		tc.Mu.RUnlock()
		if seriesDown+seriesUp > 0 {
			wanDown, wanUp = seriesDown, seriesUp
		}
		if wanDown+wanUp > 0 {
			totalDown, totalUp = wanDown, wanUp
		}
	}

	out := map[string]any{
		"ok":             true,
		"window":         windowStr,
		"clientFilter":   clientFilter,
		"macFilter":      targetMAC,
		"matchedIps":     matchedIPs,
		"proxyFilter":    proxyFilter,
		"dataSince":      dataSince,
		"dataUntil":      dataUntil,
		"bucketCount":    acc.matchedBuckets,
		"countries":      acc.regions,
		"countryRates":   snap.countryRatesCopy,
		"countryRatesAt": snap.countryRatesAtMs,
		"summary": map[string]any{
			"totalDown":     totalDown,
			"totalUp":       totalUp,
			"proxyDown":     acc.totalProxyDown,
			"proxyUp":       acc.totalProxyUp,
			"directDown":    acc.totalDirectDown,
			"directUp":      acc.totalDirectUp,
			"totalConns":    acc.totalConns,
			"tcpConns":      acc.tcpConns,
			"udpConns":      acc.udpConns,
			"activeConns":   summaryActiveConns,
			"uniqueDomains": len(acc.domAgg),
			"uniqueClients": len(acc.cliAgg),
			"uniqueProxies": len(acc.prxAgg),
			"uniqueRules":   len(acc.rulAgg),
			"proxyDownBps":  summaryRate.ProxyDownBps,
			"proxyUpBps":    summaryRate.ProxyUpBps,
			"directDownBps": summaryRate.DirectDownBps,
			"directUpBps":   summaryRate.DirectUpBps,
		},
		"timeline":            timeline,
		"topDomains":          topDomains,
		"topDomainsTruncated": acc.domainsTruncated || len(acc.domAgg) > len(topDomains),
		"topDomainsLimit":     50,
		"topProxies":          topProxies,
		"topRules":            topRules,
		"liveRates":           ratesCopy,
		"topClients":          topClients,
		"topDstIps":           topDstIps,
	}
	if acc.insights != nil {
		out["appInsights"] = acc.insights.Build(acc.timelineOrder, ipNames)
	}
	return out, snap.ver
}
