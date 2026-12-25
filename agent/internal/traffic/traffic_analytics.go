package traffic

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/insights"
	"homelab-agent/internal/model"
)

var cstZone = time.FixedZone("Asia/Shanghai", 8*3600)

// DirectFlowKey identifies a TCP/UDP 5-tuple for gateway-direct conntrack deduplication.
type DirectFlowKey struct {
	Proto uint8 // 6=tcp, 17=udp
	Zone  uint16
	Src   netip.Addr
	Sport uint16
	Dst   netip.Addr
	Dport uint16
}

// DirectFlowEntry holds one gateway-direct flow observed outside Mihomo.
type DirectFlowEntry struct {
	Country         string
	Key             string
	ClientMAC       string
	SourceIP        string
	DestinationIP   string
	DestinationPort int
	Host            string
	Network         string // "TCP" or "UDP"
	FirstSeen       time.Time
	TotalDown       uint64
	TotalUp         uint64
	DeltaDown       uint64
	DeltaUp         uint64
	IsNew           bool
	IsActive        bool
}

// PollDeps supplies runtime callbacks from the host agent into the collector poll loop.
type PollDeps struct {
	FetchConnections func() (*http.Response, error)
	MihomoReq        func(method, path string, body io.Reader) (*http.Response, error)
	IPToMac          func() map[string]string
	PollDirectFlows  func(ipToMac map[string]string, tuples map[DirectFlowKey]struct{}, now time.Time) []DirectFlowEntry
	// ReadWANCounters returns the cumulative byte counters of the internet
	// interfaces (RX, TX since boot). The header reports this line truth; per
	// device numbers remain conntrack attribution.
	ReadWANCounters          func() (downBytes, upBytes uint64, ok bool)
	ObserveCollectionFailure func(online bool)
	ObservePassiveTraffic    func(userProxyMbps float64, leafMbps map[string]float64, gap bool)
}

// Compact, purpose-built counters (zero wasted fields across dimensions).
type ByteCounter struct {
	Down  uint64 `json:"d"`
	Up    uint64 `json:"u"`
	Conns uint32 `json:"c"`
}

type ClientBucketStat struct {
	TCPConns         uint32 `json:"tc,omitempty"`
	UDPConns         uint32 `json:"uc,omitempty"`
	DomainsTruncated bool   `json:"dt,omitempty"`
	ProxyDown        uint64 `json:"pd,omitempty"`
	ProxyUp          uint64 `json:"pu,omitempty"`
	DirectDown       uint64 `json:"dd,omitempty"`
	DirectUp         uint64 `json:"du,omitempty"`
	Conns            uint32 `json:"c"`
}

type DomainBucketStat struct {
	Down    uint64 `json:"d"`
	Up      uint64 `json:"u"`
	Conns   uint32 `json:"c"`
	Egress  string `json:"e,omitempty"`
	Rule    string `json:"r,omitempty"`
	Country string `json:"geo,omitempty"`
	IsProxy bool   `json:"p,omitempty"`
}

type ProxyBucketStat struct {
	Down    uint64 `json:"d"`
	Up      uint64 `json:"u"`
	Conns   uint32 `json:"c"`
	IsProxy bool   `json:"p,omitempty"`
	Chain   string `json:"ch,omitempty"`
}

type RuleBucketStat struct {
	Down    uint64 `json:"d"`
	Up      uint64 `json:"u"`
	Conns   uint32 `json:"c"`
	Egress  string `json:"e,omitempty"`
	IsProxy bool   `json:"p,omitempty"`
}

type DstIPBucketStat struct {
	Down    uint64 `json:"d"`
	Up      uint64 `json:"u"`
	Conns   uint32 `json:"c"`
	Egress  string `json:"e,omitempty"`
	Host    string `json:"h,omitempty"`
	Proto   string `json:"pr,omitempty"`
	IsProxy bool   `json:"p,omitempty"`
}

