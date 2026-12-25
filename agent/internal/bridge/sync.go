package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"homelab-agent/internal/httpx"
	"homelab-agent/internal/store"
	"homelab-agent/internal/traffic"
)

func ResolveClientKeyAndIP(rawKey string, ipToMac, macToIPv4 map[string]string) (mac, ip string) {
	rawKey = strings.TrimSpace(rawKey)
	if rawKey == "" {
		return "", ""
	}
	if hw, err := net.ParseMAC(rawKey); err == nil && len(hw) == 6 {
		mac = strings.ToUpper(hw.String())
		if macToIPv4 != nil {
			ip = macToIPv4[mac]
		}
		return mac, ip
	}
	ip = rawKey
	if ipToMac != nil {
		mac = strings.ToUpper(strings.TrimSpace(ipToMac[ip]))
	}
	return mac, ip
}

// SyncSealedBucket writes one completed minute TrafficMinuteBucket into homelab-metrics.db
// using canonical MAC-first client_key and merging dual-stack IPv4/IPv6 addresses.
func SyncSealedBucket(h Host, bk *traffic.TrafficMinuteBucket) error {
	if h.DB == nil || bk == nil || bk.MinuteUnix <= 0 {
		return nil
	}
	var ipToMac, macToIPv4 map[string]string
	if h.SnapshotIPMaps != nil {
		ipToMac, macToIPv4 = h.SnapshotIPMaps()
	}

	clients, flows, countries := ConvertMinuteBucketForStore(bk, ipToMac, macToIPv4)
	if len(clients) == 0 && len(flows) == 0 && len(countries) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(h.baseCtx(), 5*time.Second)
	defer cancel()
	if err := h.DB.UpsertTrafficBatch(ctx, clients, flows, countries); err != nil {
		log.Printf("sqlite sync minute %d: %v", bk.MinuteUnix, err)
		return err
	}
	return nil
}

func ConvertMinuteBucketForStore(bk *traffic.TrafficMinuteBucket, ipToMac, macToIPv4 map[string]string) ([]store.ClientTrafficRow, []store.TrafficFlowRow, []store.CountryTrafficRow) {
	if bk == nil || bk.MinuteUnix <= 0 {
		return nil, nil, nil
	}
	clients := make([]store.ClientTrafficRow, 0, len(bk.Clients))
	for rawKey, st := range bk.Clients {
		if st == nil || rawKey == "" {
			continue
		}
		mac, ip := ResolveClientKeyAndIP(rawKey, ipToMac, macToIPv4)
		clients = append(clients, store.ClientTrafficRow{
			Granularity: store.GranularityMinute,
			Ts:          bk.MinuteUnix,
			ClientMAC:   mac,
			ClientIP:    ip,
			ProxyDown:   st.ProxyDown,
			ProxyUp:     st.ProxyUp,
			DirectDown:  st.DirectDown,
			DirectUp:    st.DirectUp,
			Conns:       st.Conns,
			TCPConns:    st.TCPConns,
			UDPConns:    st.UDPConns,
		})
	}

	var flows []store.TrafficFlowRow
	for rawKey, domMap := range bk.ClientDomains {
		mac, ip := ResolveClientKeyAndIP(rawKey, ipToMac, macToIPv4)
		for dom, st := range domMap {
			if st == nil || dom == "" {
				continue
			}
			flows = append(flows, store.TrafficFlowRow{
				Granularity: store.GranularityMinute,
				Ts:          bk.MinuteUnix,
				ClientMAC:   mac,
				ClientIP:    ip,
				Domain:      dom,
				Proxy:       st.Egress,
				Rule:        st.Rule,
				IsProxy:     st.IsProxy,
				DownBytes:   st.Down,
				UpBytes:     st.Up,
				Conns:       st.Conns,
			})
		}
	}

	countries := make([]store.CountryTrafficRow, 0, len(bk.Countries))
	for cc, cs := range bk.Countries {
		if cc == "" {
			continue
		}
		countries = append(countries, store.CountryTrafficRow{
			Granularity: store.GranularityMinute,
			Ts:          bk.MinuteUnix,
			Country:     cc,
			DirectBytes: cs.Direct,
			ProxyBytes:  cs.Proxy,
			DownBytes:   cs.Down,
			UpBytes:     cs.Up,
			Conns:       uint32(cs.Conns),
		})
	}
	return clients, flows, countries
}

