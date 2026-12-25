package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"homelab-agent/internal/httpx"
	"homelab-agent/internal/sysx"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// =============================================================================
// 2. CPU Frequency Governor & Live Clock (/api/v1/system/cpufreq)
// =============================================================================

type cpuFreqStatus struct {
	Available bool     `json:"available"`
	Governor  string   `json:"governor,omitempty"`
	Governors []string `json:"governors,omitempty"`
	CurMhz    *int     `json:"curMhz,omitempty"`
	MinMhz    *int     `json:"minMhz,omitempty"`
	MaxMhz    *int     `json:"maxMhz,omitempty"`
	CoreMhz   []int    `json:"coreMhz,omitempty"`
}

func readCPUFreqInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, false
	}
	return v, true
}

func readCPUFreqStatus(base string) cpuFreqStatus {
	entries, err := os.ReadDir(base)
	if err != nil {
		return cpuFreqStatus{Available: false}
	}
	type cpuDir struct {
		idx  int
		path string
	}
	var cpus []cpuDir
	for _, e := range entries {
		m := cpuDirNumRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		idx, _ := strconv.Atoi(m[1])
		p := filepath.Join(base, e.Name(), "cpufreq")
		if st, serr := os.Stat(p); serr == nil && st.IsDir() {
			cpus = append(cpus, cpuDir{idx: idx, path: p})
		}
	}
	if len(cpus) == 0 {
		return cpuFreqStatus{Available: false}
	}
	sort.Slice(cpus, func(i, j int) bool { return cpus[i].idx < cpus[j].idx })

	out := cpuFreqStatus{Available: true}
	if b, err := os.ReadFile(filepath.Join(cpus[0].path, "scaling_governor")); err == nil {
		out.Governor = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(cpus[0].path, "scaling_available_governors")); err == nil {
		out.Governors = strings.Fields(strings.TrimSpace(string(b)))
	}
	if khz, ok := readCPUFreqInt(filepath.Join(cpus[0].path, "cpuinfo_min_freq")); ok && khz > 0 {
		v := (khz + 500) / 1000
		out.MinMhz = &v
	}
	if khz, ok := readCPUFreqInt(filepath.Join(cpus[0].path, "cpuinfo_max_freq")); ok && khz > 0 {
		v := (khz + 500) / 1000
		out.MaxMhz = &v
	}
	sumMhz := 0
	for _, c := range cpus {
		khz, ok := readCPUFreqInt(filepath.Join(c.path, "scaling_cur_freq"))
		if !ok || khz <= 0 {
			continue
		}
		mhz := (khz + 500) / 1000
		out.CoreMhz = append(out.CoreMhz, mhz)
		sumMhz += mhz
	}
	if len(out.CoreMhz) > 0 {
		avg := (sumMhz + len(out.CoreMhz)/2) / len(out.CoreMhz)
		out.CurMhz = &avg
	}
	return out
}

func writeCPUFreqGovernor(base, gov string) error {
	entries, err := os.ReadDir(base)
	if err != nil {
		return err
	}
	written := 0
	for _, e := range entries {
		if !cpuDirNumRe.MatchString(e.Name()) {
			continue
		}
		target := filepath.Join(base, e.Name(), "cpufreq", "scaling_governor")
		if _, serr := os.Stat(target); serr != nil {
			continue
		}
		if err := os.WriteFile(target, []byte(gov+"\n"), 0o644); err != nil {
			return err
		}
		written++
	}
	if written == 0 {
		return errors.New("未找到可调节的 CPU 核心")
	}
	return nil
}

type gatewayDiagRoutes struct{ deps gatewayRoutesDeps }

func (h gatewayDiagRoutes) handleCPUFreqGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, readCPUFreqStatus(sysfsCPUBase))
}

