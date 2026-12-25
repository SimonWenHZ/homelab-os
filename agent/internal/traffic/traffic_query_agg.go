package traffic

import (
	"net/netip"
	"sort"
	"strings"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/insights"
	"homelab-agent/internal/sysx"
)

type shortWindowAcc struct {
	scope           string
	proxyFilter     string
	deviceRequested bool
	isDeviceSlim    bool
	deviceMatchKeys map[string]bool
	ipToMac         map[string]string
	macToIPv4       map[string]string
	stepSec         int64
	slotMap         map[int64]*TrafficTimelinePoint
	timelineOrder   []int64
	insights        *insights.AppInsightsAggregator
	totalProxyDown  uint64
	totalProxyUp    uint64
	totalDirectDown uint64
	totalDirectUp   uint64
	// WANDown/WANUp are the line counters (pppoe-wan RX/TX) for the same
	// buckets. They stay separate from attribution so the header can report the
	// real line usage without inflating any device row.
	totalWANDown     uint64
	totalWANUp       uint64
	totalConns       uint32
	tcpConns         uint32
	udpConns         uint32
	domainsTruncated bool
	minSeenUnix      int64
	maxSeenUnix      int64
	matchedBuckets   int
	domAgg           map[string]*DomainBucketStat
	cliAgg           map[string]*ClientBucketStat
	cliMac           map[string]string
	prxAgg           map[string]*ProxyBucketStat
	rulAgg           map[string]*RuleBucketStat
	regions          CountryStats
	dipAgg           map[string]*DstIPBucketStat
}

func newShortWindowAcc(startUnix, nowUnix, stepMin int64, scope, proxyFilter string, deviceRequested, isDeviceSlim bool, deviceMatchKeys map[string]bool, ipToMac, macToIPv4 map[string]string, site *config.SiteConfig) *shortWindowAcc {
	stepSec := stepMin * 60
	alignedStart := (startUnix / stepSec) * stepSec
	alignedEnd := (nowUnix / stepSec) * stepSec
	slotMap := make(map[int64]*TrafficTimelinePoint)
	slotLabels := make(map[int64]string, 48)
	timelineOrder := make([]int64, 0, 48)
	for t := alignedStart; t <= alignedEnd; t += stepSec {
		lbl := time.Unix(t, 0).In(cstZone).Format("15:04")
		slotMap[t] = &TrafficTimelinePoint{Label: lbl, Ts: t}
		slotLabels[t] = lbl
		timelineOrder = append(timelineOrder, t)
	}
	var appAgg *insights.AppInsightsAggregator
	if !isDeviceSlim {
		appAgg = insights.NewAppInsightsAggregator(timelineOrder, slotLabels, site)
	}
	return &shortWindowAcc{
		scope:           scope,
		proxyFilter:     proxyFilter,
		deviceRequested: deviceRequested,
		isDeviceSlim:    isDeviceSlim,
		deviceMatchKeys: deviceMatchKeys,
		ipToMac:         ipToMac,
		macToIPv4:       macToIPv4,
		stepSec:         stepSec,
		slotMap:         slotMap,
		timelineOrder:   timelineOrder,
		insights:        appAgg,
		domAgg:          make(map[string]*DomainBucketStat),
		cliAgg:          make(map[string]*ClientBucketStat),
		cliMac:          make(map[string]string),
		prxAgg:          make(map[string]*ProxyBucketStat),
		rulAgg:          make(map[string]*RuleBucketStat),
		dipAgg:          make(map[string]*DstIPBucketStat),
	}
}

func (a *shortWindowAcc) resolveClientDisplay(rawKey string) (string, string) {
	if norm := sysx.NormalizeMAC(rawKey); norm != "" {
		m := strings.ToUpper(norm)
		if v4 := a.macToIPv4[m]; v4 != "" {
			return v4, m
		}
		return m, m
	}
	if m := a.ipToMac[rawKey]; m != "" {
		if v4 := a.macToIPv4[m]; v4 != "" {
			return v4, m
		}
		return rawKey, m
	}
	return rawKey, ""
}

func (a *shortWindowAcc) markBucketSeen(mUnix int64) {
	a.matchedBuckets++
	if a.minSeenUnix == 0 || mUnix < a.minSeenUnix {
		a.minSeenUnix = mUnix
	}
	if mUnix > a.maxSeenUnix {
		a.maxSeenUnix = mUnix
	}
}