func SyncClientEvents(h Host, evs []traffic.ClientEvent) {
	if h.DB == nil || len(evs) == 0 {
		return
	}
	rows := make([]store.EventRow, 0, len(evs))
	for _, ev := range evs {
		raw, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		entity := strings.ToUpper(strings.TrimSpace(ev.MAC))
		if entity == "" {
			entity = strings.TrimSpace(ev.IP)
		}
		rows = append(rows, store.EventRow{
			DedupKey:    fmt.Sprintf("client|%s|%d|%s|%s", entity, ev.Ts, ev.Kind, ev.Detail),
			Ts:          ev.Ts,
			TsMs:        ev.Ts * 1000,
			Category:    "client",
			Kind:        ev.Kind,
			EntityID:    entity,
			Summary:     ev.Detail,
			PayloadJSON: string(raw),
		})
	}
	if len(rows) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(h.baseCtx(), 5*time.Second)
	defer cancel()
	if err := h.DB.InsertEventsBatch(ctx, rows); err != nil {
		log.Printf("sqlite sync client events: %v", err)
	}
}

func SyncSpeedHistory(h Host, v any) {
	if raw, err := json.Marshal(v); err == nil {
		SyncSpeedHistoryJSON(h, raw)
	}
}

func SyncSpeedHistoryJSON(h Host, rawList []byte) {
	if h.DB == nil || len(rawList) == 0 {
		return
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(rawList, &rawItems); err != nil || len(rawItems) == 0 {
		return
	}
	rows := make([]store.SpeedtestRow, 0, len(rawItems))
	for _, raw := range rawItems {
		var it struct {
			ID        string   `json:"id"`
			Type      string   `json:"type"`
			TsMs      int64    `json:"tsMs"`
			DownMbps  float64  `json:"downMbps"`
			UpMbps    *float64 `json:"upMbps"`
			LatencyMs float64  `json:"latencyMs"`
			JitterMs  float64  `json:"jitterMs"`
			Target    string   `json:"target"`
		}
		if json.Unmarshal(raw, &it) != nil || it.ID == "" {
			continue
		}
		var upMbps float64
		if it.UpMbps != nil {
			upMbps = *it.UpMbps
		}
		rows = append(rows, store.SpeedtestRow{
			ID:          it.ID,
			TsMs:        it.TsMs,
			Mode:        it.Type,
			Target:      it.Target,
			DownMbps:    it.DownMbps,
			UpMbps:      upMbps,
			PingMs:      it.LatencyMs,
			JitterMs:    it.JitterMs,
			PayloadJSON: string(raw),
		})
	}
	if len(rows) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(h.baseCtx(), 5*time.Second)
	defer cancel()
	if err := h.DB.UpsertSpeedtestsBatch(ctx, rows); err != nil {
		return
	}
	keep := make([]string, 0, len(rows))
	for _, r := range rows {
		keep = append(keep, r.ID)
	}
	if err := h.DB.PruneSpeedtests(ctx, keep); err != nil {
		log.Printf("sqlite prune speedtests: %v", err)
	}
}

// SyncAlias mirrors a single MAC alias change (including clears) into SQLite.
func SyncAlias(h Host, mac, alias string) {
	if h.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.baseCtx(), 5*time.Second)
	defer cancel()
	if err := h.DB.SetDeviceAlias(ctx, mac, "lan", alias); err != nil {
		log.Printf("sqlite mirror client alias: %v", err)
	}
}

func SyncPolicy6(h Host, devStore, zoneStore any) {
	d, _ := json.Marshal(devStore)
	z, _ := json.Marshal(zoneStore)
	SyncPolicy6JSON(h, d, z)
}

