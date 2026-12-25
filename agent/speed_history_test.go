package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/showwin/speedtest-go/speedtest"
	"homelab-agent/internal/config"
	gw "homelab-agent/internal/gateway"
)

func TestSpeedHistorySamples(t *testing.T) {
	installTestSite(t)
	dir := t.TempDir()
	a := &Agent{life: agentLifecycle{cfg: Config{DataDir: dir, StaticDir: dir}}, sub: agentSubsystems{traffic: NewTrafficCollector(dir)}}
	// routes() starts background workers and opens the store in dir. Stop both before cleanup.
	a.life.ctx, a.life.cancel = context.WithCancel(context.Background())
	t.Cleanup(func() {
		a.life.cancel()
		a.life.workers.Wait()
		(dbBridge{a}).closeSQLiteStore()
	})
	if _, err := a.appendSpeedHistory(SpeedHistoryItem{Type: "wan", Target: "old", DownMbps: 50}); err != nil {
		t.Fatal(err)
	}
	handler := a.routes()
	post := func(payload string, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/speed-history", strings.NewReader(payload))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Host = "console.example"
		req.Header.Set("Origin", "http://console.example")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("post: %d %s", w.Code, w.Body.String())
		}
	}
	post(`{"type":"lan","downMbps":9,"upMbps":7,"downBytes":5000000,"upBytes":3000000,"downSamples":[{"ms":180,"mbps":8},{"ms":475,"mbps":10}],"upSamples":[{"ms":150,"mbps":7}]}`, http.StatusOK)
	for _, invalid := range []string{
		`[{"ms":0,"mbps":-1}]`, `[{"ms":-1,"mbps":10}]`, `[{"ms":200,"mbps":11},{"ms":199,"mbps":12}]`,
		`[{"ms":1,"mbps":100001}]`,
	} {
		post(`{"type":"lan","downSamples":`+invalid+`}`, http.StatusBadRequest)
	}
	post(`{"type":"lan","downBytes":-1}`, http.StatusBadRequest)
	post(`{"type":"lan","upBytes":2000000000000}`, http.StatusBadRequest)
	req := httptest.NewRequest("GET", "/api/v1/speed-history", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Host = "console.example"
	req.Header.Set("Origin", "http://console.example")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	var saved struct {
		Items []SpeedHistoryItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if len(saved.Items) != 2 || saved.Items[1].DownSamples != nil || saved.Items[1].UpSamples != nil || saved.Items[1].DownMbps != 50 {
		t.Fatalf("legacy record or validation changed: %v", saved.Items)
	}
	if saved.Items[0].DownBytes != 5000000 || saved.Items[0].UpBytes != 3000000 || saved.Items[1].DownBytes != 0 {
		t.Fatalf("data used lost or invented: %+v", saved.Items)
	}
	if !reflect.DeepEqual(saved.Items[0].DownSamples, SpeedSamples{{Ms: 180, Mbps: 8}, {Ms: 475, Mbps: 10}}) ||
		!reflect.DeepEqual(saved.Items[0].UpSamples, SpeedSamples{{Ms: 150, Mbps: 7}}) {
		t.Fatalf("timing or direction lost: %v", saved.Items[0])
	}
}

func TestSpeedSamplerKeepsStallsAndLastInterval(t *testing.T) {
	start := time.Now()
	var samples SpeedSamples
	record := speedSampler(start, func(p SpeedSample) { samples = append(samples, p) })
	record(start.Add(20*time.Millisecond), 1, false)
	record(start.Add(200*time.Millisecond), 1000000, false)
	record(start.Add(400*time.Millisecond), 1000000, false)
	record(start.Add(450*time.Millisecond), 1100000, true)
	if !reflect.DeepEqual(samples, SpeedSamples{{Ms: 200, Mbps: 40}, {Ms: 400, Mbps: 0}, {Ms: 450, Mbps: 16}}) {
		t.Fatalf("incomplete transfer: %v", samples)
	}
}

func TestWANUploadSlidingSamplerEliminatesChunkZeros(t *testing.T) {
	start := time.Now()
	var samples SpeedSamples
	record := wanSpeedSampler(start, 1600*time.Millisecond, 180*time.Millisecond, func(p SpeedSample) {
		samples = append(samples, p)
	})
	// Simulate 11 MB kernel TCP buffer prefill at 200ms, followed by 1 MB chunked ~45 Mbps upload
	// where alternate 200ms ticks see 0 bytes or 2 MB chunks.
	const mb = int64(1000 * 1000)
	totals := []int64{
		11 * mb, // 200ms: SO_SNDBUF prefill (warmup baseline)
		12 * mb, // 400ms (+1 MB)
		13 * mb, // 600ms (+1 MB)
		13 * mb, // 800ms (+0 MB)
		15 * mb, // 1000ms (+2 MB)
		15 * mb, // 1200ms (+0 MB)
		17 * mb, // 1400ms (+2 MB)
		17 * mb, // 1600ms (+0 MB)
		19 * mb, // 1800ms (+2 MB)
		19 * mb, // 2000ms (+0 MB)
		21 * mb, // 2200ms (+2 MB)
	}
	for i, tot := range totals {
		record(start.Add(time.Duration(i+1)*200*time.Millisecond), tot, false)
	}
	if len(samples) < 8 {
		t.Fatalf("expected >=8 samples, got %v", samples)
	}
	for _, s := range samples {
		if s.Mbps == 0 || s.Mbps > 100 {
			t.Fatalf("unexpected sawtooth zero or prefill burst in upload samples: %v", samples)
		}
	}
	// If upload genuinely stalls for the full 1.6s+ window, must honestly report 0 Mbps.
	lastTot := totals[len(totals)-1]
	for k := 1; k <= 10; k++ {
		record(start.Add(time.Duration(len(totals)+k)*200*time.Millisecond), lastTot, false)
	}
	if got := samples[len(samples)-1].Mbps; got != 0 {
		t.Fatalf("expected 0 Mbps after full 1.6s stall, got %.1f", got)
	}
}

func TestWANTransferSamples(t *testing.T) {
	// Exercise the same engine and stream encoder against a local target only.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(25 * time.Millisecond)
		if r.Method == http.MethodPost {
			buf := make([]byte, 64<<10)
			for {
				if _, err := r.Body.Read(buf); err != nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			return
		}
		_, _ = w.Write(make([]byte, 256<<10))
	}))
	defer target.Close()
	meter := &gw.TrafficMeter{}
	client := newWANClient(1, meter)
	client.SetCaptureTime(time.Second)
	server, err := client.CustomServer(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	// The downstream figure now arrives from the public-mirror measurement, so the
	// upload half is exercised with a fixed one.
	down := gw.WANDownloadResult{Mbps: 321.5, Source: "清华 TUNA"}
	if err := measureWAN(server, "local", meter, json.NewEncoder(&buf), down); err != nil {
		t.Fatal(err)
	}
	result, _, up, err := readWANEvents(&buf, nil)
	if err != nil {
		t.Fatal(err)
	}
	samples := map[string]SpeedSamples{"up": up}
	if result == nil || !result.HasResult || result.UpMbps <= 0 || result.DownMbps != down.Mbps || !result.DownLowerBound || result.DownSource != down.Source {
		t.Fatalf("missing result: %+v", result)
	}
	// Everything the library counted crossed our sockets, plus HTTP overhead.
	if result.UpBytes < 64<<10 {
		t.Fatalf("data used is incomplete: down=%d up=%d", result.DownBytes, result.UpBytes)
	}
	for _, dir := range []string{"up"} {
		points := samples[dir]
		if len(points) < 3 || !points.Valid() || points[len(points)-1].Ms < 900 {
			t.Fatalf("bad %s samples: %v", dir, points)
		}
	}
}