type TrafficMinuteBucket struct {
	Countries        CountryStats `json:"geo,omitempty"`
	frozen           *minuteRows
	DomainsTruncated bool   `json:"dt,omitempty"`
	MinuteUnix       int64  `json:"m"`
	ProxyDown        uint64 `json:"pd"`
	ProxyUp          uint64 `json:"pu"`
	DirectDown       uint64 `json:"dd"`
	DirectUp         uint64 `json:"du"`
	// WANDown/WANUp carry the line counters for this minute. They are additive
	// only: device rows keep reading Proxy+Direct, the header reads these.
	WANDown       uint64                                  `json:"wd,omitempty"`
	WANUp         uint64                                  `json:"wu,omitempty"`
	Conns         uint32                                  `json:"c"`
	TCPConns      uint32                                  `json:"tcp"`
	UDPConns      uint32                                  `json:"udp"`
	Domains       map[string]*DomainBucketStat            `json:"dom,omitempty"`
	Clients       map[string]*ClientBucketStat            `json:"cli,omitempty"`
	Proxies       map[string]*ProxyBucketStat             `json:"prx,omitempty"`
	Rules         map[string]*RuleBucketStat              `json:"rul,omitempty"`
	DstIPs        map[string]*DstIPBucketStat             `json:"dip,omitempty"`
	ClientDomains map[string]map[string]*DomainBucketStat `json:"cdom,omitempty"`
	ClientProxies map[string]map[string]*ProxyBucketStat  `json:"cprx,omitempty"`
	ProxyDomains  map[string]map[string]*DomainBucketStat `json:"pdom,omitempty"`
}

type TrafficRatePoint struct {
	Time          string  `json:"time"`
	Ts            int64   `json:"ts"`
	ProxyDownBps  float64 `json:"proxyDownBps"`
	ProxyUpBps    float64 `json:"proxyUpBps"`
	DirectDownBps float64 `json:"directDownBps"`
	DirectUpBps   float64 `json:"directUpBps"`
	ActiveConns   int     `json:"activeConns"`
}

// Shared parsed /connections snapshot published once every 2s for BOTH telemetry and analytics.
type LiveMihomoConnSummary struct {
	ProxyRatePending bool // restored history without a fresh interval yet
	ProxyRates       []model.RateSample
	Rates            []model.RateSample
	Online           bool
	Connections      int
	MemoryMB         float64
	ProxyBytes       float64
	DirectBytes      float64
	ProxyRateMbps    float64
	DirectRateMbps   float64
	ConnsByIP        map[string]int
	ClientRxMbps     map[string]float64
	ClientTxMbps     map[string]float64
	Flows            []model.MihomoFlow
	DomainStats      []model.MihomoDomainStat

	// Connections also counts active gateway-direct flows. This is the raw
	// Mihomo /connections count on its own.
	MihomoConnections int
	SampledAt         time.Time
	ActiveApps        *model.ActiveAppsSummary
}

const (
	ActiveAppsMax    = 8
	ActiveAppsMaxAge = 10 * time.Second
)

type (
	ActiveAppsSummary = model.ActiveAppsSummary
	Reader            = io.Reader
	RWMutex           = sync.RWMutex
	SummaryPtr        = atomic.Pointer[LiveMihomoConnSummary]
)

func MapSet[A, B comparable](in map[A]struct{}, fn func(A) B) map[B]struct{} {
	out := make(map[B]struct{}, len(in))
	for k := range in {
		out[fn(k)] = struct{}{}
	}
	return out
}

