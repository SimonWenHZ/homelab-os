package traffic

import (
	"net/netip"
	"strings"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/insights"
	"homelab-agent/internal/model"
	"homelab-agent/internal/sysx"
)

func round3(v float64) float64 { return float64(int(v*1000+0.5)) / 1000 }
func round4(v float64) float64 { return float64(int(v*10000+0.5)) / 10000 }

type trafficTickState struct {
	clientDown     map[string]uint64
	clientUp       map[string]uint64
	countryDown    map[string]uint64
	countryUp      map[string]uint64
	countryActive  map[string]int
	leafDown       map[string]uint64
	proxyDown      uint64
	proxyUp        uint64
	directDown     uint64
	directUp       uint64
	userProxyBytes uint64
	unassignedDown uint64
	unassignedUp   uint64
	mutated        bool
	testGroups     map[string]bool // groups carrying probes and speed tests, not user traffic
}

func newTrafficTickState() *trafficTickState {
	return &trafficTickState{
		clientDown:    make(map[string]uint64, 32),
		clientUp:      make(map[string]uint64, 32),
		countryDown:   make(map[string]uint64, 16),
		countryUp:     make(map[string]uint64, 16),
		countryActive: make(map[string]int, 16),
	}
}

func (tc *Collector) RecordConnections(deps PollDeps, now time.Time, payload ConnectionSnapshot, online bool) {
	if deps.ObserveCollectionFailure != nil {
		deps.ObserveCollectionFailure(online)
	}
	if !online {
		payload.Connections = nil
		payload.Memory = 0
		payload.UploadTotal = 0
		payload.DownloadTotal = 0
	}
	geo := tc.countries.Load()
	if geo != nil {
		geo.budget = countryLookupBudget
	}
	tuples := normalizeAndIndexMihomoConns(&payload, geo)

	var ipToMacSnap map[string]string
	if deps.IPToMac != nil {
		ipToMacSnap = deps.IPToMac()
	}

	minKey := now.Truncate(time.Minute).Unix()
	directFlows := pollDirectFlowsWithGeo(deps.PollDirectFlows, ipToMacSnap, tuples, geo, now)
	summary := buildLiveConnSummary(payload, directFlows, now, online, tc.siteConfig())

	tc.Mu.Lock()
	rawDt := 0.0
	if !tc.LastPoll.IsZero() {
		rawDt = now.Sub(tc.LastPoll).Seconds()
	}
	gapDetected := rawDt > 15
	dtSec := rawDt
	if tc.LastPoll.IsZero() || dtSec <= 0.2 {
		dtSec = 2.0
	}
	tc.LastPoll = now
	prevActiveConns := tc.ActiveConns
	tc.ActiveConns = summary.Connections
	sealedRollover := tc.rolloverMinuteLocked(now, minKey)

	tick := newTrafficTickState()
	tick.testGroups = tc.testGroups()
	baseline := !tc.initialized || !online
	tc.initialized = online
	previous := tc.LatestSummary()
	summary.Rates = previous.Rates
	var totDownDelta, totUpDelta uint64
	if !baseline {
		summary.Rates = appendRate(append([]model.RateSample(nil), summary.Rates...), now, rawDt, payload.UploadTotal, payload.DownloadTotal, tc.prevTotalUp, tc.prevTotalDown)
		if payload.DownloadTotal > tc.prevTotalDown {
			totDownDelta = payload.DownloadTotal - tc.prevTotalDown
		}
		if payload.UploadTotal > tc.prevTotalUp {
			totUpDelta = payload.UploadTotal - tc.prevTotalUp
		}
	}
	tc.prevTotalDown = payload.DownloadTotal
	tc.prevTotalUp = payload.UploadTotal

	tc.recordMihomoConnsLocked(payload, baseline, ipToMacSnap, tick)
	updateProxyRateHistory(summary, previous, now, rawDt, baseline, tick)
	reconcileMihomoTotalsLocked(tc.Current, totDownDelta, totUpDelta, tick)
	recordDirectFlowsLocked(tc.Current, directFlows, tick)
	tc.recordWANCountersLocked(deps, baseline, gapDetected)
	tc.updateLiveRatesLocked(summary, now, dtSec, baseline, gapDetected, tick)

	if !gapDetected || tick.mutated || sealedRollover || prevActiveConns != tc.ActiveConns {
		tc.Version++
	}
	tc.notifyLocked()
	tc.Mu.Unlock()

	tc.SummaryPtr.Store(summary)
	notifyAutopilotPassive(deps.ObservePassiveTraffic, tick, dtSec, gapDetected)
}

