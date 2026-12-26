package main

import (
	"context"
	"encoding/json"
	"homelab-agent/internal/config"
	"homelab-agent/internal/sysx"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// apSSHKeyPath is empty when site.json names no key, which turns AP polling off.
func apSSHKeyPath() string {
	if ap, ok := activeSite().PrimaryAP(); ok {
		return ap.SSHKeyPath
	}
	return ""
}

func apSSHStateDir() string {
	base := activeDataDir()
	if base == "" {
		base = filepath.Join(os.TempDir(), "homelab-agent")
	}
	dir := filepath.Join(base, "ssh")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.Chmod(dir, 0o700)
	return dir
}

func apSSHArgs(script string, connectTimeoutSec int) []string {
	if connectTimeoutSec <= 0 {
		connectTimeoutSec = 2
	}
	sshDir := apSSHStateDir()
	knownHosts := filepath.Join(sshDir, "known_hosts")
	controlPath := filepath.Join(sshDir, "ctrl-%C")
	target := activeSite().PrimaryAPSSHTarget()
	return []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPersist=300",
		"-o", "ControlPath=" + controlPath,
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=2",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=" + knownHosts,
		"-o", "ConnectTimeout=" + strconv.Itoa(connectTimeoutSec),
		"-o", "HostKeyAlgorithms=ssh-rsa",
		"-o", "PubkeyAcceptedAlgorithms=+ssh-rsa",
		"-o", "KexAlgorithms=curve25519-sha256@libssh.org",
		"-o", "Ciphers=chacha20-poly1305@openssh.com,aes128-ctr",
		"-i", apSSHKeyPath(),
		target,
		script,
	}
}

func primaryAPArgs(script string) []string {
	return apSSHArgs(script, 2)
}

var reTrafficdAssoc = regexp.MustCompile(`^([0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5})\s+\S+\s+\S+\s+(-?\d+)\s*dBm\s+(-?\d+)\s*dBm\s+(\d+)\s+(\d+)M(?:\s+\d+){4}\s+(\d+)M`)

func classifyAPIfname(site *config.SiteConfig, ifname string) (uplink, band, ssid string) {
	if u, b, s, matched := site.ClassifyRadioIface(ifname); matched {
		return u, b, s
	}
	primaryID := "ap-main"
	if ap, ok := site.PrimaryAP(); ok && ap.ID != "" {
		primaryID = ap.ID
	}
	switch {
	case ifname == "wl0":
		return primaryID, "5g", "WLAN 5G"
	case ifname == "wl1":
		return primaryID, "2.4g", "WLAN 2.4G"
	case ifname == "wl16" || ifname == "wl17" || ifname == "wl13":
		return primaryID, "iot", "IoT WLAN"
	default:
		return primaryID, "wired", "LAN"
	}
}

func parseTrafficdPayload(site *config.SiteConfig, trafficPart string) (map[string]apClientInfo, bool) {
	res := make(map[string]apClientInfo)
	var rawMap map[string]json.RawMessage
	if json.Unmarshal([]byte(trafficPart), &rawMap) != nil {
		return res, false
	}
	type trafficdEntry struct {
		Hostname    string `json:"hostname"`
		Ifname      string `json:"ifname"`
		Assoc       int    `json:"assoc"`
		OnlineTimer int64  `json:"online_timer"`
		IPList      []struct {
			IP          string  `json:"ip"`
			AgeingTimer int64   `json:"ageing_timer"`
			RxBytes     float64 `json:"rx_bytes"`
			TxBytes     float64 `json:"tx_bytes"`
			RxRate      float64 `json:"rx_rate"`
			TxRate      float64 `json:"tx_rate"`
		} `json:"ip_list"`
	}
	for rawMAC, rawVal := range rawMap {
		var info trafficdEntry
		if json.Unmarshal(rawVal, &info) != nil {
			continue
		}
		mac := strings.ToUpper(strings.TrimSpace(rawMAC))
		var rxB, txB, rxR, txR float64
		for _, ip := range info.IPList {
			rxB += ip.RxBytes
			txB += ip.TxBytes
			rxR += ip.RxRate
			txR += ip.TxRate
		}
		uplink, band, ssid := classifyAPIfname(site, info.Ifname)
		res[mac] = apClientInfo{
			Ifname:     info.Ifname,
			UplinkNode: uplink,
			Band:       band,
			SSID:       ssid,
			Hostname:   info.Hostname,
			Online:     info.Assoc == 1,
			UptimeSec:  info.OnlineTimer,
			RxMbps:     round4(rxR * 8.0 / 1e6),
			TxMbps:     round4(txR * 8.0 / 1e6),
			TotalRxGB:  round2(rxB / (1024 * 1024 * 1024)),
			TotalTxGB:  round2(txB / (1024 * 1024 * 1024)),
		}
	}
	return res, true
}

