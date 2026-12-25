package main

import (
	"encoding/json"
	"homelab-agent/internal/model"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rateSaveMu serializes rate-cache.json and wan-health.json writes across
// periodic recordWAN background workers and graceful shutdown flushes.
var rateSaveMu sync.Mutex

type RateSample = model.RateSample

const (
	// 40 minutes at 2 s/sample covers a 3600 CSS px plot at 3 px per sample.
	rateCapacity = 1200
	ratePollSize = 60
)

func recentRates(s []RateSample, limit int) []RateSample {
	return s[max(0, len(s)-limit):]
}

// A graceful upgrade can reuse recent samples without writing on every tick.
// Only rates and timestamps go in this private cache, never any connections.
type rateCache struct {
	WAN      []RateSample `json:"wan"`
	Mihomo   []RateSample `json:"mihomo"`
	Proxy    []RateSample `json:"proxy,omitempty"`
	WANHours []WANHour    `json:"wanHours,omitempty"`
}

func (a *Agent) saveRates() {
	if a.life.cfg.DataDir == "" {
		return
	}
	cache := a.cache.cachedTelem.Load()
	if cache == nil || cache.history == nil {
		return
	}
	snap := cache.history
	// The published snapshot goes stale while nobody is watching; the hour table does not.
	a.rates.mu.Lock()
	hours := append([]WANHour(nil), a.rates.wanHours...)
	a.rates.mu.Unlock()
	raw, err := json.Marshal(rateCache{
		WAN: snap.WANRates, Mihomo: snap.Mihomo.Rates,
		Proxy: snap.Mihomo.ProxyRates, WANHours: hours,
	})
	if err != nil {
		log.Printf("saveRates marshal failed: %v", err)
		return
	}
	rateSaveMu.Lock()
	err = atomicWriteFile(filepath.Join(a.life.cfg.DataDir, "rate-cache.json"), raw, 0o644)
	rateSaveMu.Unlock()
	if err != nil {
		log.Printf("saveRates write failed: %v", err)
	}
	a.saveWANHours(hours)
}

func (a *Agent) saveWANHours(hours []WANHour) {
	if len(hours) == 0 || a.life.cfg.DataDir == "" {
		return
	}
	raw, err := json.Marshal(hours)
	if err != nil {
		log.Printf("saveWANHours marshal failed: %v", err)
		return
	}
	rateSaveMu.Lock()
	err = atomicWriteFile(filepath.Join(a.life.cfg.DataDir, "wan-health.json"), raw, 0o644)
	rateSaveMu.Unlock()
	if err != nil {
		log.Printf("saveWANHours write failed: %v", err)
	}
}

func sanitizeWANHours(hours []WANHour, nowMs int64) []WANHour {
	if len(hours) == 0 {
		return nil
	}
	curHour := nowMs / 3600000
	out := make([]WANHour, 0, len(hours))
	var lastHour int64
	for _, h := range hours {
		if h.Hour <= curHour-24 || h.Hour > curHour || h.Hour <= lastHour {
			continue
		}
		if h.Samples <= 0 || h.Online < 0 || h.Online > h.Samples || h.MaxLatency < 0 {
			continue
		}
		out = append(out, h)
		lastHour = h.Hour
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *Agent) restoreRates() {
	now := time.Now().UnixMilli()
	// Always restore 24h WAN health history independently (survives power loss & restarts!)
	whFile := filepath.Join(a.life.cfg.DataDir, "wan-health.json")
	if info, err := os.Lstat(whFile); err == nil && info.Mode().IsRegular() && info.Size() <= 64*1024 {
		if raw, err := os.ReadFile(whFile); err == nil {
			var savedHours []WANHour
			if json.Unmarshal(raw, &savedHours) == nil {
				a.rates.wanHours = sanitizeWANHours(savedHours, now)
			}
		}
	}

	file := filepath.Join(a.life.cfg.DataDir, "rate-cache.json")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 256*1024 {
		return
	}
	raw, err := os.ReadFile(file)
	var saved rateCache
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return
	}
	if len(a.rates.wanHours) == 0 && len(saved.WANHours) > 0 {
		a.rates.wanHours = sanitizeWANHours(saved.WANHours, now)
	}
	restore := func(samples []RateSample) []RateSample {
		if len(samples) == 0 || now-samples[len(samples)-1].At > 60000 {
			return nil
		}
		samples = recentRates(samples, rateCapacity)
		var last int64
		for _, s := range samples {
			if s.At <= last || s.At > now || s.Up < 0 || s.Down < 0 {
				return nil
			}
			last = s.At
		}
		return samples
	}
	a.rates.wanRates = restore(saved.WAN)
	// Called before starting the sampler goroutines.
	summary := a.sub.traffic.LatestSummary()
	summary.Rates = restore(saved.Mihomo)
	summary.ProxyRates = restore(saved.Proxy)
	summary.ProxyRatePending = len(summary.ProxyRates) > 0
}

func appendRate(series []RateSample, now time.Time, dt float64, tx, rx, prevTx, prevRx uint64) []RateSample {
	if dt < 0.2 || dt > 6 || tx < prevTx || rx < prevRx {
		return nil
	}
	series = recentRates(series, rateCapacity-1)
	return append(series, RateSample{At: now.UnixMilli(), Up: int64(float64(tx-prevTx)/dt + .5), Down: int64(float64(rx-prevRx)/dt + .5)})
}

type trafficTotals = model.TrafficTotals

// Use the same minute boundary and unfiltered counters as 24h analytics.
// The live header needs neither domain rankings nor another client poll.
// Total tracks the line counters (pppoe-wan RX/TX) when they are recorded, so
// the header matches what the ISP billed; Proxy stays mihomo's own total.
func (tc *TrafficCollector) totals24h(now time.Time) *trafficTotals {
	cutoff := tc.ClampWindowStart(now.Truncate(time.Minute).Add(-24*time.Hour).Unix(), now.Unix())
	tc.mu.RLock()
	defer tc.mu.RUnlock()
	var totals trafficTotals
	seen := false
	wanDown, wanUp := uint64(0), uint64(0)
	add := func(b *TrafficMinuteBucket) {
		if b == nil || b.MinuteUnix < cutoff {
			return
		}
		seen = true
		totals.Proxy += b.ProxyDown + b.ProxyUp
		totals.Total += b.ProxyDown + b.ProxyUp + b.DirectDown + b.DirectUp
		wanDown += b.WANDown
		wanUp += b.WANUp
	}
	for _, b := range tc.sealed {
		add(b)
	}
	add(tc.current)
	if !seen {
		return nil
	}
	// The persisted line series covers restarts; the bucket sum is only a
	// fallback for the first minutes after an upgrade.
	if d, u := tc.WanTotalsLocked(cutoff, now.Unix()); d+u > 0 {
		wanDown, wanUp = d, u
	}
	if wanDown+wanUp > 0 {
		totals.Total = wanDown + wanUp
	}
	return &totals
}

type WANHour = model.WANHour

func (a *Agent) recordWAN(t int64, sys SystemTelemetry) []WANHour {
	if !a.rates.wanProbeAt.IsZero() && a.rates.wanProbeOnline != sys.WanOnline {
		label := "WAN 断线"
		if sys.WanOnline {
			label = "WAN 已恢复"
		}
		a.sub.notify.publish("wan", "wan", label, "")
	}
	var lat float64
	if sys.WanLatencyMs != nil {
		lat = *sys.WanLatencyMs
	}
	a.rates.wanProbeAt, a.rates.wanProbeOnline, a.rates.wanLatencyMs = time.UnixMilli(t), sys.WanOnline, lat
	hour := t / 3600000
	for len(a.rates.wanHours) > 0 && a.rates.wanHours[0].Hour <= hour-24 {
		a.rates.wanHours = a.rates.wanHours[1:]
	}
	rolled := false
	if len(a.rates.wanHours) == 0 || a.rates.wanHours[len(a.rates.wanHours)-1].Hour != hour {
		a.rates.wanHours = append(a.rates.wanHours, WANHour{Hour: hour})
		rolled = true
	}
	h := &a.rates.wanHours[len(a.rates.wanHours)-1]
	h.Samples++
	if sys.WanOnline {
		h.Online++
	}
	if sys.WanLatencyMs != nil {
		h.MaxLatency = maxFloat(h.MaxLatency, *sys.WanLatencyMs)
	}
	// Persist on hour rollover or roughly every 5 minutes (20 x 15s samples) so restarts/reboots never lose 24h health
	if rolled || h.Samples == 1 || h.Samples%20 == 0 {
		snapshot := append([]WANHour(nil), a.rates.wanHours...)
		a.startWorker(func() { a.saveWANHours(snapshot) })
	}
	return a.rates.wanHours
}

// The proxy core does not always run under the name "mihomo": OpenClash ships
// it as /etc/openclash/clash. Accept any known candidate, but only when it
// resolves to exactly one process, so a wrong guess cannot report another
// daemon's memory.
var proxyCoreNames = []string{"mihomo", "clash", "nikki"}

func proxyCorePID() (int, string) {
	for _, exe := range proxyCoreNames {
		out, err := cmdOutputTimeout(time.Second, "pidof", exe)
		ids := strings.Fields(string(out))
		if err != nil || len(ids) != 1 {
			continue
		}
		pid, err := strconv.Atoi(ids[0])
		if err != nil || pid < 1 {
			continue
		}
		return pid, exe
	}
	return 0, ""
}

func readRSSMB(pid int) float64 {
	status, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(status), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == "kB" {
			kb, _ := strconv.ParseUint(fields[1], 10, 64)
			return round1(float64(kb) / 1024)
		}
	}
	return 0
}