func (a *shortWindowAcc) ingestDeviceBucket(bk *TrafficMinuteBucket, slotTs int64, slot *TrafficTimelinePoint) {
	bucketHit := false
	for key := range a.deviceMatchKeys {
		if cs, ok := bk.Clients[key]; ok {
			bucketHit = true
			a.totalProxyDown += cs.ProxyDown
			a.totalProxyUp += cs.ProxyUp
			a.totalDirectDown += cs.DirectDown
			a.totalDirectUp += cs.DirectUp
			a.totalConns += cs.Conns
			a.tcpConns += cs.TCPConns
			a.udpConns += cs.UDPConns
			a.domainsTruncated = a.domainsTruncated || cs.DomainsTruncated
			if slot != nil {
				slot.ProxyDown += cs.ProxyDown
				slot.ProxyUp += cs.ProxyUp
				slot.DirectDown += cs.DirectDown
				slot.DirectUp += cs.DirectUp
				slot.Conns += cs.Conns
			}
		}
		if cpm, ok := bk.ClientProxies[key]; ok {
			bucketHit = true
			mergeProxyMap(a.prxAgg, cpm)
		}
		if cdm, ok := bk.ClientDomains[key]; ok {
			bucketHit = true
			mergeDomainMap(a.domAgg, cdm)
			a.addDomainInsightsAndRules(slotTs, cdm)
		}
	}
	if bucketHit {
		a.markBucketSeen(bk.MinuteUnix)
	}
}

func (a *shortWindowAcc) ingestProxyBucket(bk *TrafficMinuteBucket, slotTs int64, slot *TrafficTimelinePoint) {
	mergeProxyMap(a.prxAgg, bk.Proxies)
	bucketHit := false
	if ps, ok := bk.Proxies[a.proxyFilter]; ok {
		bucketHit = true
		if ps.IsProxy {
			a.totalProxyDown += ps.Down
			a.totalProxyUp += ps.Up
		} else {
			a.totalDirectDown += ps.Down
			a.totalDirectUp += ps.Up
		}
		a.totalConns += ps.Conns
		if slot != nil {
			if ps.IsProxy {
				slot.ProxyDown += ps.Down
				slot.ProxyUp += ps.Up
			} else {
				slot.DirectDown += ps.Down
				slot.DirectUp += ps.Up
			}
			slot.Conns += ps.Conns
		}
	}
	// Attribute topClients strictly to clients that actually traversed proxyFilter.
	for rawKey, cpm := range bk.ClientProxies {
		if cps, ok := cpm[a.proxyFilter]; ok {
			bucketHit = true
			aggKey, m := a.resolveClientDisplay(rawKey)
			if m != "" {
				a.cliMac[aggKey] = m
			}
			cur, ok := a.cliAgg[aggKey]
			if !ok {
				cur = &ClientBucketStat{}
				a.cliAgg[aggKey] = cur
			}
			if cps.IsProxy {
				cur.ProxyDown += cps.Down
				cur.ProxyUp += cps.Up
			} else {
				cur.DirectDown += cps.Down
				cur.DirectUp += cps.Up
			}
			cur.Conns += cps.Conns
		}
	}
	if pdm, ok := bk.ProxyDomains[a.proxyFilter]; ok {
		bucketHit = true
		mergeDomainMap(a.domAgg, pdm)
		a.addDomainInsightsAndRules(slotTs, pdm)
	}
	if bucketHit {
		a.markBucketSeen(bk.MinuteUnix)
	}
}

