package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/model"
	"homelab-agent/internal/sysx"
)

// Downstream is measured against public mirror images instead of speedtest.net:
// the mirrors are reached directly on a domestic line, while most speedtest.net
// sponsors throttle a single stream or sit behind a proxy hop. A single TCP
// stream against a mirror that can fill the line is therefore the honest
// ceiling, and the figure is reported as a lower bound.
const (
	wanDownloadWarmup  = 2500 * time.Millisecond
	wanDownloadMeasure = 8 * time.Second
	wanDownloadBudget  = 22 * time.Second
	wanDownloadStall   = 3 * time.Second
	// wanDownloadStartPC reads from this percentage into the image so the run
	// never starts against a cached head or a partially warm CDN edge.
	wanDownloadStartPC = 35
	wanDownloadUA      = "Mozilla/5.0 (compatible; homelab-os speedtest)"
)

const wanDownloadISO = "/ubuntu-releases/24.04/ubuntu-24.04.5-live-server-amd64.iso"

// defaultWANDownloadSources is used when site.json does not define its own list:
// the fastest mirror measured from a domestic line first, then two independent
// backups that keep working when one operator is having a bad day.
func defaultWANDownloadSources() []config.SpeedTestSource {
	return []config.SpeedTestSource{
		{Name: "Tsinghua TUNA", URL: "https://mirrors.tuna.tsinghua.edu.cn" + wanDownloadISO, UserAgent: wanDownloadUA},
		{Name: "Huawei Cloud", URL: "https://mirrors.huaweicloud.com" + wanDownloadISO, UserAgent: wanDownloadUA},
		{Name: "USTC", URL: "https://mirrors.ustc.edu.cn" + wanDownloadISO, UserAgent: wanDownloadUA},
	}
}

// wanDownloadSources resolves the configured list, filling in a default user
// agent because some mirrors reject clients without one.
func wanDownloadSources(site config.SpeedTestConfig) []config.SpeedTestSource {
	out := make([]config.SpeedTestSource, 0, len(site.DownloadSources))
	for _, src := range site.DownloadSources {
		if strings.TrimSpace(src.URL) == "" {
			continue
		}
		if strings.TrimSpace(src.UserAgent) == "" {
			src.UserAgent = wanDownloadUA
		}
		if strings.TrimSpace(src.Name) == "" {
			src.Name = sourceHost(src.URL)
		}
		out = append(out, src)
	}
	if len(out) == 0 {
		return defaultWANDownloadSources()
	}
	return out
}