func TestWANRetryDiscardsFailedTransfer(t *testing.T) {
	var buf bytes.Buffer
	out := json.NewEncoder(&buf)
	for _, ev := range []wanEvent{
		{Phase: "down", SpeedSample: SpeedSample{Ms: 200, Mbps: 999}},
		{Phase: "up", SpeedSample: SpeedSample{Ms: 205, Mbps: 1}},
		{Phase: "retry"},
		{Phase: "down", SpeedSample: SpeedSample{Ms: 210, Mbps: 105}},
		{Phase: "up", SpeedSample: SpeedSample{Ms: 215, Mbps: 42}},
		{Phase: "done", Result: &SpeedTestResult{HasResult: true, Server: "backup"}},
	} {
		if err := out.Encode(ev); err != nil {
			t.Fatal(err)
		}
	}
	var phases []string
	res, down, up, err := readWANEvents(&buf, func(ev wanEvent) { phases = append(phases, ev.Phase) })
	if err != nil || res == nil || res.Server != "backup" || !reflect.DeepEqual(down, SpeedSamples{{Ms: 210, Mbps: 105}}) || !reflect.DeepEqual(up, SpeedSamples{{Ms: 215, Mbps: 42}}) ||
		!reflect.DeepEqual(phases, []string{"down", "up", "retry", "down", "up"}) {
		t.Fatalf("unexpected retry stream %+v %v %v %v %v", res, down, up, phases, err)
	}
}