// mergeIWAssocList merges live per-station RSSI, SNR, PHY link speed, and any idle stations missed by Xiaomi trafficd.
func mergeIWAssocList(site *config.SiteConfig, res map[string]apClientInfo, assocPart string) {
	if assocPart == "" {
		return
	}
	curIf := ""
	for _, line := range strings.Split(assocPart, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "===IF:") && strings.HasSuffix(trim, "===") {
			curIf = strings.TrimSuffix(strings.TrimPrefix(trim, "===IF:"), "===")
			continue
		}
		m := reTrafficdAssoc.FindStringSubmatch(trim)
		if len(m) < 7 {
			continue
		}
		mac := strings.ToUpper(m[1])
		rssi, _ := strconv.Atoi(m[2])
		snr, _ := strconv.Atoi(m[4])
		rxPhy, _ := strconv.Atoi(m[5])
		txPhy, _ := strconv.Atoi(m[6])
		phy := max(rxPhy, txPhy)

		// Map configured mesh backhaul radio MACs onto the mesh AP LAN MAC.
		uplink, band, ssid := classifyAPIfname(site, curIf)
		if curIf == "wl5" {
			meshAP, matched := site.ResolveMeshBackhaulAP(mac)
			if !matched || meshAP.MAC == "" {
				continue
			}
			mac = meshAP.MAC
			if meshAP.UplinkNode != "" {
				uplink = meshAP.UplinkNode
			}
			if meshAP.UplinkBand != "" {
				band = meshAP.UplinkBand
			}
			if meshAP.UplinkSSID != "" {
				ssid = meshAP.UplinkSSID
			} else {
				ssid = "5G Mesh 回程"
			}
		}
		if existing, ok := res[mac]; ok {
			existing.SignalDbm = rssi
			existing.SNR = snr
			if phy > 0 {
				existing.LinkSpeedMbps = phy
			}
			existing.Online = true
			if existing.Band == "wired" || existing.Ifname == "" {
				existing.Ifname = curIf
				existing.UplinkNode = uplink
				existing.Band = band
				existing.SSID = ssid
			}
			res[mac] = existing
		} else {
			res[mac] = apClientInfo{
				Ifname:        curIf,
				UplinkNode:    uplink,
				Band:          band,
				SSID:          ssid,
				Online:        true,
				SignalDbm:     rssi,
				SNR:           snr,
				LinkSpeedMbps: phy,
			}
		}
	}
}