// /connections may omit memory entirely. Only report the local process RSS
// when a single matching process can be identified.
func mihomoRSS() float64 {
	pid, _ := proxyCorePID()
	if pid < 1 {
		return 0
	}
	return readRSSMB(pid)
}

var (
	proxyCoreMu    sync.Mutex
	proxyCoreLabel string
	proxyCoreAt    time.Time
)

// proxyCoreStack describes the running core and how traffic reaches it, e.g.
// "OpenClash / redirect + tproxy". Empty when no core process is found.
func proxyCoreStack() string {
	proxyCoreMu.Lock()
	defer proxyCoreMu.Unlock()
	if time.Since(proxyCoreAt) < time.Minute {
		return proxyCoreLabel
	}
	label := ""
	if pid, exe := proxyCorePID(); pid > 0 {
		name := coreDisplayName(pid, exe)
		mode := coreStackMode(pid)
		switch {
		case name != "" && mode != "":
			label = name + " / " + mode
		case name != "":
			label = name
		}
	}
	proxyCoreLabel, proxyCoreAt = label, time.Now()
	return label
}

func coreDisplayName(pid int, exe string) string {
	bin := exe
	if raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline")); err == nil {
		if parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"); len(parts) > 0 && parts[0] != "" {
			bin = parts[0]
		}
	}
	lower := strings.ToLower(bin)
	switch {
	case strings.Contains(lower, "openclash"):
		return "OpenClash"
	case strings.Contains(lower, "nikki"):
		return "Mihomo"
	}
	return strings.ToLower(exe)
}