func TestSelectFallbackWANServersPrefersOwnCarrierAndRegion(t *testing.T) {
	servers := speedtest.Servers{
		{ID: "3633", Name: "Shanghai", Sponsor: "China Telecom"},
		{ID: "9001", Name: "Kunshan", Sponsor: "Duke Kunshan University"},
		{ID: "9002", Name: "Beijing", Sponsor: "China Telecom"},
		{ID: "9003", Name: "Hangzhou", Sponsor: "China Telecom 5G"},
		{ID: "9004", Name: "Suzhou", Sponsor: "China Unicom"},
	}
	site := config.SpeedTestConfig{ServerID: "3633", PreferredRegions: []string{"Hangzhou", "suzhou"}}
	const isp = "China Telecom"
	picked := selectFallbackWANServers(servers, site, isp)
	if len(picked) != 1 || picked[0].ID != "9003" {
		t.Fatalf("expected Hangzhou China Telecom (9003), got %+v", picked)
	}
	// Without East China Telecom, falls back to other Telecom before Unicom/campus.
	picked2 := selectFallbackWANServers(speedtest.Servers{servers[0], servers[1], servers[2], servers[4]}, site, isp)
	if len(picked2) != 1 || picked2[0].ID != "9002" {
		t.Fatalf("expected Beijing China Telecom (9002), got %+v", picked2)
	}
	// Without any Telecom, skips campus node and picks major ISP.
	picked3 := selectFallbackWANServers(speedtest.Servers{servers[0], servers[1], servers[4]}, site, isp)
	if len(picked3) != 1 || picked3[0].ID != "9004" {
		t.Fatalf("expected Suzhou China Unicom (9004), got %+v", picked3)
	}
	// Another carrier's customer gets their own network, not a built-in favourite.
	picked4 := selectFallbackWANServers(servers, config.SpeedTestConfig{}, "China Unicom")
	if len(picked4) != 1 || picked4[0].ID != "9004" {
		t.Fatalf("expected the user's own carrier (9004), got %+v", picked4)
	}
	// Outside China every ordinary server stays a candidate, nearest wins later.
	picked5 := selectFallbackWANServers(speedtest.Servers{{ID: "1", Name: "Paris", Sponsor: "Example ISP"}, {ID: "2", Name: "Lyon", Sponsor: "Example Mobile"}}, config.SpeedTestConfig{}, "Example ISP")
	if len(picked5) != 2 {
		t.Fatalf("expected both servers, got %+v", picked5)
	}
}