func fetchXiaomiAPTrafficd(parent context.Context) (map[string]apClientInfo, bool) {
	site := activeSite()
	if site.PrimaryAPSSHTarget() == "" {
		return make(map[string]apClientInfo), false
	}
	if _, err := os.Stat(apSSHKeyPath()); err != nil {
		return make(map[string]apClientInfo), false
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	script := `ubus call trafficd hw
echo "===IWASSOC==="
for i in wl0 wl1 wl16 wl17 wl5; do
echo "===IF:$i==="
iwinfo $i assoclist 2>/dev/null
done`
	out, err := sysx.Command(ctx, "/usr/bin/ssh", primaryAPArgs(script)...).Output()
	if err != nil || len(out) == 0 {
		return make(map[string]apClientInfo), false
	}

	rawStr := string(out)
	trafficPart := rawStr
	assocPart := ""
	if idx := strings.Index(rawStr, "===IWASSOC==="); idx != -1 {
		trafficPart = rawStr[:idx]
		assocPart = rawStr[idx+len("===IWASSOC==="):]
	}

	res, ok := parseTrafficdPayload(site, trafficPart)
	if !ok {
		return res, false
	}
	mergeIWAssocList(site, res, assocPart)
	return res, true
}

func isOwnMeshBSSID(mac string) bool {
	return activeSite().IsOwnRadioBSSID(mac)
}

type apStationSample struct {
	RSSIDbm    int
	NoiseDbm   int
	SNRDb      int
	TxPowerDbm int
	SSID       string
}

var (
	reSingleAssoc = regexp.MustCompile(`^([0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5})\s+\S+\s+\S+\s+(-?\d+)\s*dBm\s+(-?\d+)\s*dBm\s+(\d+)\s+(\d+)M`)
	reSingleTxPwr = regexp.MustCompile(`Tx-Power:\s*(-?\d+)\s*dBm`)
	reSingleESSID = regexp.MustCompile(`ESSID:\s*"([^"]*)"`)
)

// fetchXiaomiAPSingleIfaceSample queries ONLY one whitelisted primary AP radio interface
// over the existing ControlMaster SSH session for fast Walk-Test sampling.
func fetchXiaomiAPSingleIfaceSample(parent context.Context, ifname, targetMAC string) (apStationSample, bool) {
	switch ifname {
	case "wl0", "wl1", "wl16", "wl17":
	default:
		return apStationSample{}, false
	}
	targetMAC = strings.ToUpper(strings.TrimSpace(targetMAC))
	if targetMAC == "" || activeSite().PrimaryAPSSHTarget() == "" {
		return apStationSample{}, false
	}
	if _, err := os.Stat(apSSHKeyPath()); err != nil {
		return apStationSample{}, false
	}
	ctx, cancel := context.WithTimeout(parent, 3500*time.Millisecond)
	defer cancel()
	script := "iwinfo " + ifname + " info 2>/dev/null\necho ===ASSOC===\niwinfo " + ifname + " assoclist 2>/dev/null"
	out, err := sysx.Command(ctx, "/usr/bin/ssh", primaryAPArgs(script)...).Output()
	if err != nil || len(out) == 0 {
		return apStationSample{}, false
	}
	raw := string(out)
	infoPart, assocPart := raw, ""
	if idx := strings.Index(raw, "===ASSOC==="); idx != -1 {
		infoPart = raw[:idx]
		assocPart = raw[idx+len("===ASSOC==="):]
	}
	var sample apStationSample
	if m := reSingleTxPwr.FindStringSubmatch(infoPart); len(m) >= 2 {
		sample.TxPowerDbm, _ = strconv.Atoi(m[1])
	}
	if m := reSingleESSID.FindStringSubmatch(infoPart); len(m) >= 2 {
		sample.SSID = m[1]
	}
	for _, line := range strings.Split(assocPart, "\n") {
		m := reSingleAssoc.FindStringSubmatch(strings.TrimSpace(line))
		if len(m) < 5 {
			continue
		}
		if strings.ToUpper(m[1]) != targetMAC {
			continue
		}
		rssi, _ := strconv.Atoi(m[2])
		noise, _ := strconv.Atoi(m[3])
		snr, _ := strconv.Atoi(m[4])
		if rssi < -98 || rssi > -15 {
			return apStationSample{}, false
		}
		sample.RSSIDbm = rssi
		sample.NoiseDbm = noise
		sample.SNRDb = snr
		return sample, true
	}
	return apStationSample{}, false
}

type radioScanEntry struct {
	freq int
	sig  int
}

var (
	reRadioESSID = regexp.MustCompile(`ESSID:\s*"([^"]*)"`)
	reRadioChan  = regexp.MustCompile(`Channel:\s*(\d+)\s*\(([^)]+)\)`)
	reRadioTxPwr = regexp.MustCompile(`Tx-Power:\s*(-?\d+)\s*dBm`)
	reRadioNoise = regexp.MustCompile(`Noise:\s*(-?\d+)\s*dBm`)
	reRadioRate  = regexp.MustCompile(`Bit Rate:\s*([0-9.]+)\s*MBit/s`)
	reRadioWidth = regexp.MustCompile(`^width:\s*(\d+)\s*MHz$`)
)

func applyRadioInfoLine(r *RadioTelemetry, trim string) {
	if m := reRadioESSID.FindStringSubmatch(trim); len(m) == 2 {
		r.SSID = m[1]
	}
	if m := reRadioChan.FindStringSubmatch(trim); len(m) == 3 {
		r.Channel, _ = strconv.Atoi(m[1])
		r.FreqGHz = strings.TrimSpace(m[2])
		if r.Channel > 14 {
			r.Band = "5 GHz"
		} else if r.Channel > 0 {
			r.Band = "2.4 GHz"
		}
	}
	if m := reRadioTxPwr.FindStringSubmatch(trim); len(m) == 2 {
		r.TxPowerDbm, _ = strconv.Atoi(m[1])
	}
	if m := reRadioNoise.FindStringSubmatch(trim); len(m) == 2 {
		r.NoiseFloorDbm, _ = strconv.Atoi(m[1])
	}
	if m := reRadioRate.FindStringSubmatch(trim); len(m) == 2 {
		r.MaxRateMbps, _ = strconv.ParseFloat(m[1], 64)
	}
	if m := reRadioWidth.FindStringSubmatch(trim); len(m) == 2 {
		r.WidthMHz, _ = strconv.Atoi(m[1])
	}
}

func parseXiaomiRadioSections(raw string) ([]string, map[string]*RadioTelemetry, []radioScanEntry, []radioScanEntry) {
	order := []string{"wl0", "wl1", "wl17"}
	byIf := make(map[string]*RadioTelemetry, 3)
	for _, ifn := range order {
		band := "2.4 GHz"
		if ifn == "wl0" {
			band = "5 GHz"
		}
		byIf[ifn] = &RadioTelemetry{Iface: ifn, Band: band, StrongestDbm: -100}
	}

	var scan24, scan5 []radioScanEntry
	mode := ""
	curIf := ""
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "===IF:") && strings.HasSuffix(trim, "==="):
			mode = "if"
			curIf = strings.TrimSuffix(strings.TrimPrefix(trim, "===IF:"), "===")
			continue
		case strings.HasPrefix(trim, "===STAS:") && strings.HasSuffix(trim, "==="):
			mode = "stas"
			curIf = strings.TrimSuffix(strings.TrimPrefix(trim, "===STAS:"), "===")
			continue
		case trim == "===SCAN:24===":
			mode = "scan24"
			continue
		case trim == "===SCAN:5===":
			mode = "scan5"
			continue
		}
		switch mode {
		case "if":
			if r := byIf[curIf]; r != nil {
				applyRadioInfoLine(r, trim)
			}
		case "stas":
			if r := byIf[curIf]; r != nil {
				if n, err := strconv.Atoi(trim); err == nil {
					r.ClientsCount = n
				}
			}
		case "scan24", "scan5":
			f := strings.Fields(trim)
			if len(f) >= 3 && !isOwnMeshBSSID(f[0]) {
				freq, _ := strconv.Atoi(f[1])
				sigF, _ := strconv.ParseFloat(f[2], 64)
				sig := int(sigF)
				if sig == 0 {
					sig = -100
				}
				if mode == "scan24" {
					scan24 = append(scan24, radioScanEntry{freq: freq, sig: sig})
				} else {
					scan5 = append(scan5, radioScanEntry{freq: freq, sig: sig})
				}
			}
		}
	}
	return order, byIf, scan24, scan5
}