func MapSlice[A, B any](in []A, fn func(A) B) []B {
	out := make([]B, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}

func BuildActiveApps(counts map[string]int, at time.Time) *model.ActiveAppsSummary {
	if at.IsZero() {
		return nil
	}
	out := &model.ActiveAppsSummary{Ts: at.UnixMilli(), Apps: make([]model.ActiveApp, 0, len(counts))}
	for id, n := range counts {
		def := insights.AppCategoryByID[id]
		out.Apps = append(out.Apps, model.ActiveApp{ID: id, Label: def.Label, Color: def.Color, Conns: n})
	}
	sort.Slice(out.Apps, func(i, j int) bool {
		a, b := out.Apps[i], out.Apps[j]
		if a.Conns != b.Conns {
			return a.Conns > b.Conns
		}
		return a.ID < b.ID
	})
	if len(out.Apps) > ActiveAppsMax {
		out.Apps = out.Apps[:ActiveAppsMax]
	}
	return out
}

type connByteMark struct {
	down uint64
	up   uint64
}

type CachedAnalyticsEntry struct {
	version uint64
	payload []byte
}

type TrafficRankRow struct {
	Key        string `json:"key"`
	Label      string `json:"label,omitempty"`
	MAC        string `json:"mac,omitempty"`
	Down       uint64 `json:"down"`
	Up         uint64 `json:"up"`
	Total      uint64 `json:"total"`
	Conns      uint32 `json:"conns"`
	Egress     string `json:"egress,omitempty"`
	Rule       string `json:"rule,omitempty"`
	Country    string `json:"country,omitempty"`
	IsProxy    bool   `json:"isProxy"`
	Extra      string `json:"extra,omitempty"`
	ProxyBytes uint64 `json:"proxyBytes,omitempty"`
}

type TrafficTimelinePoint struct {
	Label      string `json:"label"`
	Ts         int64  `json:"ts"`
	ProxyDown  uint64 `json:"proxyDown"`
	ProxyUp    uint64 `json:"proxyUp"`
	DirectDown uint64 `json:"directDown"`
	DirectUp   uint64 `json:"directUp"`
	Conns      uint32 `json:"conns"`
}

type Collector struct {
	countries  atomic.Pointer[countryResolver]
	HotSince   int64
	BadDays    map[string]bool
	SegDir     string
	legacyPath string
	// WAN line counters live on their own series so a restart does not truncate
	// the 24h line total to "since the service started".
	WanSeriesPath string
	wanSeries     map[int64]*wanMinute
	wanPending    []wanMinute
	wanFileAt     time.Time

	Mu                    sync.RWMutex
	archiveMu             sync.Mutex
	DirtyHours            map[int64]bool
	ArchiveErr            string
	LostHours             map[int64]bool
	GapsDirty, GapReadErr bool
	retryBytes            map[int64]int
	SegmentErr            string
	Sealed                map[int64]*TrafficMinuteBucket // immutable once sealed
	Hourly                map[int64]*HourlyTrafficRollup // 90-day gzipped hourly rollups
	Current               *TrafficMinuteBucket           // mutable active minute only
	Rates                 []TrafficRatePoint
	seen                  map[string]connByteMark
	clientLive            map[string][2]float64 // [rxMbps, txMbps] smoothed live per-client rates
	countryLive           map[string]CountryLiveRate
	countryLiveAt         time.Time
	prevTotalDown         uint64
	prevTotalUp           uint64
	prevWANDown           uint64
	prevWANUp             uint64
	wanCountersValid      bool
	initialized           bool
	LastPoll              time.Time
	ActiveConns           int
	Version               uint64
	PendingSeal           []*TrafficMinuteBucket // sealed minutes waiting to be appended to hourly segment

	// Short-lived query cache keyed by window (for unfiltered requests)
	cacheMu    sync.RWMutex
	QueryCache map[string]CachedAnalyticsEntry

	// Latest shared Mihomo /connections snapshot (read lock-free by telemetry publisher)
	SummaryPtr atomic.Pointer[LiveMihomoConnSummary]

	// Optional SQLite persistence hooks.
	// When sqliteOnly is true, legacy traffic/*.ndjson and traffic-hourly/*.json.gz writes are disabled
	// and older hourly rollups (> HotSince) are streamed on-demand from SQLite via HourLoader.
	sqliteOnly    bool
	OnSeal        func(*TrafficMinuteBucket) error
	HourLoader    func(ctx context.Context, start, end int64) ([]*HourlyTrafficRollup, error)
	EvictedHot    map[int64]bool
	sealFailMin   int64
	sealFailCount int

	// Optional runtime hooks supplied by root wiring.
	SiteFn         func() *config.SiteConfig
	BeforeLocked   func()
	OnChangeLocked func()
}

func NewCollectorWithMode(dataDir string, sqliteOnly bool) *Collector {
	tc := &Collector{
		BadDays:    make(map[string]bool),
		LostHours:  make(map[int64]bool),
		retryBytes: make(map[int64]int),
		DirtyHours: make(map[int64]bool),
		EvictedHot: make(map[int64]bool),
		SegDir:     filepath.Join(dataDir, "traffic"),
		legacyPath: filepath.Join(dataDir, "traffic-stats.json"),

		WanSeriesPath: filepath.Join(dataDir, "wan-series.ndjson"),
		Sealed:        make(map[int64]*TrafficMinuteBucket, 1440),
		Hourly:        make(map[int64]*HourlyTrafficRollup, 96),
		Rates:         make([]TrafficRatePoint, 0, 96),
		seen:          make(map[string]connByteMark),
		clientLive:    make(map[string][2]float64, 32),
		QueryCache:    make(map[string]CachedAnalyticsEntry, 4),
		sqliteOnly:    sqliteOnly,
	}
	tc.SummaryPtr.Store(&LiveMihomoConnSummary{
		ConnsByIP:    map[string]int{},
		ClientRxMbps: map[string]float64{},
		ClientTxMbps: map[string]float64{},
	})
	if !sqliteOnly {
		tc.loadFromDisk()
	}
	return tc
}

func (tc *Collector) siteConfig() *config.SiteConfig {
	if tc != nil && tc.SiteFn != nil {
		if s := tc.SiteFn(); s != nil {
			return s
		}
	}
	return config.Default()
}

func (tc *Collector) testGroups() map[string]bool {
	site := tc.siteConfig()
	out := map[string]bool{}
	if group := site.SpeedTest.ProxyGroup; group != "" {
		out[group] = true
	}
	site.Autopilot.ProbeGroups(out)
	return out
}

func (tc *Collector) Attach(siteFn func() *config.SiteConfig, onChange, beforeLocked func()) {
	tc.SiteFn = siteFn
	tc.OnChangeLocked = onChange
	tc.BeforeLocked = beforeLocked
	if onChange != nil {
		onChange()
	}
}

func (tc *Collector) syncIn() {
	if tc != nil && tc.BeforeLocked != nil {
		tc.Mu.Lock()
		tc.BeforeLocked()
		tc.Mu.Unlock()
	}
}

func (tc *Collector) notifyLocked() {
	if tc.OnChangeLocked != nil {
		tc.OnChangeLocked()
	}
}

func (tc *Collector) LatestSummary() *LiveMihomoConnSummary {
	if s := tc.SummaryPtr.Load(); s != nil {
		return s
	}
	return &LiveMihomoConnSummary{ConnsByIP: map[string]int{}}
}

// Shutdown flushes the active minute bucket and any pending sealed buckets on graceful SIGTERM/SIGINT.
func (tc *Collector) Shutdown() {
	tc.syncIn()
	tc.Mu.Lock()
	if tc.Current != nil && (tc.Current.ProxyDown+tc.Current.ProxyUp+tc.Current.DirectDown+tc.Current.DirectUp+uint64(tc.Current.Conns) > 0) {
		cur := tc.Current
		tc.Current = nil
		if existing, ok := tc.Sealed[cur.MinuteUnix]; ok {
			cur = mergeBuckets(existing, cur)
		} else {
			compactBucket(cur)
		}
		tc.Sealed[cur.MinuteUnix] = cur
		tc.DirtyHours[cur.MinuteUnix-cur.MinuteUnix%3600] = true
		tc.QueueMinuteLocked(cur)
	}
	tc.notifyLocked()
	tc.Mu.Unlock()
	tc.FlushPendingSealed()
}

func (tc *Collector) Run(ctx context.Context, deps PollDeps) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		now := time.Now()
		// Fixed cadence: a 5 s idle cadence lost attribution for 10 of 16
		// short connections in replay (traffic_cadence_test.go).
		const interval = 2 * time.Second
		if now.Sub(last) >= interval {
			last = now
			tc.PollOnce(deps)
		}
		timer.Reset(time.Until(last.Add(interval)))
	}
}

// Some Mihomo builds emit a JSON number, others a quoted port or an
// empty string. An absent port disables tuple matching only for that flow.
type ConnectionPort uint16

func (p *ConnectionPort) UnmarshalJSON(b []byte) error {
	n, err := strconv.ParseUint(strings.Trim(string(b), "\""), 10, 16)
	if err != nil {
		n = 0
	}
	*p = ConnectionPort(n)
	return nil
}

// One /connections sample feeds live telemetry and history at either cadence.
func (tc *Collector) PollOnce(deps PollDeps) {
	tc.syncIn()
	var payload ConnectionSnapshot
	online := false
	var resp *http.Response
	var err error
	if deps.FetchConnections != nil {
		resp, err = deps.FetchConnections()
	} else if deps.MihomoReq != nil {
		resp, err = deps.MihomoReq(http.MethodGet, "/connections", nil)
	}
	if err == nil && resp != nil {
		if resp.StatusCode == http.StatusOK {
			payload, err = ReadConnections(resp.Body)
			online = err == nil
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	tc.RecordConnections(deps, time.Now(), payload, online)
}