func normalizeAndIndexMihomoConns(payload *ConnectionSnapshot, geo *countryResolver) map[DirectFlowKey]struct{} {
	tuples := make(map[DirectFlowKey]struct{}, len(payload.Connections))
	for i := range payload.Connections {
		m := &payload.Connections[i].Metadata
		src, e1 := netip.ParseAddr(m.SourceIP)
		dst, e2 := netip.ParseAddr(m.DestinationIP)
		if e2 == nil && geo != nil {
			payload.Connections[i].country = geo.resolve(dst)
		}
		if e1 == nil && src.Is6() {
			m.SourceIP = src.Unmap().String()
		}
		if e2 == nil && dst.Is6() {
			m.DestinationIP = dst.Unmap().String()
		}
		sp, dp := m.SourcePort, m.DestinationPort
		if e1 != nil || e2 != nil || sp == 0 || dp == 0 {
			continue
		}
		var proto uint8
		switch strings.ToLower(m.Network) {
		case "tcp":
			proto = 6
		case "udp":
			proto = 17
		default:
			continue
		}
		tuples[DirectFlowKey{Proto: proto, Src: src.Unmap(), Dst: dst.Unmap(), Sport: uint16(sp), Dport: uint16(dp)}] = struct{}{}
	}
	return tuples
}

func pollDirectFlowsWithGeo(
	poller func(ipToMac map[string]string, tuples map[DirectFlowKey]struct{}, now time.Time) []DirectFlowEntry,
	ipToMacSnap map[string]string,
	tuples map[DirectFlowKey]struct{},
	geo *countryResolver,
	now time.Time,
) []DirectFlowEntry {
	if poller == nil {
		return nil
	}
	directFlows := poller(ipToMacSnap, tuples, now)
	if geo != nil {
		for i := range directFlows {
			df := &directFlows[i]
			if !df.IsNew && df.DeltaDown == 0 && df.DeltaUp == 0 {
				continue
			}
			if dst, err := netip.ParseAddr(df.DestinationIP); err == nil {
				df.Country = geo.resolve(dst)
			}
		}
	}
	return directFlows
}

func buildLiveConnSummary(payload ConnectionSnapshot, directFlows []DirectFlowEntry, now time.Time, online bool, site *config.SiteConfig) *LiveMihomoConnSummary {
	summary := &LiveMihomoConnSummary{
		Online:            online,
		Connections:       len(payload.Connections),
		ConnsByIP:         make(map[string]int, 32),
		SampledAt:         now,
		MihomoConnections: len(payload.Connections),
	}
	if payload.Memory > 0 {
		summary.MemoryMB = sysx.Round1(float64(payload.Memory) / (1024 * 1024))
	}
	domainMap := make(map[string]*model.MihomoDomainStat, 48)
	flows := topRows[model.MihomoFlow]{rows: make([]model.MihomoFlow, 0, 60), compare: compareFlow}

	for _, conn := range payload.Connections {
		host := strings.TrimSpace(conn.Metadata.Host)
		if host == "" {
			host = strings.TrimSpace(conn.Metadata.DestinationIP)
		}
		egress := "DIRECT"
		if len(conn.Chains) > 0 {
			egress = conn.Chains[0]
		}
		isProxy := egress != "" && egress != "DIRECT" && egress != "REJECT" && egress != "REJECT-DROP"
		bytesTotal := float64(conn.Download + conn.Upload)
		if isProxy {
			summary.ProxyBytes += bytesTotal
		} else {
			summary.DirectBytes += bytesTotal
		}
		if conn.Metadata.SourceIP != "" {
			summary.ConnsByIP[conn.Metadata.SourceIP]++
		}
		// Mihomo reports RFC 3339 in its own zone (UTC on the router). Show router
		// local time, with the date once the connection is older than today.
		startStr := conn.Start
		if t, err := time.Parse(time.RFC3339Nano, conn.Start); err == nil {
			local, today := t.In(cstZone), now.In(cstZone)
			startStr = local.Format("15:04:05")
			if local.YearDay() != today.YearDay() || local.Year() != today.Year() {
				startStr = local.Format("01/02 15:04")
			}
		} else if len(startStr) >= 19 {
			startStr = startStr[11:19]
		}
		flows.add(model.MihomoFlow{
			ID: conn.ID, Source: "mihomo", Controllable: true,
			Time: startStr, SourceIP: conn.Metadata.SourceIP, Host: host,
			Port: int(conn.Metadata.DestinationPort), Network: strings.ToUpper(conn.Metadata.Network),
			Rule: conn.Rule, RulePayload: conn.Payload, Egress: egress, IsProxy: isProxy,
			DownloadMB: sysx.Round2(float64(conn.Download) / (1024 * 1024)),
			UploadMB:   sysx.Round2(float64(conn.Upload) / (1024 * 1024)),
		})
		if host != "" {
			addSummaryDomainStat(domainMap, host, conn.Rule, egress, isProxy, conn.Download, conn.Upload)
		}
	}
	for _, df := range directFlows {
		if !df.IsActive {
			continue
		}
		summary.Connections++
		summary.DirectBytes += float64(df.TotalDown + df.TotalUp)
		if df.SourceIP != "" {
			summary.ConnsByIP[df.SourceIP]++
		}
		flows.add(model.MihomoFlow{
			ID: "gw:" + df.Key, Time: df.FirstSeen.In(cstZone).Format("15:04:05"), Source: "gateway",
			SourceIP: df.SourceIP, Host: df.Host, Port: df.DestinationPort, Network: df.Network,
			Rule: "GatewayDirect", RulePayload: "内核直连", Egress: "DIRECT", IsProxy: false,
			DownloadMB: sysx.Round2(float64(df.TotalDown) / (1024 * 1024)),
			UploadMB:   sysx.Round2(float64(df.TotalUp) / (1024 * 1024)),
		})
		if df.Host != "" {
			addSummaryDomainStat(domainMap, df.Host, "GatewayDirect", "DIRECT", false, df.TotalDown, df.TotalUp)
		}
	}
	summary.Flows = flows.sorted()
	domains := topRows[model.MihomoDomainStat]{rows: make([]model.MihomoDomainStat, 0, 30), compare: CompareDomain}
	appCounts := make(map[string]int)
	for _, ds := range domainMap {
		if id := insights.ClassifyAppCategory(ds.Domain, site); id != "other" && ds.Connections > 0 {
			appCounts[id] += ds.Connections
		}
		ds.DownGB = round3(ds.DownGB)
		ds.UpGB = round3(ds.UpGB)
		domains.add(*ds)
	}
	summary.DomainStats = domains.sorted()
	if online {
		summary.ActiveApps = BuildActiveApps(appCounts, now)
	}
	return summary
}

