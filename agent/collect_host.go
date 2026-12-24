package main

import (
	"bufio"
	"homelab-agent/internal/config"
	"homelab-agent/internal/sysx"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func readConntrackStats() (int, map[string]int) {
	perIP := make(map[string]int)
	f, err := os.Open("/proc/net/nf_conntrack")
	if err != nil {
		return -1, perIP
	}
	defer f.Close()
	total := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		total++
		for _, tok := range strings.Fields(line) {
			if ip, ok := strings.CutPrefix(tok, "src="); ok && isLANClientIP(ip, activeSite()) {
				perIP[ip]++
				break
			}
		}
	}
	return total, perIP
}

func readLanIPv4(site *config.SiteConfig) string {
	if site != nil {
		if gw := strings.TrimSpace(site.GatewayIP); gw != "" {
			if ip := net.ParseIP(gw); ip != nil && ip.To4() != nil {
				return ip.To4().String()
			}
		}
	}
	iface, err := net.InterfaceByName("br-lan")
	if err != nil || iface.Flags&net.FlagUp == 0 {
		return ""
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok {
			if ip4 := ipnet.IP.To4(); ip4 != nil && !ip4.IsLoopback() {
				return ip4.String()
			}
		}
	}
	return ""
}

func readWanIPv4() (string, bool) {
	modemIP := activeSite().ModemIP
	for _, ifName := range []string{"pppoe-wan", "eth0"} {
		iface, err := net.InterfaceByName(ifName)
		if err != nil || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				ip4 := ipnet.IP.To4()
				if ip4 != nil && !ip4.IsLoopback() {
					if ifName == "eth0" && modemIP != "" && ip4.String() == modemIP {
						continue
					}
					return ip4.String(), true
				}
			}
		}
	}
	return "", false
}

func (a *Agent) readSystem(conntrackTotal int) SystemTelemetry {
	facts := hostFacts()
	out := SystemTelemetry{
		Host:           a.siteConfig().HostDisplayName(),
		Model:          facts.model,
		CPUModel:       facts.cpuModel,
		NetControllers: facts.netCards,
		OSVersion:      a.life.osVersion,
		KernelVersion:  a.life.kernelVersion,
	}
	if conntrackTotal >= 0 {
		v := conntrackTotal
		out.ConntrackCount = &v
	}
	out.LanIP = readLanIPv4(a.siteConfig())
	out.WanIP, out.WanOnline = readWanIPv4()
	out.WanAddress = a.rates.wanAddress.Load().Current(out.WanIP, time.Now())

	a.rates.mu.Lock()
	out.WanLatencyMs, out.WanHopMs = a.rates.wanLatencies(time.Now())
	// Dialled in is not enough: the line can hold an address and carry nothing.
	out.WanOnline = out.WanOnline && !a.rates.lineDown(time.Now())
	if out.WanIP != "" && a.rates.wanISPCache.IP == out.WanIP && time.Since(time.Unix(a.rates.wanISPCache.UpdatedAt, 0)) < wanISPCacheTTL {
		out.WanISP = a.rates.wanISPCache.ISP
		out.WanASN = a.rates.wanISPCache.ASN
		out.WanCarrierID = a.rates.wanISPCache.CarrierID
	}
	a.rates.mu.Unlock()

	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			if f, err := strconv.ParseFloat(fields[0], 64); err == nil {
				out.UptimeSec = int64(f)
			}
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				out.Load1 = &v
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		var totalKB, availKB uint64
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "MemTotal:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					totalKB, _ = strconv.ParseUint(fields[1], 10, 64)
				}
			} else if strings.HasPrefix(line, "MemAvailable:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					availKB, _ = strconv.ParseUint(fields[1], 10, 64)
				}
			}
		}
		if totalKB > 0 {
			totalGB := round1(float64(totalKB) / (1024 * 1024))
			usedGB := round1(float64(totalKB-availKB) / (1024 * 1024))
			out.MemTotalGB = &totalGB
			out.MemUsedGB = &usedGB
		}
	}
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		a.rates.mu.Lock()
		for _, line := range strings.Split(string(b), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 5 {
				continue
			}
			var total, idle uint64
			for i := 1; i < len(fields); i++ {
				v, _ := strconv.ParseUint(fields[i], 10, 64)
				total += v
				if i == 4 || i == 5 {
					idle += v
				}
			}
			if fields[0] == "cpu" {
				if a.rates.prevCPUTotal > 0 && total > a.rates.prevCPUTotal {
					dt := float64(total - a.rates.prevCPUTotal)
					di := float64(idle - a.rates.prevCPUIdle)
					v := round1(maxFloat(0, (1.0-di/dt)*100.0))
					out.CPUPct = &v
				}
				a.rates.prevCPUTotal = total
				a.rates.prevCPUIdle = idle
			} else if strings.HasPrefix(fields[0], "cpu") {
				idx, err := strconv.Atoi(strings.TrimPrefix(fields[0], "cpu"))
				if err == nil && idx >= 0 && idx < 4 {
					if a.rates.prevCoreTotal[idx] > 0 && total > a.rates.prevCoreTotal[idx] {
						dt := float64(total - a.rates.prevCoreTotal[idx])
						di := float64(idle - a.rates.prevCoreIdle[idx])
						v := round1(maxFloat(0, (1.0-di/dt)*100.0))
						out.CPUCores[idx] = &v
					}
					a.rates.prevCoreTotal[idx] = total
					a.rates.prevCoreIdle[idx] = idle
				}
			}
		}
		a.rates.mu.Unlock()
	}
	out.TempC = readCPUTempCPtr("/sys/class/thermal/thermal_zone*")
	if b, err := os.ReadFile("/sys/class/powercap/intel-rapl:0/energy_uj"); err == nil {
		if uj, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil {
			now := time.Now()
			a.rates.mu.Lock()
			if !a.rates.prevRaplTime.IsZero() && uj >= a.rates.prevRaplUJ {
				dt := now.Sub(a.rates.prevRaplTime).Seconds()
				if dt > 0.2 {
					w := round1(float64(uj-a.rates.prevRaplUJ) / 1e6 / dt)
					out.CPUPowerW = &w
				}
			}
			a.rates.prevRaplUJ = uj
			a.rates.prevRaplTime = now
			a.rates.mu.Unlock()
		}
	}
	return out
}

// readCPUTempCPtr reads only an explicit CPU package thermal zone; if absent or unreadable,
// returns nil rather than fabricating 0 or substituting an unrelated board/PCI/Wi-Fi sensor.
func readCPUTempCPtr(zoneGlob string) *float64 {
	zones, err := filepath.Glob(zoneGlob)
	if err != nil {
		return nil
	}
	for _, z := range zones {
		if readTrim(filepath.Join(z, "type")) != "x86_pkg_temp" {
			continue
		}
		tBytes, err := os.ReadFile(filepath.Join(z, "temp"))
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(tBytes)), 64)
		if err != nil || milli <= 0 {
			continue
		}
		v := round1(milli / 1000.0)
		return &v
	}
	return nil
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func round1(v float64) float64 { return sysx.Round1(v) }
func round2(v float64) float64 { return sysx.Round2(v) }
func round3(v float64) float64 { return float64(int(v*1000+0.5)) / 1000 }
func round4(v float64) float64 { return float64(int(v*10000+0.5)) / 10000 }
func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