func SyncPolicy6JSON(h Host, devRaw, zoneRaw []byte) {
	if h.DB == nil {
		return
	}
	var devStore struct {
		AntiRandomMAC bool                       `json:"antiRandomMac"`
		Devices       map[string]json.RawMessage `json:"devices"`
	}
	if err := json.Unmarshal(devRaw, &devStore); err != nil {
		log.Printf("sqlite mirror policy6 devStore unmarshal: %v", err)
	}

	var zoneStore struct {
		Rules []json.RawMessage `json:"rules"`
	}
	if err := json.Unmarshal(zoneRaw, &zoneStore); err != nil {
		log.Printf("sqlite mirror policy6 zoneStore unmarshal: %v", err)
	}

	ctx, cancel := context.WithTimeout(h.baseCtx(), 5*time.Second)
	defer cancel()

	pRows := make([]store.PolicyRow, 0, len(devStore.Devices))
	for mac, raw := range devStore.Devices {
		var d struct {
			Name            string  `json:"name"`
			IP              string  `json:"ip"`
			DownMbps        int     `json:"downMbps"`
			UpMbps          int     `json:"upMbps"`
			ScheduleEnabled bool    `json:"scheduleEnabled"`
			DailyQuotaGB    float64 `json:"dailyQuotaGb"`
			OverrideUntil   int64   `json:"overrideUntil"`
			Enabled         bool    `json:"enabled"`
			UpdatedAt       int64   `json:"updatedAt"`
		}
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		pRows = append(pRows, store.PolicyRow{
			MAC:             mac,
			Name:            d.Name,
			IP:              d.IP,
			DownMbps:        d.DownMbps,
			UpMbps:          d.UpMbps,
			ScheduleEnabled: d.ScheduleEnabled,
			DailyQuotaGB:    d.DailyQuotaGB,
			OverrideUntil:   d.OverrideUntil,
			Enabled:         d.Enabled,
			PayloadJSON:     string(raw),
			UpdatedAt:       d.UpdatedAt,
		})
	}
	_ = h.DB.ReplaceDevicePolicies(ctx, pRows)
	_ = h.DB.SetKV(ctx, "policy6:anti_random_mac", devStore.AntiRandomMAC, 0)

	zRows := make([]store.ZoneRuleRow, 0, len(zoneStore.Rules))
	for idx, raw := range zoneStore.Rules {
		var r struct {
			ID      string `json:"id"`
			SrcZone string `json:"srcZone"`
			DstZone string `json:"dstZone"`
			Action  string `json:"action"`
			Enabled bool   `json:"enabled"`
			Builtin bool   `json:"builtin"`
		}
		if json.Unmarshal(raw, &r) != nil {
			continue
		}
		zRows = append(zRows, store.ZoneRuleRow{
			ID:          r.ID,
			SrcZone:     r.SrcZone,
			DstZone:     r.DstZone,
			Action:      r.Action,
			Enabled:     r.Enabled,
			Builtin:     r.Builtin,
			SortOrder:   idx,
			PayloadJSON: string(raw),
			UpdatedAt:   time.Now().Unix(),
		})
	}
	_ = h.DB.ReplaceZoneRules(ctx, zRows)
}

// RefreshClientSparklinesLoop keeps a lightweight 30-minute persisted sparkline cache
// so /api/v1/telemetry hydrates every client's recent RX/TX history on first load.
func RefreshClientSparklinesLoop(ctx context.Context, h Host) {
	if h.DB == nil {
		return
	}
	refresh := func() {
		qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		sp, err := h.DB.QueryRecentClientSparklines(qCtx, 30, time.Now())
		if err != nil {
			return
		}
		if h.SetSparklines != nil {
			h.SetSparklines(sp)
		}
		if h.SetDayDownUp != nil {
			if du, err := h.DB.ClientDayDownUp(qCtx, time.Now()); err == nil {
				h.SetDayDownUp(du)
			}
		}
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
		refresh()
	}
	ticker := time.NewTicker(45 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}

// RegisterRoutes exposes SQLite-backed endpoints:
//   - GET /api/v1/clients/throughput?mac=...&ip=...&window=1h|6h|24h|7d|30d|90d
//   - GET /api/v1/system/db-stats
func RegisterRoutes(mux *http.ServeMux, h Host) {
	mux.HandleFunc("GET /api/v1/clients/throughput", func(w http.ResponseWriter, r *http.Request) {
		HandleClientsThroughput(w, r, h)
	})
	mux.HandleFunc("GET /api/v1/system/db-stats", func(w http.ResponseWriter, r *http.Request) {
		HandleDBStats(w, r, h)
	})
}

func HandleClientsThroughput(w http.ResponseWriter, r *http.Request, h Host) {
	mac := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("mac")))
	ip := strings.TrimSpace(r.URL.Query().Get("ip"))
	window := strings.TrimSpace(r.URL.Query().Get("window"))
	if window == "" {
		window = "24h"
	}
	if mac == "" && ip != "" && h.LookupIPToMAC != nil {
		mac = h.LookupIPToMAC(ip)
	}

	now := time.Now().In(cstZone)
	if h.DB == nil {
		httpx.WriteJSON(w, store.ClientThroughputResponse{
			OK:            true,
			Window:        window,
			RetentionDays: store.RetentionDays,
			MAC:           mac,
			IP:            ip,
			Points:        []store.ClientThroughputPoint{},
		})
		return
	}
	resp, err := h.DB.QueryClientThroughput(r.Context(), mac, ip, window, now)
	if err != nil {
		log.Printf("handleClientsThroughput query failed: %v", err)
		httpx.WriteAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "throughput query failed")
		return
	}
	// Fold the live in-progress minute from memory into the rightmost bucket so
	// the latest bar reflects up-to-the-second traffic before the minute seals.
	foldLiveMinuteIntoThroughput(h, &resp, mac, ip)
	httpx.WriteJSON(w, resp)
}