func (h gatewayDiagRoutes) handleCPUFreqPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Governor string `json:"governor"`
	}
	if err := decodeJSONBody(w, r, &req, 2048); err != nil {
		writeDecodeJSONError(w, err, "请求参数格式错误")
		return
	}
	gov := strings.TrimSpace(req.Governor)
	ops := h.deps.GatewayOps()
	ops.cpufreqMu.Lock()
	defer ops.cpufreqMu.Unlock()

	cur := readCPUFreqStatus(sysfsCPUBase)
	if !cur.Available {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "当前内核不支持 CPU 调频")
		return
	}
	if !slices.Contains(cur.Governors, gov) {
		writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "不支持的调频策略")
		return
	}
	if err := writeCPUFreqGovernor(sysfsCPUBase, gov); err != nil {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "写入调频策略失败")
		return
	}

	persisted, persistWarning := h.persistCPUFreqUCI(gov)
	h.deps.RecordAudit("operation", "notice", "切换 CPU 调频策略", map[string]string{
		"action": "cpufreq", "governor": gov, "persisted": strconv.FormatBool(persisted), "client": requestClientIP(r),
	})
	next := readCPUFreqStatus(sysfsCPUBase)
	resp := map[string]any{"ok": true, "cpufreq": next, "persisted": persisted}
	if persistWarning != "" {
		resp["warning"] = persistWarning
	}
	writeJSON(w, resp)
}

func (h gatewayDiagRoutes) persistCPUFreqUCI(gov string) (bool, string) {
	if !installedRouter {
		return false, "已即时生效（非网关环境未写入开机持久化）"
	}
	uciMu := h.deps.UCIMu()
	uciMu.Lock()
	defer uciMu.Unlock()
	if !cleanUCI("cpufreq") {
		return false, "已即时生效，但存在未提交的 cpufreq 配置，未写入开机持久化"
	}
	if err := cmdRunTimeout(3*time.Second, "uci", "set", "cpufreq.@cpufreq[0].governor="+gov); err != nil {
		_ = cmdRunTimeout(2*time.Second, "uci", "revert", "cpufreq")
		return false, "已即时生效，但持久化配置写入失败"
	}
	if err := cmdRunTimeout(3*time.Second, "uci", "commit", "cpufreq"); err != nil {
		_ = cmdRunTimeout(2*time.Second, "uci", "revert", "cpufreq")
		return false, "已即时生效，但持久化配置提交失败"
	}
	return true, ""
}

// =============================================================================
// 6. On-Demand OTA Firmware Check (/api/v1/system/ota)
// =============================================================================

type otaCheckResult struct {
	CurrentVersion string `json:"currentVersion"`
	Status         string `json:"status"` // idle, up_to_date, update_available, error
	LatestVersion  string `json:"latestVersion,omitempty"`
	Summary        string `json:"summary,omitempty"`
	DownloadURL    string `json:"downloadUrl,omitempty"`
	CheckedAt      int64  `json:"checkedAt,omitempty"`
	Error          string `json:"error,omitempty"`
}

func openWrtReleaseFields(raw []byte) map[string]string {
	kv := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		kv[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `'"`)
	}
	return kv
}

func parseOpenWrtRelease(raw []byte) string {
	kv := openWrtReleaseFields(raw)
	if desc := kv["DISTRIB_DESCRIPTION"]; desc != "" {
		return desc
	}
	if rel := kv["DISTRIB_RELEASE"]; rel != "" {
		if rev := kv["DISTRIB_REVISION"]; rev != "" {
			return rel + " " + rev
		}
		return rel
	}
	return ""
}

func readCurrentFirmwareVersion() string {
	b, err := os.ReadFile(openwrtRelPath)
	if err != nil {
		return ""
	}
	return parseOpenWrtRelease(b)
}

func parseOTACheckResult(currentVersion string, stdout []byte, exitCode int, runErr error, now time.Time) otaCheckResult {
	res := otaCheckResult{
		CurrentVersion: currentVersion,
		CheckedAt:      now.UnixMilli(),
	}
	text := strings.TrimSpace(string(stdout))
	if m := otaH3Re.FindStringSubmatch(text); len(m) == 2 {
		res.LatestVersion = strings.TrimSpace(otaTagRe.ReplaceAllString(m[1], ""))
	}
	// The vendor page interleaves documentation links with the image name, so
	// only keep a URL that actually points at firmware.
	for _, u := range otaURLRe.FindAllString(text, -1) {
		if otaImageRe.MatchString(u) {
			res.DownloadURL = u
			break
		}
	}
	plain := strings.TrimSpace(otaTagRe.ReplaceAllString(text, " "))
	plain = strings.Join(strings.Fields(plain), " ")
	if len([]rune(plain)) > 240 {
		plain = string([]rune(plain)[:240]) + "..."
	}
	res.Summary = plain

	switch {
	case runErr == nil && exitCode == 0:
		res.Status = "update_available"
	case exitCode == 1:
		res.Status = "up_to_date"
	default:
		res.Status = "error"
		if runErr != nil {
			res.Error = "检查更新失败，请稍后重试"
		} else {
			res.Error = fmt.Sprintf("检查更新返回异常状态 (%d)", exitCode)
		}
	}
	return res
}