func addSummaryDomainStat(domainMap map[string]*model.MihomoDomainStat, host, rule, egress string, isProxy bool, down, up uint64) {
	ds, ok := domainMap[host]
	if !ok {
		ds = &model.MihomoDomainStat{Domain: host, Rule: rule, Egress: egress, IsProxy: isProxy}
		domainMap[host] = ds
	}
	ds.DownGB += float64(down) / (1024 * 1024 * 1024)
	ds.UpGB += float64(up) / (1024 * 1024 * 1024)
	ds.Connections++
}

func (tc *Collector) rolloverMinuteLocked(now time.Time, minKey int64) bool {
	sealedRollover := false
	if tc.Current != nil && tc.Current.MinuteUnix < minKey {
		prevBk := tc.Current
		if existing, ok := tc.Sealed[prevBk.MinuteUnix]; ok {
			prevBk = mergeBuckets(existing, prevBk)
		} else {
			compactBucket(prevBk)
		}
		tc.Sealed[prevBk.MinuteUnix] = prevBk
		tc.DirtyHours[prevBk.MinuteUnix-prevBk.MinuteUnix%3600] = true
		tc.QueueMinuteLocked(prevBk)
		tc.Current = nil
		sealedRollover = true
		cutoff := now.Add(-24 * time.Hour).Truncate(time.Minute).Unix()
		for k := range tc.Sealed {
			if k < cutoff {
				delete(tc.Sealed, k)
			}
		}
	}
	if tc.Current == nil {
		tc.Current = NewActiveBucket(minKey)
	}
	return sealedRollover
}

