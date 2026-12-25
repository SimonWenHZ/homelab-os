package main

import (
	"context"
	"encoding/json"
	"fmt"
	"homelab-agent/internal/sysx"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

func readTailscaleLive() TailscaleTelemetry {
	out := TailscaleTelemetry{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	raw, err := sysx.Command(ctx, "tailscale", "status", "--json").Output()
	if err != nil {
		return out
	}
	var parsed struct {
		Version      string `json:"Version"`
		BackendState string `json:"BackendState"`
		Self         struct {
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Self"`
		Peer map[string]struct {
			Online  bool   `json:"Online"`
			CurAddr string `json:"CurAddr"`
		} `json:"Peer"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return out
	}
	out.Version = parsed.Version
	out.Online = parsed.BackendState == "Running"
	if len(parsed.Self.TailscaleIPs) > 0 {
		out.IP = parsed.Self.TailscaleIPs[0]
	}
	for _, p := range parsed.Peer {
		if !p.Online {
			continue
		}
		if p.CurAddr != "" {
			out.DirectPeers++
		} else {
			out.RelayPeers++
		}
	}
	return out
}

func readHostServices() []HostServiceTelemetry {
	defs := []struct {
		id   string
		name string
	}{
		{"dnsmasq", "Dnsmasq DNS / DHCP"},
		// 代理内核的 init 脚本随插件封装不同：OpenClash 是 openclash，早期 Nikki 封装是 nikki。
		// 谁存在就报谁，名称用该插件自己的叫法，不再挂别人的名字。
		{"openclash", "OpenClash 代理内核"},
		{"nikki", "Mihomo 代理内核"},
		{"tailscale", "Tailscale 外网救援"},
		{"sqm", "SQM CAKE 防膨胀"},
		{"dockerd", "Docker 引擎"},
		{"uhttpd", "LuCI 管理后台"},
		{"dropbear", "Dropbear SSH"},
	}
	var res []HostServiceTelemetry
	proxySeen := false
	for _, d := range defs {
		initPath := "/etc/init.d/" + d.id
		if _, err := os.Stat(initPath); err != nil {
			continue
		}
		if d.id == "openclash" || d.id == "nikki" {
			// 两种封装同时可能装过，只报实际在用的那一个。
			if proxySeen {
				continue
			}
			proxySeen = true
		}
		running := false
		if out, err := cmdCombinedTimeout(3*time.Second, initPath, "status"); err == nil {
			if strings.Contains(strings.ToLower(string(out)), "running") {
				running = true
			}
		}
		enabled := cmdRunTimeout(3*time.Second, initPath, "enabled") == nil
		res = append(res, HostServiceTelemetry{
			ID:      d.id,
			Name:    d.name,
			Running: running,
			Enabled: enabled,
		})
	}
	return res
}

func detectWanL3Device() string {
	if dev := currentWanDevice(); dev != "" {
		return dev
	}
	return "pppoe-wan"
}

// SQM writes require the device reported by the router, never a guessed name.
func currentWanDevice() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := sysx.Command(ctx, "ubus", "call", "network.interface.wan", "status").Output()
	if err == nil {
		var st struct {
			L3Device string `json:"l3_device"`
		}
		if json.Unmarshal(out, &st) == nil && st.L3Device != "" {
			return st.L3Device
		}
	}
	return ""
}

func readSQMConfig() SQMTelemetry {
	dev := currentWanDevice()
	if !regexpIface(dev) {
		return SQMTelemetry{}
	}
	out, err := cmdOutputTimeout(4*time.Second, "uci", "show", "sqm")
	if err != nil {
		return SQMTelemetry{}
	}
	st := parseSQMMode(string(out), dev)
	if st.Conflict != "" {
		return SQMTelemetry{}
	}
	return SQMTelemetry{Iface: st.Iface, Enabled: st.Mode != sqmOff, DownKbps: st.DownKbps, UpKbps: st.UpKbps, Qdisc: st.Qdisc}
}

func readInitdEnabled(service string) (bool, error) {
	err := cmdRunTimeout(3*time.Second, "/etc/init.d/"+service, "enabled")
	if err == nil {
		return true, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func (a *Agent) fetchDockerStats() map[string]dockerStatSample {
	res := make(map[string]dockerStatSample)
	ctx, cancel := context.WithTimeout(a.life.ctx, 6*time.Second)
	defer cancel()
	listReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/json", nil)
	if err != nil {
		return res
	}
	resp, err := a.life.dockerClient.Do(listReq)
	if err != nil {
		return res
	}
	defer resp.Body.Close()
	var containers []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
	}
	if json.NewDecoder(resp.Body).Decode(&containers) != nil {
		return res
	}
	activeIDs := make(map[string]struct{}, len(containers))
	type statOut struct {
		shortID string
		sample  dockerStatSample
	}
	outCh := make(chan statOut, len(containers))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, c := range containers {
		if ctx.Err() != nil {
			break
		}
		shortID := c.ID
		if len(shortID) > 12 {
			shortID = shortID[:12]
		}
		activeIDs[shortID] = struct{}{}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		res[shortID] = dockerStatSample{Name: name}
		wg.Add(1)
		go func(cid, sid, cname string) {
			defer recoverTask("docker_stats")
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			sReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://docker/containers/%s/stats?stream=false&one-shot=true", cid), nil)
			if err != nil {
				return
			}
			sResp, err := a.life.dockerClient.Do(sReq)
			if err != nil {
				return
			}
			defer sResp.Body.Close()
			var st struct {
				MemoryStats struct {
					Usage uint64 `json:"usage"`
					Limit uint64 `json:"limit"`
					Stats struct {
						InactiveFile uint64 `json:"inactive_file"`
						Cache        uint64 `json:"cache"`
					} `json:"stats"`
				} `json:"memory_stats"`
				CPUStats struct {
					CPUUsage struct {
						TotalUsage uint64 `json:"total_usage"`
					} `json:"cpu_usage"`
					SystemCPUUsage uint64 `json:"system_cpu_usage"`
					OnlineCPUs     uint64 `json:"online_cpus"`
				} `json:"cpu_stats"`
				PreCPUStats struct {
					CPUUsage struct {
						TotalUsage uint64 `json:"total_usage"`
					} `json:"cpu_usage"`
					SystemCPUUsage uint64 `json:"system_cpu_usage"`
				} `json:"precpu_stats"`
				Networks map[string]struct {
					RxBytes uint64 `json:"rx_bytes"`
					TxBytes uint64 `json:"tx_bytes"`
				} `json:"networks"`
			}
			if json.NewDecoder(sResp.Body).Decode(&st) != nil {
				return
			}
			memUsed := st.MemoryStats.Usage
			cache := st.MemoryStats.Stats.InactiveFile
			if cache == 0 {
				cache = st.MemoryStats.Stats.Cache
			}
			if memUsed > cache {
				memUsed -= cache
			}
			var cpuPct float64
			curCPU := st.CPUStats.CPUUsage.TotalUsage
			curSys := st.CPUStats.SystemCPUUsage
			a.cache.mu.Lock()
			prev, hasPrev := a.cache.dockerPrevCPU[sid]
			a.cache.dockerPrevCPU[sid] = [2]uint64{curCPU, curSys}
			a.cache.mu.Unlock()
			if hasPrev && curCPU >= prev[0] && curSys > prev[1] {
				cpuDelta := float64(curCPU - prev[0])
				sysDelta := float64(curSys - prev[1])
				cpus := float64(st.CPUStats.OnlineCPUs)
				if cpus <= 0 {
					cpus = 4
				}
				cpuPct = round1((cpuDelta / sysDelta) * cpus * 100.0)
			} else if st.PreCPUStats.SystemCPUUsage > 0 && curCPU >= st.PreCPUStats.CPUUsage.TotalUsage && curSys > st.PreCPUStats.SystemCPUUsage {
				cpuDelta := float64(curCPU - st.PreCPUStats.CPUUsage.TotalUsage)
				sysDelta := float64(curSys - st.PreCPUStats.SystemCPUUsage)
				cpus := float64(st.CPUStats.OnlineCPUs)
				if cpus <= 0 {
					cpus = 4
				}
				cpuPct = round1((cpuDelta / sysDelta) * cpus * 100.0)
			}
			sample := dockerStatSample{
				CPUPct:     cpuPct,
				MemMB:      round1(float64(memUsed) / (1024 * 1024)),
				MemLimitMB: round1(float64(st.MemoryStats.Limit) / (1024 * 1024)),
				Name:       cname,
				Sampled:    true,
				HasNet:     len(st.Networks) > 0,
			}
			for _, n := range st.Networks {
				sample.NetRx += n.RxBytes
				sample.NetTx += n.TxBytes
			}
			outCh <- statOut{shortID: sid, sample: sample}
		}(c.ID, shortID, name)
	}
	wg.Wait()
	close(outCh)
	for item := range outCh {
		res[item.shortID] = item.sample
	}
	// Prune stale container IDs so dockerPrevCPU never grows unbounded across recreations.
	a.cache.mu.Lock()
	for id := range a.cache.dockerPrevCPU {
		if _, ok := activeIDs[id]; !ok {
			delete(a.cache.dockerPrevCPU, id)
		}
	}
	a.cache.mu.Unlock()
	(dockerBridge{a}).observeDockerStats(res)
	return res
}