func (a *shortWindowAcc) ingestGlobalBucket(rawBk, bk *TrafficMinuteBucket, slotTs int64, slot *TrafficTimelinePoint) {
	a.markBucketSeen(bk.MinuteUnix)
	for rawKey, cs := range bk.Clients {
		aggKey, m := a.resolveClientDisplay(rawKey)
		if m != "" {
			a.cliMac[aggKey] = m
		}
		cur, ok := a.cliAgg[aggKey]
		if !ok {
			cp := *cs
			a.cliAgg[aggKey] = &cp
		} else {
			cur.ProxyDown += cs.ProxyDown
			cur.ProxyUp += cs.ProxyUp
			cur.DirectDown += cs.DirectDown
			cur.DirectUp += cs.DirectUp
			cur.Conns += cs.Conns
		}
	}
	mergeProxyMap(a.prxAgg, bk.Proxies)
	if a.scope == "" {
		a.regions.merge(bk.Countries)
	}
	a.totalProxyDown += bk.ProxyDown
	a.totalProxyUp += bk.ProxyUp
	a.totalDirectDown += bk.DirectDown
	a.totalDirectUp += bk.DirectUp
	a.totalWANDown += bk.WANDown
	a.totalWANUp += bk.WANUp
	a.totalConns += bk.Conns
	a.domainsTruncated = a.domainsTruncated || bk.DomainsTruncated
	a.tcpConns += bk.TCPConns
	a.udpConns += bk.UDPConns
	if slot != nil {
		slot.ProxyDown += bk.ProxyDown
		slot.ProxyUp += bk.ProxyUp
		slot.DirectDown += bk.DirectDown
		slot.DirectUp += bk.DirectUp
		slot.Conns += bk.Conns
	}
	mergeDomainMap(a.domAgg, bk.Domains)
	if a.insights != nil {
		for host, d := range bk.Domains {
			a.insights.AddDomain(slotTs, host, d.Down, d.Up, d.Conns, d.Egress, d.Rule, d.IsProxy)
		}
		if rawBk.frozen != nil {
			names := rawBk.frozen.names
			for _, r := range rawBk.frozen.clientDomains {
				aggKey, m := a.resolveClientDisplay(names[r.group])
				a.insights.AddClientDomain(aggKey, m, names[r.key], r.down, r.up, r.conns, r.proxy)
			}
		} else {
			for rawKey, cdm := range bk.ClientDomains {
				aggKey, m := a.resolveClientDisplay(rawKey)
				for host, d := range cdm {
					a.insights.AddClientDomain(aggKey, m, host, d.Down, d.Up, d.Conns, d.IsProxy)
				}
			}
		}
	}
	mergeRuleMap(a.rulAgg, bk.Rules)
	for k, v := range bk.DstIPs {
		cur, ok := a.dipAgg[k]
		if !ok {
			cp := *v
			a.dipAgg[k] = &cp
		} else {
			cur.Down += v.Down
			cur.Up += v.Up
			cur.Conns += v.Conns
			if cur.Host == "" {
				cur.Host = v.Host
			}
		}
	}
}

func (a *shortWindowAcc) addDomainInsightsAndRules(slotTs int64, dm map[string]*DomainBucketStat) {
	for host, d := range dm {
		if a.insights != nil {
			a.insights.AddDomain(slotTs, host, d.Down, d.Up, d.Conns, d.Egress, d.Rule, d.IsProxy)
		}
		if d.Rule != "" {
			cur, ok := a.rulAgg[d.Rule]
			if !ok {
				a.rulAgg[d.Rule] = &RuleBucketStat{Down: d.Down, Up: d.Up, Conns: d.Conns, Egress: d.Egress, IsProxy: d.IsProxy}
			} else {
				cur.Down += d.Down
				cur.Up += d.Up
				cur.Conns += d.Conns
			}
		}
	}
}

func (a *shortWindowAcc) buildRankings(resolver *countryResolver, ipNames map[string]string) ([]TrafficRankRow, []TrafficRankRow, []TrafficRankRow, []TrafficRankRow, []TrafficRankRow) {
	topDomains := make([]TrafficRankRow, 0, len(a.domAgg))
	for k, v := range a.domAgg {
		tot := v.Down + v.Up
		if tot == 0 && v.Conns == 0 {
			continue
		}
		topDomains = append(topDomains, TrafficRankRow{
			Key: k, Down: v.Down, Up: v.Up, Total: tot, Conns: v.Conns,
			Egress: v.Egress, Rule: v.Rule, Country: v.Country, IsProxy: v.IsProxy,
		})
	}
	topDomains = sortTrimTrafficRows(topDomains, 50)
	enrichTopDomainCountries(topDomains, a.dipAgg, resolver)

	topProxies := make([]TrafficRankRow, 0, len(a.prxAgg))
	for k, v := range a.prxAgg {
		tot := v.Down + v.Up
		if tot == 0 && v.Conns == 0 {
			continue
		}
		topProxies = append(topProxies, TrafficRankRow{
			Key: k, Down: v.Down, Up: v.Up, Total: tot, Conns: v.Conns,
			IsProxy: v.IsProxy, Extra: v.Chain,
		})
	}
	topProxies = sortTrimTrafficRows(topProxies, 20)

	topRules := make([]TrafficRankRow, 0, len(a.rulAgg))
	for k, v := range a.rulAgg {
		tot := v.Down + v.Up
		if tot == 0 && v.Conns == 0 {
			continue
		}
		topRules = append(topRules, TrafficRankRow{
			Key: k, Down: v.Down, Up: v.Up, Total: tot, Conns: v.Conns,
			Egress: v.Egress, IsProxy: v.IsProxy,
		})
	}
	topRules = sortTrimTrafficRows(topRules, 25)

	topClients := []TrafficRankRow{}
	topDstIps := []TrafficRankRow{}
	if !a.isDeviceSlim {
		topClients = make([]TrafficRankRow, 0, len(a.cliAgg))
		for k, v := range a.cliAgg {
			d, u := v.ProxyDown+v.DirectDown, v.ProxyUp+v.DirectUp
			tot := d + u
			if tot == 0 && v.Conns == 0 {
				continue
			}
			lbl := ipNames[k]
			if lbl == "" {
				lbl = k
			}
			topClients = append(topClients, TrafficRankRow{
				Key: k, Label: lbl, MAC: a.cliMac[k], Down: d, Up: u, Total: tot, Conns: v.Conns,
				ProxyBytes: v.ProxyDown + v.ProxyUp,
			})
		}
		topClients = sortTrimTrafficRows(topClients, 25)

		topDstIps = make([]TrafficRankRow, 0, len(a.dipAgg))
		for k, v := range a.dipAgg {
			tot := v.Down + v.Up
			if tot == 0 && v.Conns == 0 {
				continue
			}
			topDstIps = append(topDstIps, TrafficRankRow{
				Key: k, Down: v.Down, Up: v.Up, Total: tot, Conns: v.Conns,
				Egress: v.Egress, Rule: v.Proto, IsProxy: v.IsProxy, Extra: v.Host,
			})
		}
		topDstIps = sortTrimTrafficRows(topDstIps, 25)
	}
	return topDomains, topProxies, topRules, topClients, topDstIps
}