// coreStackMode reads the config the core was started with and reports the
// interception it actually declares: tun, redir, tproxy, or a combination.
func coreStackMode(pid int) string {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return ""
	}
	args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	path := ""
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "-f", "-c", "-config", "--config":
			path = args[i+1]
		}
	}
	if path == "" {
		return ""
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	tun, redirect, tproxy := false, false, false
	inTun := false
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inTun = trimmed == "tun:"
			if strings.HasPrefix(trimmed, "redir-port:") {
				redirect = true
			}
			if strings.HasPrefix(trimmed, "tproxy-port:") {
				tproxy = true
			}
			continue
		}
		if inTun && strings.ReplaceAll(trimmed, " ", "") == "enable:true" {
			tun = true
		}
	}
	switch {
	case tun:
		return "tun"
	case redirect && tproxy:
		return "redirect + tproxy"
	case redirect:
		return "redirect"
	case tproxy:
		return "tproxy"
	}
	return ""
}

// Compact snapshots omit the proxy catalog. Keep just the group selections
// so the Network page can still resolve the same exit as Proxy.
func groupSelections(proxies map[string]json.RawMessage) map[string]string {
	selections := make(map[string]string)
	for name, raw := range proxies {
		var p struct {
			Now string `json:"now"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Now != "" {
			selections[name] = p.Now
		}
	}
	return selections
}