func (tc *Collector) recordMihomoConnsLocked(payload ConnectionSnapshot, baseline bool, ipToMacSnap map[string]string, tick *trafficTickState) {
	bk := tc.Current
	nextSeen := make(map[string]connByteMark, len(payload.Connections))
	for _, conn := range payload.Connections {
		prev, existed := tc.seen[conn.ID]
		nextSeen[conn.ID] = connByteMark{down: conn.Download, up: conn.Upload}
		if baseline {
			continue
		}
		var dDown, dUp uint64
		if existed {
			if conn.Download > prev.down {
				dDown = conn.Download - prev.down
			}
			if conn.Upload > prev.up {
				dUp = conn.Upload - prev.up
			}
		} else {
			dDown = conn.Download
			dUp = conn.Upload
		}
		if existed && dDown == 0 && dUp == 0 {
			continue
		}
		tick.mutated = true

		egress, chainLabel := "DIRECT", "DIRECT"
		if len(conn.Chains) > 0 {
			egress = conn.Chains[0]
			rev := make([]string, len(conn.Chains))
			for i := range conn.Chains {
				rev[i] = conn.Chains[len(conn.Chains)-1-i]
			}
			chainLabel = strings.Join(rev, " → ")
		}
		isProxy := egress != "" && egress != "DIRECT" && egress != "REJECT" && egress != "REJECT-DROP"
		host := strings.TrimSpace(conn.Metadata.Host)
		dstIP := strings.TrimSpace(conn.Metadata.DestinationIP)
		if host == "" {
			host = dstIP
		}
		srcIP := strings.TrimSpace(conn.Metadata.SourceIP)
		if srcIP == "" {
			srcIP = "router"
		}
		clientKey := srcIP
		if mac := ipToMacSnap[srcIP]; mac != "" {
			clientKey = mac
		}
		ruleKey := strings.TrimSpace(conn.Rule)
		if conn.Payload != "" {
			ruleKey = ruleKey + " (" + conn.Payload + ")"
		}
		if ruleKey == "" {
			ruleKey = "MATCH"
		}
		netProto := strings.ToUpper(strings.TrimSpace(conn.Metadata.Network))
		if netProto == "" {
			netProto = "TCP"
		}
		var inc uint32
		if !existed {
			inc = 1
			bk.Conns++
			if netProto == "UDP" {
				bk.UDPConns++
			} else {
				bk.TCPConns++
			}
		}
		if srcIP != "" && srcIP != "router" {
			tick.clientDown[srcIP] += dDown
			tick.clientUp[srcIP] += dUp
		}
		if clientKey != "" && clientKey != srcIP && clientKey != "router" {
			tick.clientDown[clientKey] += dDown
			tick.clientUp[clientKey] += dUp
		}
		if conn.country == "" {
			conn.country = resolveConnectionCountry(conn, egress, host, ruleKey, isProxy)
		}
		accountMihomoRouteTotals(bk, tick, conn, egress, host, isProxy, dDown, dUp, inc)
		recordBucketDimensions(bk, clientKey, host, dstIP, egress, chainLabel, ruleKey, conn.country, netProto, isProxy, false, dDown, dUp, inc)
	}
	tc.seen = nextSeen
}

func accountMihomoRouteTotals(bk *TrafficMinuteBucket, tick *trafficTickState, conn LiveConnection, egress, host string, isProxy bool, dDown, dUp uint64, inc uint32) {
	if isProxy {
		bk.Countries.add(conn.country, CountryStat{Proxy: dDown + dUp, Down: dDown, Up: dUp, Conns: uint64(inc)})
		if conn.country != "" {
			tick.countryActive[conn.country]++
			tick.countryDown[conn.country] += dDown
			tick.countryUp[conn.country] += dUp
		}
		bk.ProxyDown += dDown
		bk.ProxyUp += dUp
		tick.proxyDown += dDown
		tick.proxyUp += dUp
		isProbeOrSpeed := false
		for _, ch := range conn.Chains {
			if tick.testGroups[ch] {
				isProbeOrSpeed = true
				break
			}
		}
		if !isProbeOrSpeed && host != "lax-ca-us-ping.vultr.com" && host != "speed.cloudflare.com" && host != "cachefly.cachefly.net" {
			tick.userProxyBytes += dDown + dUp
			if dDown > 0 && egress != "" {
				if tick.leafDown == nil {
					tick.leafDown = make(map[string]uint64, 4)
				}
				tick.leafDown[egress] += dDown
			}
		}
		return
	}
	bk.DirectDown += dDown
	bk.DirectUp += dUp
	// Preserve the existing minute accounting. Only explicit DIRECT
	// connections and measured gateway bypasses belong in live direct rates.
	if len(conn.Chains) > 0 && egress == "DIRECT" {
		bk.Countries.add(conn.country, CountryStat{Direct: dDown + dUp, Down: dDown, Up: dUp, Conns: uint64(inc)})
		if conn.country != "" {
			tick.countryActive[conn.country]++
			tick.countryDown[conn.country] += dDown
			tick.countryUp[conn.country] += dUp
		}
		tick.directDown += dDown
		tick.directUp += dUp
	} else {
		tick.unassignedDown += dDown
		tick.unassignedUp += dUp
	}
}

// recordWANCountersLocked folds the WAN interface byte counters into the active
// minute bucket. A reboot, a counter reset, a collection gap or an offline
// sample only re-baselines; it never books a spike.
func (tc *Collector) recordWANCountersLocked(deps PollDeps, baseline, gapDetected bool) {
	if deps.ReadWANCounters == nil {
		return
	}
	down, up, ok := deps.ReadWANCounters()
	if !ok {
		return
	}
	if !tc.wanCountersValid || baseline || gapDetected || down < tc.prevWANDown || up < tc.prevWANUp {
		tc.prevWANDown, tc.prevWANUp = down, up
		tc.wanCountersValid = true
		return
	}
	dDown, dUp := down-tc.prevWANDown, up-tc.prevWANUp
	tc.prevWANDown, tc.prevWANUp = down, up
	if tc.Current == nil {
		return
	}
	tc.Current.WANDown += dDown
	tc.Current.WANUp += dUp
	tc.recordWANSeriesLocked(tc.Current.MinuteUnix, dDown, dUp)
}