func enrichTopDomainCountries(topDomains []TrafficRankRow, dipAgg map[string]*DstIPBucketStat, resolver *countryResolver) {
	if len(topDomains) == 0 {
		return
	}
	var hostIPCountry map[string]string
	if resolver != nil && len(dipAgg) > 0 {
		hostIPCountry = make(map[string]string, len(dipAgg))
		for ipStr, dip := range dipAgg {
			if dip.Host == "" {
				continue
			}
			if _, exists := hostIPCountry[dip.Host]; exists {
				continue
			}
			if ip, err := netip.ParseAddr(strings.Trim(ipStr, "[]")); err == nil {
				if c := resolver.lookupISO(ip); c != "" {
					hostIPCountry[dip.Host] = c
				}
			}
		}
	}
	for i := range topDomains {
		if topDomains[i].Country != "" {
			continue
		}
		if c := hostIPCountry[topDomains[i].Key]; c != "" {
			topDomains[i].Country = c
			continue
		}
		if c := inferDomainCountry(topDomains[i].Key, topDomains[i].Rule, resolver); c != "" {
			topDomains[i].Country = c
			continue
		}
		if topDomains[i].IsProxy {
			if c := extractFlagCountry(topDomains[i].Egress); c != "" {
				topDomains[i].Country = c
			}
		}
	}
}

func mergeDomainMap(dst, src map[string]*DomainBucketStat) {
	for k, v := range src {
		cur, ok := dst[k]
		if !ok {
			cp := *v
			dst[k] = &cp
		} else {
			cur.Down += v.Down
			cur.Up += v.Up
			cur.Conns += v.Conns
			if cur.Egress == "" {
				cur.Egress = v.Egress
			}
			if cur.Rule == "" {
				cur.Rule = v.Rule
			}
			if cur.Country == "" {
				cur.Country = v.Country
			}
			if v.IsProxy {
				cur.IsProxy = true
			}
		}
	}
}

func mergeProxyMap(dst, src map[string]*ProxyBucketStat) {
	for k, v := range src {
		cur, ok := dst[k]
		if !ok {
			cp := *v
			dst[k] = &cp
		} else {
			cur.Down += v.Down
			cur.Up += v.Up
			cur.Conns += v.Conns
			if cur.Chain == "" {
				cur.Chain = v.Chain
			}
			if v.IsProxy {
				cur.IsProxy = true
			}
		}
	}
}

func mergeRuleMap(dst, src map[string]*RuleBucketStat) {
	for k, v := range src {
		cur, ok := dst[k]
		if !ok {
			cp := *v
			dst[k] = &cp
		} else {
			cur.Down += v.Down
			cur.Up += v.Up
			cur.Conns += v.Conns
			if cur.Egress == "" {
				cur.Egress = v.Egress
			}
			if v.IsProxy {
				cur.IsProxy = true
			}
		}
	}
}

func sortTrimTrafficRows(rows []TrafficRankRow, limit int) []TrafficRankRow {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Total != rows[j].Total {
			return rows[i].Total > rows[j].Total
		}
		return rows[i].Conns > rows[j].Conns
	})
	if len(rows) > limit {
		return rows[:limit]
	}
	return rows
}