func wifiChannelToFreqMHz(ch int) int {
	if ch == 14 {
		return 2484
	}
	if ch >= 1 && ch <= 13 {
		return 2407 + ch*5
	}
	if ch >= 36 {
		return 5000 + ch*5
	}
	return 0
}

func finalizeRadioTelemetry(order []string, byIf map[string]*RadioTelemetry, scan24, scan5 []radioScanEntry) []RadioTelemetry {
	var result []RadioTelemetry
	for _, ifn := range order {
		r := byIf[ifn]
		if r.Channel == 0 && r.SSID == "" {
			continue
		}
		targetFreq := wifiChannelToFreqMHz(r.Channel)
		list := scan24
		if r.Band == "5 GHz" {
			list = scan5
		}
		totalExt := 0
		strongExt := 0
		strongest := -100
		for _, s := range list {
			if targetFreq == 0 || s.freq == targetFreq {
				totalExt++
				if s.sig >= -75 {
					strongExt++
				}
				if s.sig > strongest {
					strongest = s.sig
				}
			}
		}
		r.CoChannelExternal = totalExt
		r.StrongNeighbors = strongExt
		if totalExt > 0 {
			r.StrongestDbm = strongest
		} else {
			r.StrongestDbm = 0
		}
		result = append(result, *r)
	}
	return result
}

