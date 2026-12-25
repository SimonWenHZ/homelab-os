package main

import (
	"context"
	"homelab-agent/internal/traffic"
	"time"
)

const activeAppsMax, activeAppsMaxAge, maxLiveConnections, residentHourBytes, auditRetentionDays = traffic.ActiveAppsMax, traffic.ActiveAppsMaxAge, traffic.MaxLiveConnections, traffic.ResidentHourBytes, traffic.AuditRetentionDays

var errHistoryBudget, buildActiveApps, compareDomain, freezeMinute, hotDay, newActiveBucket, nextFlushDelay, readConnections, durableReplace = traffic.ErrHistoryBudget, traffic.BuildActiveApps, traffic.CompareDomain, traffic.FreezeMinute, traffic.HotDay, traffic.NewActiveBucket, traffic.NextFlushDelay, traffic.ReadConnections, traffic.DurableReplace

type (
	ClientBucketStat      = traffic.ClientBucketStat
	DomainBucketStat      = traffic.DomainBucketStat
	ProxyBucketStat       = traffic.ProxyBucketStat
	RuleBucketStat        = traffic.RuleBucketStat
	TrafficMinuteBucket   = traffic.TrafficMinuteBucket
	LiveMihomoConnSummary = traffic.LiveMihomoConnSummary
	HourlyClientRollup    = traffic.HourlyClientRollup
	HourlyDomainStat      = traffic.HourlyDomainStat
	HourlyProxyStat       = traffic.HourlyProxyStat
	HourlyTrafficRollup   = traffic.HourlyTrafficRollup
	activeAppsSummary     = traffic.ActiveAppsSummary
	countryStat           = traffic.CountryStat
	liveConnection        = traffic.LiveConnection
	TrafficCollector      struct {
		*traffic.Collector
		mu                                  *traffic.RWMutex
		latestSummary                       *traffic.SummaryPtr
		direct                              *DirectGatewayTracker
		collectionFailures                  failureStreak
		sealed                              map[int64]*TrafficMinuteBucket
		hourly                              map[int64]*HourlyTrafficRollup
		dirtyHours, lostHours, evictedHot   map[int64]bool
		badDays                             map[string]bool
		queryCache                          map[string]traffic.CachedAnalyticsEntry
		current                             *TrafficMinuteBucket
		pendingSeal                         []*TrafficMinuteBucket
		rates                               []traffic.TrafficRatePoint
		segDir, segmentErr, archiveErr      string
		hotSince                            int64
		version                             uint64
		activeConns                         int
		gapsDirty, gapReadErr               bool
		lastPoll                            time.Time
		onSeal, appendSealedBucket          func(*TrafficMinuteBucket) error
		hourLoader                          func(context.Context, int64, int64) ([]*HourlyTrafficRollup, error)
		flushLoop, watchCountryDB           func(context.Context)
		flushPendingSealed, flushDirtyHours func() bool
		flushDirtyHoursAt, persistGaps      func(time.Time) bool
		gapFile, hourlyDir                  func() string
		hasArchiveGap                       func(int64, int64) bool
		visitDay                            func(context.Context, string, traffic.HourVisitor) error
		writeHours                          func(string, map[int64]*HourlyTrafficRollup) error
		archivedHours                       func(context.Context, []*HourlyTrafficRollup, int64, int64, int64) traffic.HourSeq
		clientTimeline                      func(context.Context, string, string, string, string, map[string]string, map[string]string, int64, int64) ([]traffic.ClientTimelineSlot, bool, error)
		query                               func(context.Context, string, string, string, string, string, map[string]string, map[string]string, map[string]string) (map[string]any, uint64)
	}
)