func (h gatewayDiagRoutes) currentFirmwareVersion() string {
	if curVer := readCurrentFirmwareVersion(); curVer != "" {
		return curVer
	}
	return h.deps.OSVersion()
}

func (h gatewayDiagRoutes) handleOTAGet(w http.ResponseWriter, _ *http.Request) {
	ops := h.deps.GatewayOps()
	curVer := h.currentFirmwareVersion()
	ops.otaMu.Lock()
	cached := ops.otaCache
	ops.otaMu.Unlock()
	if cached != nil {
		copyRes := *cached
		if copyRes.CurrentVersion == "" {
			copyRes.CurrentVersion = curVer
		}
		writeJSON(w, copyRes)
		return
	}
	writeJSON(w, otaCheckResult{CurrentVersion: curVer, Status: "idle"})
}

func (h gatewayDiagRoutes) handleOTAPost(w http.ResponseWriter, r *http.Request) {
	ops := h.deps.GatewayOps()
	curVer := h.currentFirmwareVersion()
	ops.otaMu.Lock()
	if ops.otaRunning {
		ops.otaMu.Unlock()
		writeAPIError(w, http.StatusTooManyRequests, httpx.CodeBusy, "正在检查固件更新，请稍候")
		return
	}
	ops.otaRunning = true
	ops.otaMu.Unlock()
	defer func() {
		ops.otaMu.Lock()
		ops.otaRunning = false
		ops.otaMu.Unlock()
	}()

	// The vendor tool caches in /var/run/ota and fails outright when the
	// directory is missing, which is the case until something else creates it.
	_ = os.MkdirAll(otaRuntimeDir, 0o755)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var res otaCheckResult
	if _, err := os.Stat(otaBinaryPath); err == nil {
		res = runVendorOTACheck(ctx, curVer)
	} else {
		res = checkOpenWrtRelease(ctx, curVer)
	}

	ops.otaMu.Lock()
	ops.otaCache = &res
	ops.otaMu.Unlock()

	writeJSON(w, res)
}

// checkOpenWrtRelease compares the installed release with the current stable
// release published by OpenWrt.
func checkOpenWrtRelease(ctx context.Context, curVer string) otaCheckResult {
	res := otaCheckResult{CurrentVersion: curVer, Status: "error", CheckedAt: time.Now().UnixMilli()}
	raw, _ := os.ReadFile(openwrtRelPath)
	installed := openwrtVerRe.FindStringSubmatch(openWrtReleaseFields(raw)["DISTRIB_RELEASE"])
	if installed == nil {
		res.Error = "当前不是 OpenWrt 正式版，无法比较版本"
		return res
	}
	res.Error = "检查更新失败，请稍后重试"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openwrtVersionsURL, nil)
	if err != nil {
		return res
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return res
	}
	defer resp.Body.Close()
	var versions struct {
		Stable string `json:"stable_version"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&versions) != nil {
		return res
	}
	stable := openwrtVerRe.FindStringSubmatch(versions.Stable)
	if stable == nil {
		return res
	}
	res.Error = ""
	res.LatestVersion = versions.Stable
	res.Status = "up_to_date"
	order := 0
	for i := 1; i <= 3 && order == 0; i++ {
		a, _ := strconv.Atoi(stable[i])
		b, _ := strconv.Atoi(installed[i])
		order = a - b
	}
	// A release candidate is older than the final release of the same number.
	if order > 0 || (order == 0 && installed[4] != "" && stable[4] == "") {
		res.Status = "update_available"
	}
	return res
}

func runVendorOTACheck(ctx context.Context, curVer string) otaCheckResult {
	cmd := sysx.Command(ctx, otaBinaryPath, "check")
	var outBuf, errBuf cappedBuffer
	outBuf.max = 64 * 1024
	errBuf.max = 16 * 1024
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()

	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return parseOTACheckResult(curVer, outBuf.buf.Bytes(), exitCode, err, time.Now())
}