func HandleDBStats(w http.ResponseWriter, r *http.Request, h Host) {
	if h.DB == nil {
		httpx.WriteJSON(w, map[string]any{"ok": false, "error": "sqlite store disabled"})
		return
	}
	httpx.WriteJSON(w, map[string]any{
		"ok":    true,
		"stats": h.DB.Stats(r.Context()),
	})
}

func foldLiveMinuteIntoThroughput(h Host, resp *store.ClientThroughputResponse, mac, ip string) {
	if h.Traffic == nil || resp == nil || len(resp.Points) == 0 {
		return
	}
	var ipToMac, macToIPv4 map[string]string
	if h.SnapshotIPMaps != nil {
		ipToMac, macToIPv4 = h.SnapshotIPMaps()
	}

	targetKey := store.CanonicalClientKey(mac, ip)
	if targetKey == "" {
		return
	}

	h.Traffic.Mu.Lock()
	if h.Traffic.BeforeLocked != nil {
		h.Traffic.BeforeLocked()
	}
	cur := h.Traffic.Current
	if cur == nil {
		h.Traffic.Mu.Unlock()
		return
	}
	var addDown, addUp, addProxy, addDirect uint64
	var addConns uint32
	curTs := cur.MinuteUnix
	for rawKey, st := range cur.Clients {
		if st == nil {
			continue
		}
		rmac, rip := ResolveClientKeyAndIP(rawKey, ipToMac, macToIPv4)
		if store.CanonicalClientKey(rmac, rip) == targetKey {
			addDown += st.ProxyDown + st.DirectDown
			addUp += st.ProxyUp + st.DirectUp
			addProxy += st.ProxyDown + st.ProxyUp
			addDirect += st.DirectDown + st.DirectUp
			addConns += st.Conns
		}
	}
	h.Traffic.Mu.Unlock()

	if addDown == 0 && addUp == 0 {
		return
	}
	last := &resp.Points[len(resp.Points)-1]
	if curTs >= last.Ts && curTs < last.Ts+int64(resp.StepSec) {
		last.DownBytes += addDown
		last.UpBytes += addUp
		last.ProxyBytes += addProxy
		last.DirectBytes += addDirect
		last.Conns += addConns
		elapsed := float64(time.Now().Unix() - curTs)
		if elapsed < 5 {
			elapsed = 5
		}
		if elapsed > float64(resp.StepSec) {
			elapsed = float64(resp.StepSec)
		}
		liveDownMbps := float64(addDown) * 8.0 / elapsed / 1e6
		liveUpMbps := float64(addUp) * 8.0 / elapsed / 1e6
		stepDownMbps := float64(last.DownBytes) * 8.0 / float64(resp.StepSec) / 1e6
		stepUpMbps := float64(last.UpBytes) * 8.0 / float64(resp.StepSec) / 1e6
		if liveDownMbps > stepDownMbps && resp.StepSec == 60 {
			last.DownMbps = float64(int(liveDownMbps*1000)) / 1000
		} else {
			last.DownMbps = float64(int(stepDownMbps*1000)) / 1000
		}
		if liveUpMbps > stepUpMbps && resp.StepSec == 60 {
			last.UpMbps = float64(int(liveUpMbps*1000)) / 1000
		} else {
			last.UpMbps = float64(int(stepUpMbps*1000)) / 1000
		}
		if last.DownMbps > last.PeakDownMbps {
			last.PeakDownMbps = last.DownMbps
		}
		if last.UpMbps > last.PeakUpMbps {
			last.PeakUpMbps = last.UpMbps
		}
		resp.TotalDownBytes += addDown
		resp.TotalUpBytes += addUp
		if last.PeakDownMbps > resp.PeakDownMbps {
			resp.PeakDownMbps = last.PeakDownMbps
		}
		if last.PeakUpMbps > resp.PeakUpMbps {
			resp.PeakUpMbps = last.PeakUpMbps
		}
	}
}