func sourceHost(raw string) string {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	if idx := strings.IndexAny(trimmed, "/?"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return trimmed
}

// WANDownloadResult carries the measured rate plus the mirror it came from.
type WANDownloadResult struct {
	Mbps   float64
	Source string
}

// Label describes the source for the result card, e.g. "清华 TUNA ISO".
func (r WANDownloadResult) Label() string {
	if r.Source == "" {
		return "ISO"
	}
	return r.Source
}

// MeasureWANDownload walks the mirror list until one produces a stable sample.
func MeasureWANDownload(ctx context.Context, site config.SpeedTestConfig, meter *TrafficMeter, output *json.Encoder) (WANDownloadResult, error) {
	sources := wanDownloadSources(site)
	deadline := time.Now().Add(wanDownloadBudget)
	var lastErr error
	for i, src := range sources {
		if err := ctx.Err(); err != nil {
			return WANDownloadResult{}, err
		}
		if i > 0 && time.Now().After(deadline) {
			break
		}
		res, err := measureWANDownloadSource(ctx, src, meter, output)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if i+1 < len(sources) && time.Now().Before(deadline) {
			if encErr := output.Encode(WANEvent{Phase: "retry", Message: fmt.Sprintf("下载测速源 %s 不可用，切换下一个镜像...", src.Name)}); encErr != nil {
				return WANDownloadResult{}, encErr
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no download source is reachable")
	}
	return WANDownloadResult{}, lastErr
}

func measureWANDownloadSource(ctx context.Context, src config.SpeedTestSource, meter *TrafficMeter, output *json.Encoder) (WANDownloadResult, error) {
	dialer := &net.Dialer{Timeout: 6 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext:         meter.wrap(dialer.DialContext),
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 6 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	size, err := probeWANDownloadSize(ctx, client, src)
	if err != nil {
		return WANDownloadResult{}, err
	}
	start := int64(0)
	if size > 0 {
		start = size * wanDownloadStartPC / 100
	}
	body, err := openWANDownload(ctx, client, src, start)
	if err != nil {
		return WANDownloadResult{}, err
	}
	defer body.Close()

	var read atomic.Int64
	started := time.Now()
	var warmed bool
	var baselineAt time.Time
	var baselineBytes int64
	record := WANSpeedSampler(started, 400*time.Millisecond, wanDownloadWarmup, func(point model.SpeedSample) {
		_ = output.Encode(WANEvent{Phase: "down", SpeedSample: point})
	})
	lastMove := started
	buf := make([]byte, 256*1024)
	var mbps float64
	for {
		if err := ctx.Err(); err != nil {
			return WANDownloadResult{}, err
		}
		n, readErr := body.Read(buf)
		now := time.Now()
		if n > 0 {
			read.Add(int64(n))
			lastMove = now
		}
		total := read.Load()
		if !warmed && now.Sub(started) >= wanDownloadWarmup {
			warmed = true
			baselineAt = now
			baselineBytes = total
		}
		if warmed {
			if elapsed := now.Sub(baselineAt); elapsed >= wanDownloadMeasure {
				measured := total - baselineBytes
				if measured < 1<<20 {
					return WANDownloadResult{}, fmt.Errorf("%s: only %d bytes inside the measurement window", src.Name, measured)
				}
				mbps = sysx.Round1(float64(measured) * 8 / 1e6 / elapsed.Seconds())
				break
			}
			record(now, total, false)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) && warmed && total-baselineBytes >= 1<<20 {
				elapsed := now.Sub(baselineAt)
				mbps = sysx.Round1(float64(total-baselineBytes) * 8 / 1e6 / elapsed.Seconds())
				break
			}
			return WANDownloadResult{}, fmt.Errorf("%s: read interrupted: %w", src.Name, readErr)
		}
		if now.Sub(lastMove) > wanDownloadStall {
			return WANDownloadResult{}, fmt.Errorf("%s: transfer stalled", src.Name)
		}
	}
	_ = output.Encode(WANEvent{Phase: "down", SpeedSample: model.SpeedSample{
		Ms:   time.Since(started).Milliseconds(),
		Mbps: mbps,
	}})
	return WANDownloadResult{Mbps: mbps, Source: src.Name}, nil
}

// probeWANDownloadSize asks for one byte so the start offset can land in the
// middle of the image. Mirrors that ignore Range report 0 and are read from the
// beginning instead.
func probeWANDownloadSize(ctx context.Context, client *http.Client, src config.SpeedTestSource) (int64, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, src.URL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("User-Agent", src.UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if idx := strings.LastIndex(resp.Header.Get("Content-Range"), "/"); idx >= 0 {
			if n, err := strconv.ParseInt(strings.TrimSpace(resp.Header.Get("Content-Range")[idx+1:]), 10, 64); err == nil && n > 0 {
				return n, nil
			}
		}
		return 0, nil
	case http.StatusOK:
		if resp.ContentLength > 0 {
			return resp.ContentLength, nil
		}
		return 0, nil
	default:
		return 0, fmt.Errorf("%s: HTTP %d", src.Name, resp.StatusCode)
	}
}

func openWANDownload(ctx context.Context, client *http.Client, src config.SpeedTestSource, start int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return nil, err
	}
	if start > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(start, 10)+"-")
	}
	req.Header.Set("User-Agent", src.UserAgent)
	req.Header.Set("Accept", "*/*")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d", src.Name, resp.StatusCode)
	}
	return resp.Body, nil
}
