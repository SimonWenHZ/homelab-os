package bridge

import (
	"context"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"time"

	"homelab-agent/internal/store"
	"homelab-agent/internal/traffic"
)

var cstZone = time.FixedZone("Asia/Shanghai", 8*3600)

// Host provides external dependencies from the root agent without importing root.
type Host struct {
	DataDir             string
	DB                  *store.Store
	Traffic             *traffic.Collector
	Audit               *traffic.ClientAuditStore
	BaseContext         func() context.Context
	SnapshotIPMaps      func() (ipToMac, macToIPv4 map[string]string)
	LookupIPToMAC       func(ip string) string
	SetSparklines       func(map[string]store.ClientSparkline)
	SetDayDownUp       func(map[string][2]uint64)
	MigrateAliases      func(ctx context.Context) (ipToMac, macToIPv4 map[string]string)
	SyncInitialPolicies func(ctx context.Context)
	SyncInitialSpeeds   func(ctx context.Context)
}

func (h Host) baseCtx() context.Context {
	if h.BaseContext != nil {
		if ctx := h.BaseContext(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func InitStore(dataDir string) *store.Store {
	if dataDir == "" {
		return nil
	}
	db, err := store.Open(dataDir)
	if err != nil {
		log.Printf("sqlite store init failed (continuing with legacy files): %v", err)
		return nil
	}
	return db
}

func CloseStore(db *store.Store) {
	if db != nil {
		if err := db.Close(); err != nil {
			log.Printf("sqlite store close: %v", err)
		}
	}
}

// WireHooks attaches SQLite persistence callbacks to Traffic and Audit collectors
// and returns the callbacks so root wrappers can mirror them if needed.
func WireHooks(h Host) (
	onSeal func(*traffic.TrafficMinuteBucket) error,
	hourLoader func(context.Context, int64, int64) ([]*traffic.HourlyTrafficRollup, error),
	onEvents func([]traffic.ClientEvent),
) {
	if h.DB == nil {
		return nil, nil, nil
	}
	onSeal = func(bk *traffic.TrafficMinuteBucket) error {
		return SyncSealedBucket(h, bk)
	}
	hourLoader = func(ctx context.Context, startTs, endTs int64) ([]*traffic.HourlyTrafficRollup, error) {
		return LoadHourlyRollups(ctx, h.DB, startTs, endTs)
	}
	onEvents = func(evs []traffic.ClientEvent) {
		SyncClientEvents(h, evs)
	}
	if h.Traffic != nil {
		h.Traffic.Mu.Lock()
		h.Traffic.OnSeal = onSeal
		h.Traffic.HourLoader = hourLoader
		h.Traffic.Mu.Unlock()
	}
	if h.Audit != nil {
		h.Audit.Mu.Lock()
		h.Audit.OnEvents = onEvents
		h.Audit.Mu.Unlock()
	}
	return onSeal, hourLoader, onEvents
}

func BuildHourlyRollupsFromRows(hcRows []store.ClientTrafficRow, hfRows []store.TrafficFlowRow) []*traffic.HourlyTrafficRollup {
	byHour := make(map[int64]*traffic.HourlyTrafficRollup, 72)
	hourDom := make(map[int64]map[string]*traffic.HourlyDomainStat)
	clientDom := make(map[int64]map[string]map[string]*traffic.HourlyDomainStat)
	clientPrx := make(map[int64]map[string]map[string]traffic.HourlyProxyStat)
	getHr := func(ts int64) *traffic.HourlyTrafficRollup {
		hr := byHour[ts]
		if hr == nil {
			hr = &traffic.HourlyTrafficRollup{
				HourUnix: ts,
				Clients:  make(map[string]traffic.HourlyClientRollup),
			}
			byHour[ts] = hr
		}
		return hr
	}
	for _, r := range hcRows {
		hr := getHr(r.Ts)
		hr.ProxyDown += r.ProxyDown
		hr.ProxyUp += r.ProxyUp
		hr.DirectDown += r.DirectDown
		hr.DirectUp += r.DirectUp
		hr.Conns += r.Conns
		hr.TCPConns += r.TCPConns
		hr.UDPConns += r.UDPConns
		ck := r.ClientIP
		if ck == "" {
			ck = r.ClientKey
		}
		if ck != "" {
			cr := hr.Clients[ck]
			cr.ProxyDown += r.ProxyDown
			cr.ProxyUp += r.ProxyUp
			cr.DirectDown += r.DirectDown
			cr.DirectUp += r.DirectUp
			cr.Conns += r.Conns
			cr.TCPConns += r.TCPConns
			cr.UDPConns += r.UDPConns
			hr.Clients[ck] = cr
		}
	}
	for _, f := range hfRows {
		accumulateHourlyFlowRow(getHr(f.Ts), f, hourDom, clientDom, clientPrx)
	}
	return finalizeHourlyRollups(byHour, hourDom, clientDom, clientPrx)
}

func accumulateHourlyFlowRow(
	hr *traffic.HourlyTrafficRollup,
	f store.TrafficFlowRow,
	hourDom map[int64]map[string]*traffic.HourlyDomainStat,
	clientDom map[int64]map[string]map[string]*traffic.HourlyDomainStat,
	clientPrx map[int64]map[string]map[string]traffic.HourlyProxyStat,
) {
	if f.Truncated {
		hr.DomainsTruncated = true
	}
	ck := f.ClientIP
	if ck == "" {
		ck = f.ClientKey
	}
	if f.Domain != "" && f.Domain != "(other)" {
		dm := hourDom[f.Ts]
		if dm == nil {
			dm = make(map[string]*traffic.HourlyDomainStat)
			hourDom[f.Ts] = dm
		}
		ds := dm[f.Domain]
		if ds == nil {
			ds = &traffic.HourlyDomainStat{Host: f.Domain, Egress: f.Proxy, Rule: f.Rule, IsProxy: f.IsProxy}
			dm[f.Domain] = ds
		}
		ds.Down += f.DownBytes
		ds.Up += f.UpBytes
		ds.Conns += f.Conns

		if ck != "" {
			cdByH := clientDom[f.Ts]
			if cdByH == nil {
				cdByH = make(map[string]map[string]*traffic.HourlyDomainStat)
				clientDom[f.Ts] = cdByH
			}
			cd := cdByH[ck]
			if cd == nil {
				cd = make(map[string]*traffic.HourlyDomainStat)
				cdByH[ck] = cd
			}
			cds := cd[f.Domain]
			if cds == nil {
				cds = &traffic.HourlyDomainStat{Host: f.Domain, Egress: f.Proxy, Rule: f.Rule, IsProxy: f.IsProxy}
				cd[f.Domain] = cds
			}
			cds.Down += f.DownBytes
			cds.Up += f.UpBytes
			cds.Conns += f.Conns
		}
	}
	if ck != "" && f.Proxy != "" {
		cpByH := clientPrx[f.Ts]
		if cpByH == nil {
			cpByH = make(map[string]map[string]traffic.HourlyProxyStat)
			clientPrx[f.Ts] = cpByH
		}
		cp := cpByH[ck]
		if cp == nil {
			cp = make(map[string]traffic.HourlyProxyStat)
			cpByH[ck] = cp
		}
		ps := cp[f.Proxy]
		ps.Down += f.DownBytes
		ps.Up += f.UpBytes
		ps.Conns += f.Conns
		cp[f.Proxy] = ps
	}
}

func finalizeHourlyRollups(
	byHour map[int64]*traffic.HourlyTrafficRollup,
	hourDom map[int64]map[string]*traffic.HourlyDomainStat,
	clientDom map[int64]map[string]map[string]*traffic.HourlyDomainStat,
	clientPrx map[int64]map[string]map[string]traffic.HourlyProxyStat,
) []*traffic.HourlyTrafficRollup {
	out := make([]*traffic.HourlyTrafficRollup, 0, len(byHour))
	for ts, hr := range byHour {
		if dm := hourDom[ts]; len(dm) > 0 {
			arr := make([]traffic.HourlyDomainStat, 0, len(dm))
			for _, ds := range dm {
				arr = append(arr, *ds)
			}
			sort.Slice(arr, func(i, j int) bool { return arr[i].Down+arr[i].Up > arr[j].Down+arr[j].Up })
			if len(arr) > 30 {
				hr.DomainsTruncated = true
				arr = arr[:30]
			}
			hr.TopDomains = arr
		}
		for ck, cr := range hr.Clients {
			if cd := clientDom[ts][ck]; len(cd) > 0 {
				arr := make([]traffic.HourlyDomainStat, 0, len(cd))
				for _, ds := range cd {
					arr = append(arr, *ds)
				}
				sort.Slice(arr, func(i, j int) bool { return arr[i].Down+arr[i].Up > arr[j].Down+arr[j].Up })
				if len(arr) > 24 {
					cr.DomainsTruncated = true
					arr = arr[:24]
				}
				cr.TopDomains = arr
			}
			if cp := clientPrx[ts][ck]; len(cp) > 0 {
				cr.ProxyStats = cp
				tp := make(map[string]uint64, len(cp))
				for k, v := range cp {
					tp[k] = v.Down + v.Up
				}
				cr.TopProxies = tp
			}
			hr.Clients[ck] = cr
		}
		out = append(out, hr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].HourUnix > out[j].HourUnix })
	return out
}

func LoadHourlyRollups(ctx context.Context, db *store.Store, startTs, endTs int64) ([]*traffic.HourlyTrafficRollup, error) {
	if db == nil {
		return nil, nil
	}
	hcRows, hfRows, _, err := db.LoadTrafficSeriesRange(ctx, store.GranularityHour, startTs, endTs)
	if err != nil {
		return nil, err
	}
	return BuildHourlyRollupsFromRows(hcRows, hfRows), nil
}

// Hydrate merges recent hot traffic (24h sealed minutes + hot ~3d hourly rollups)
// and recent client lifecycle events from homelab-metrics.db without overwriting live data.
func Hydrate(ctx context.Context, h Host) {
	if h.DB == nil {
		return
	}
	now := time.Now()
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if h.Traffic != nil {
		hydrateMinuteBuckets(qCtx, h, now)
		hydrateHotHours(qCtx, h, now)
	}
	if h.Audit != nil {
		hydrateClientEvents(qCtx, h, now)
	}
}

func hydrateMinuteBuckets(qCtx context.Context, h Host, now time.Time) {
	since24h := now.Add(-24 * time.Hour).Truncate(time.Minute).Unix()
	curHourStart := now.Truncate(time.Hour).Unix()
	cRows, fRows, gRows, err := h.DB.LoadTrafficSeries(qCtx, store.GranularityMinute, since24h)
	if err != nil {
		log.Printf("sqlite hydrate 24h minutes: %v", err)
		return
	}
	byMin := make(map[int64]*traffic.TrafficMinuteBucket, 1440)
	getBk := func(ts int64) *traffic.TrafficMinuteBucket {
		bk := byMin[ts]
		if bk == nil {
			bk = traffic.NewActiveBucket(ts)
			byMin[ts] = bk
		}
		return bk
	}
	for _, r := range cRows {
		bk := getBk(r.Ts)
		bk.ProxyDown += r.ProxyDown
		bk.ProxyUp += r.ProxyUp
		bk.DirectDown += r.DirectDown
		bk.DirectUp += r.DirectUp
		bk.Conns += r.Conns
		bk.TCPConns += r.TCPConns
		bk.UDPConns += r.UDPConns
		clientKey := r.ClientIP
		if clientKey == "" {
			clientKey = r.ClientKey
		}
		if clientKey != "" {
			st := bk.Clients[clientKey]
			if st == nil {
				st = &traffic.ClientBucketStat{}
				bk.Clients[clientKey] = st
			}
			st.ProxyDown += r.ProxyDown
			st.ProxyUp += r.ProxyUp
			st.DirectDown += r.DirectDown
			st.DirectUp += r.DirectUp
			st.Conns += r.Conns
			st.TCPConns += r.TCPConns
			st.UDPConns += r.UDPConns
		}
	}
	for _, f := range fRows {
		mergeFlowRowIntoMinuteBucket(getBk(f.Ts), f)
	}
	for _, g := range gRows {
		if g.Country == "" {
			continue
		}
		bk := getBk(g.Ts)
		if bk.Countries == nil {
			bk.Countries = make(map[string]traffic.CountryStat, 8)
		}
		cs := bk.Countries[g.Country]
		cs.Direct += g.DirectBytes
		cs.Proxy += g.ProxyBytes
		cs.Down += g.DownBytes
		cs.Up += g.UpBytes
		cs.Conns += uint64(g.Conns)
		bk.Countries[g.Country] = cs
	}
	h.Traffic.Mu.Lock()
	if h.Traffic.BeforeLocked != nil {
		h.Traffic.BeforeLocked()
	}
	for ts, bk := range byMin {
		// Non-destructive merge: never overwrite newer live buckets recorded after startup.
		if _, exists := h.Traffic.Sealed[ts]; exists {
			continue
		}
		if ts < curHourStart {
			h.Traffic.Sealed[ts] = traffic.FreezeMinute(bk)
		} else {
			h.Traffic.Sealed[ts] = bk
		}
	}
	h.Traffic.Version++
	if h.Traffic.OnChangeLocked != nil {
		h.Traffic.OnChangeLocked()
	}
	h.Traffic.Mu.Unlock()
}

func mergeFlowRowIntoMinuteBucket(bk *traffic.TrafficMinuteBucket, f store.TrafficFlowRow) {
	if f.Domain != "" && f.Domain != "(other)" {
		ds := bk.Domains[f.Domain]
		if ds == nil {
			ds = &traffic.DomainBucketStat{Egress: f.Proxy, Rule: f.Rule, IsProxy: f.IsProxy}
			bk.Domains[f.Domain] = ds
		}
		ds.Down += f.DownBytes
		ds.Up += f.UpBytes
		ds.Conns += f.Conns
	}
	if f.Proxy != "" {
		ps := bk.Proxies[f.Proxy]
		if ps == nil {
			ps = &traffic.ProxyBucketStat{IsProxy: f.IsProxy}
			bk.Proxies[f.Proxy] = ps
		}
		ps.Down += f.DownBytes
		ps.Up += f.UpBytes
		ps.Conns += f.Conns
	}
	if f.Rule != "" {
		rs := bk.Rules[f.Rule]
		if rs == nil {
			rs = &traffic.RuleBucketStat{Egress: f.Proxy, IsProxy: f.IsProxy}
			bk.Rules[f.Rule] = rs
		}
		rs.Down += f.DownBytes
		rs.Up += f.UpBytes
		rs.Conns += f.Conns
	}
	clientKey := f.ClientIP
	if clientKey == "" {
		clientKey = f.ClientKey
	}
	if clientKey != "" && f.Domain != "" && f.Domain != "(other)" {
		cd := bk.ClientDomains[clientKey]
		if cd == nil {
			cd = make(map[string]*traffic.DomainBucketStat)
			bk.ClientDomains[clientKey] = cd
		}
		ds := cd[f.Domain]
		if ds == nil {
			ds = &traffic.DomainBucketStat{Egress: f.Proxy, Rule: f.Rule, IsProxy: f.IsProxy}
			cd[f.Domain] = ds
		}
		ds.Down += f.DownBytes
		ds.Up += f.UpBytes
		ds.Conns += f.Conns
	}
	if f.Proxy != "" && f.Domain != "" && f.Domain != "(other)" {
		pd := bk.ProxyDomains[f.Proxy]
		if pd == nil {
			pd = make(map[string]*traffic.DomainBucketStat)
			bk.ProxyDomains[f.Proxy] = pd
		}
		ds := pd[f.Domain]
		if ds == nil {
			ds = &traffic.DomainBucketStat{Egress: f.Proxy, Rule: f.Rule, IsProxy: f.IsProxy}
			pd[f.Domain] = ds
		}
		ds.Down += f.DownBytes
		ds.Up += f.UpBytes
		ds.Conns += f.Conns
	}
}

func hydrateHotHours(qCtx context.Context, h Host, now time.Time) {
	curHourStart := now.Truncate(time.Hour).Unix()
	hotStart := traffic.HotDay(now).Unix()
	hotRollups, err := LoadHourlyRollups(qCtx, h.DB, hotStart, 0)
	if err != nil {
		log.Printf("sqlite hydrate hot hours: %v", err)
		return
	}
	h.Traffic.Mu.Lock()
	if h.Traffic.BeforeLocked != nil {
		h.Traffic.BeforeLocked()
	}
	if h.Traffic.HotSince == 0 || hotStart < h.Traffic.HotSince {
		h.Traffic.HotSince = hotStart
	}
	for _, hr := range hotRollups {
		if _, exists := h.Traffic.Hourly[hr.HourUnix]; exists {
			continue
		}
		if b, mErr := json.Marshal(hr); mErr == nil && len(b) > traffic.ResidentHourBytes {
			if h.Traffic.EvictedHot == nil {
				h.Traffic.EvictedHot = make(map[int64]bool)
			}
			h.Traffic.EvictedHot[hr.HourUnix] = true
			continue
		}
		h.Traffic.Hourly[hr.HourUnix] = hr
	}
	// Mark any completed past hour that exists in hydrated minutes but hasn't rolled up
	// into hourly yet (e.g., restart between :00 and the 30m maintenance tick) as dirty.
	for ts := range h.Traffic.Sealed {
		if ts < curHourStart {
			hrTs := ts - ts%3600
			if hrTs >= h.Traffic.HotSince && h.Traffic.Hourly[hrTs] == nil && !h.Traffic.EvictedHot[hrTs] {
				h.Traffic.DirtyHours[hrTs] = true
			}
		}
	}
	h.Traffic.Version++
	if h.Traffic.OnChangeLocked != nil {
		h.Traffic.OnChangeLocked()
	}
	h.Traffic.Mu.Unlock()
}

func hydrateClientEvents(qCtx context.Context, h Host, now time.Time) {
	since90d := now.Add(-time.Duration(store.RetentionDays) * 24 * time.Hour).Unix()
	evs, err := h.DB.QueryEvents(qCtx, "client", "", since90d, 4000)
	if err != nil {
		log.Printf("sqlite hydrate client events: %v", err)
		return
	}
	if len(evs) == 0 {
		return
	}
	// QueryEvents returns newest-first; ClientAuditStore keeps oldest-first.
	h.Audit.Mu.Lock()
	defer h.Audit.Mu.Unlock()
	if h.Audit.BeforeLocked != nil {
		h.Audit.BeforeLocked()
	}
	var liveCutoff int64
	if len(h.Audit.Events) > 0 {
		liveCutoff = h.Audit.Events[0].Ts
	}
	var hydrated []traffic.ClientEvent
	for i := len(evs) - 1; i >= 0; i-- {
		row := evs[i]
		var ce traffic.ClientEvent
		if row.PayloadJSON == "" || json.Unmarshal([]byte(row.PayloadJSON), &ce) != nil || ce.MAC == "" {
			ce = traffic.ClientEvent{
				Ts:     row.Ts,
				Time:   time.Unix(row.Ts, 0).In(cstZone).Format("2006-01-02 15:04:05"),
				MAC:    row.EntityID,
				Name:   row.EntityID,
				Kind:   row.Kind,
				Detail: row.Summary,
			}
		}
		if ce.MAC == "" {
			continue
		}
		if liveCutoff == 0 || ce.Ts < liveCutoff {
			hydrated = append(hydrated, ce)
		}
		mac := strings.ToUpper(ce.MAC)
		tr, ok := h.Audit.Tracks[mac]
		if !ok {
			tr = &traffic.ClientLiveTrack{FirstSeen: ce.Ts, LastSeen: ce.Ts}
			h.Audit.Tracks[mac] = tr
		}
		if tr.FirstSeen == 0 || ce.Ts < tr.FirstSeen {
			tr.FirstSeen = ce.Ts
		}
		if ce.Ts > tr.LastSeen {
			tr.LastSeen = ce.Ts
		}
	}
	if len(hydrated) > 0 {
		h.Audit.Events = append(hydrated, h.Audit.Events...)
		if len(h.Audit.Events) > 4000 {
			h.Audit.Events = append([]traffic.ClientEvent(nil), h.Audit.Events[len(h.Audit.Events)-4000:]...)
		}
	}
	if h.Audit.OnChangeLocked != nil {
		h.Audit.OnChangeLocked()
	}
}