func fetchXiaomiAPRadios(parent context.Context) ([]RadioTelemetry, bool) {
	if activeSite().PrimaryAPSSHTarget() == "" {
		return nil, false
	}
	if _, err := os.Stat(apSSHKeyPath()); err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	script := `for i in wl0 wl1 wl17; do
echo "===IF:$i==="
iwinfo $i info 2>/dev/null
iw dev $i info 2>/dev/null | grep -o 'width: [0-9]* MHz'
echo "===STAS:$i==="
iwinfo $i assoclist 2>/dev/null | grep -c dBm
done
echo "===SCAN:24==="
iw dev wl1 scan dump 2>/dev/null | awk '/^BSS / {b=$2; f=0; s=-100} /freq:/ {f=$2} /signal:/ {s=$2; print b, f, s}'
echo "===SCAN:5==="
iw dev wl0 scan dump 2>/dev/null | awk '/^BSS / {b=$2; f=0; s=-100} /freq:/ {f=$2} /signal:/ {s=$2; print b, f, s}'`
	out, err := sysx.Command(ctx, "/usr/bin/ssh", apSSHArgs(script, 3)...).Output()
	if err != nil || len(out) == 0 {
		return nil, false
	}

	order, byIf, scan24, scan5 := parseXiaomiRadioSections(string(out))
	result := finalizeRadioTelemetry(order, byIf, scan24, scan5)
	if len(result) == 0 {
		return nil, false
	}
	return result, true
}

func (a *Agent) refreshRadios(force bool) ([]RadioTelemetry, string) {
	a.wireless.radiosMu.Lock()
	defer a.wireless.radiosMu.Unlock()
	site := a.siteConfig()
	useTPLink := siteUsesTPLink(site)
	// A web-UI sweep pulls the AP's radio off-channel for several seconds, so a
	// TP-Link sample is reused far longer than an SSH/iwinfo one.
	ttl := 45 * time.Second
	if useTPLink {
		ttl = tplinkRadioScanTTL
	}
	a.wireless.mu.Lock()
	if !force && len(a.wireless.cachedRadios) > 0 && time.Since(a.wireless.radiosChecked) < ttl {
		cp := append([]RadioTelemetry(nil), a.wireless.cachedRadios...)
		ts := a.wireless.radiosUpdatedAt
		a.wireless.mu.Unlock()
		return cp, ts
	}
	a.wireless.mu.Unlock()

	var radios []RadioTelemetry
	var ok bool
	if useTPLink {
		radios, ok = a.fetchTPLinkAPRadios(a.life.ctx, site)
	} else {
		radios, ok = fetchXiaomiAPRadios(a.life.ctx)
	}
	a.wireless.mu.Lock()
	a.wireless.radiosChecked = time.Now()
	var apSnap map[string]apClientInfo
	if ok {
		a.wireless.cachedRadios = radios
		a.wireless.radiosSampled = a.wireless.radiosChecked
		a.wireless.radiosUpdatedAt = a.wireless.radiosSampled.In(cstZone).Format("15:04:05")
		apSnap = make(map[string]apClientInfo, len(a.wireless.apClients))
		for k, v := range a.wireless.apClients {
			apSnap[k] = v
		}
	}
	res := append([]RadioTelemetry(nil), a.wireless.cachedRadios...)
	updated := a.wireless.radiosUpdatedAt
	a.wireless.mu.Unlock()
	// The 24h history chart is an SNR trace. A source without a noise floor has
	// no SNR to plot, and recording zeroes would draw a flat "perfect" line.
	if ok && a.sub.radioHistory != nil && radiosHaveSnr(radios) {
		a.sub.radioHistory.Record(time.Now(), radios, apSnap)
	}
	return res, updated
}

// radiosHaveSnr reports whether any radio carries a real measured noise floor,
// which is what the stored SNR history is built from.
func radiosHaveSnr(radios []RadioTelemetry) bool {
	for _, r := range radios {
		if r.NoiseFloorDbm != 0 {
			return true
		}
	}
	return false
}