func NewTrafficCollectorWithMode(dataDir string, sqliteOnly bool) *TrafficCollector {
	c := traffic.NewCollectorWithMode(dataDir, sqliteOnly)
	tc := &TrafficCollector{Collector: c, mu: &c.Mu, latestSummary: &c.SummaryPtr, direct: NewDirectGatewayTracker(), sealed: c.Sealed, hourly: c.Hourly, dirtyHours: c.DirtyHours, lostHours: c.LostHours, evictedHot: c.EvictedHot, badDays: c.BadDays, queryCache: c.QueryCache, segDir: c.SegDir, flushLoop: c.FlushLoop, watchCountryDB: c.WatchCountryDB, flushPendingSealed: c.FlushPendingSealed, flushDirtyHours: c.FlushDirtyHours, flushDirtyHoursAt: c.FlushDirtyHoursAt, persistGaps: c.PersistGaps, gapFile: c.GapFile, hourlyDir: c.HourlyDir, hasArchiveGap: c.HasArchiveGap, appendSealedBucket: c.AppendSealedBucket, visitDay: c.VisitDay, writeHours: c.WriteHours, archivedHours: c.ArchivedHours, clientTimeline: c.ClientTimeline, query: c.Query}
	c.Attach(activeSite, func() {
		tc.current, tc.pendingSeal, tc.rates, tc.segmentErr, tc.archiveErr, tc.hotSince, tc.version, tc.activeConns, tc.gapsDirty, tc.gapReadErr, tc.lastPoll = c.Current, c.PendingSeal, c.Rates, c.SegmentErr, c.ArchiveErr, c.HotSince, c.Version, c.ActiveConns, c.GapsDirty, c.GapReadErr, c.LastPoll
	}, func() {
		c.Current, c.PendingSeal, c.HotSince, c.Version, c.GapsDirty, c.LastPoll, c.OnSeal, c.HourLoader = tc.current, tc.pendingSeal, tc.hotSince, tc.version, tc.gapsDirty, tc.lastPoll, tc.onSeal, tc.hourLoader
	})
	return tc
}
func (tc *TrafficCollector) pollDeps(a *Agent) traffic.PollDeps {
	d := traffic.PollDeps{
		MihomoReq: (opsBridge{a}).mihomoReq,
		IPToMac: func() map[string]string {
			a.clients.mu.Lock()
			defer a.clients.mu.Unlock()
			return a.clients.ipToMac
		},
		ObserveCollectionFailure: func(ok bool) { tc.collectionFailures.observe(a.sub.notify, "mihomo", "Mihomo", ok) },
	}
	if a != nil && a.sub.autopilot != nil {
		d.ObservePassiveTraffic = a.sub.autopilot.ObservePassiveTraffic
	}
	if a != nil {
		d.ReadWANCounters = a.readWANCounters
	}
	if tc.direct != nil {
		d.PollDirectFlows = func(ipToMac map[string]string, tuples map[traffic.DirectFlowKey]struct{}, now time.Time) []traffic.DirectFlowEntry {
			kt := traffic.MapSet(tuples, func(k traffic.DirectFlowKey) directFlowKey {
				return directFlowKey{Proto: k.Proto, Zone: k.Zone, Src: k.Src, Sport: k.Sport, Dst: k.Dst, Dport: k.Dport}
			})
			return traffic.MapSlice(tc.direct.PollDirectFlows(ipToMac, kt, now), func(f DirectFlowEntry) traffic.DirectFlowEntry {
				return traffic.DirectFlowEntry{Key: f.Key, ClientMAC: f.ClientMAC, SourceIP: f.SourceIP, DestinationIP: f.DestinationIP, DestinationPort: f.DestinationPort, Host: f.Host, Network: f.Network, FirstSeen: f.FirstSeen, TotalDown: f.TotalDown, TotalUp: f.TotalUp, DeltaDown: f.DeltaDown, DeltaUp: f.DeltaUp, IsNew: f.IsNew, IsActive: f.IsActive}
			})
		}
	}
	return d
}
func (tc *TrafficCollector) LatestConntrackSnapshot() *ConntrackSnapshot {
	if tc.direct != nil {
		return tc.direct.LatestConntrackSnapshot()
	}
	return &ConntrackSnapshot{}
}
func (tc *TrafficCollector) Run(ctx context.Context, a *Agent) { tc.Collector.Run(ctx, tc.pollDeps(a)) }
