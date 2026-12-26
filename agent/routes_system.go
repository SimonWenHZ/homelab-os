package main

import (
	"context"
	"fmt"
	"homelab-agent/internal/httpx"
	"homelab-agent/internal/sysx"
	"io"
	"log"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var (
	// backupMaxBytes bounds the config archive this host will hand out. It used
	// to be 32 MiB, which a real GK41 archive (~37 MiB) already exceeds.
	backupMaxBytes     = 128 << 20
	systemExecCombined = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return sysx.Command(ctx, name, args...).CombinedOutput()
	}
	systemRebootDelay = 2 * time.Second
	systemRebootExec  = func(ctx context.Context) error {
		return sysx.Command(ctx, "reboot").Run()
	}
)

type systemRoutes struct{ a *Agent }

// backupFileStem turns the site's display name into the host part of the
// download filename. Non-ASCII and shell-hostile characters are dropped rather
// than percent-encoded, because the archive name is also written to disk by
// browsers that ignore filename*.
func backupFileStem(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	if stem := strings.Trim(b.String(), "-."); stem != "" {
		return stem
	}
	return "homelab"
}

func (h systemRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/service", h.handleServiceControl)
	mux.HandleFunc("/api/v1/system/sqm", h.handleSystemSQM)
	mux.HandleFunc("/api/v1/system/fan", h.handleSystemFan)
	mux.HandleFunc("/api/v1/system/wan-reconnect", h.handleWANReconnect)
	mux.HandleFunc("/api/v1/system/backup", h.handleSystemBackup)
	mux.HandleFunc("/api/v1/system/reboot", h.handleSystemReboot)
}

func (h systemRoutes) handleServiceControl(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := decodeJSONBody(w, r, &body, 4096); err != nil {
		writeDecodeJSONError(w, err, "bad json")
		return
	}
	allowed := map[string]bool{
		"nikki": true, "tailscale": true, "sqm": true,
		"dnsmasq": true, "dockerd": true, "uhttpd": true,
	}
	if !allowed[body.Name] {
		writeAPIError(w, http.StatusForbidden, httpx.CodeForbidden, "service not allowed")
		return
	}
	if body.Action != "start" && body.Action != "stop" && body.Action != "restart" {
		writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid action")
		return
	}
	if body.Name == "dnsmasq" && body.Action == "stop" {
		writeAPIError(w, http.StatusForbidden, httpx.CodeForbidden, "核心 DHCP/DNS 服务 dnsmasq 不允许关闭，仅支持重启")
		return
	}
	if (body.Name == "uhttpd" || body.Name == "dockerd") && body.Action != "start" {
		writeAPIError(w, http.StatusForbidden, httpx.CodeForbidden, "管理入口受保护")
		return
	}
	if body.Action == "stop" || body.Action == "restart" {
		if !a.confirmed(r, "service-stop", body.Name+":"+body.Action) {
			writeAPIError(w, http.StatusPreconditionRequired, httpx.CodeConfirmRequired, "需要二次确认")
			return
		}
	}
	if body.Name == "nikki" {
		a.ops.nikkiMu.Lock()
		defer a.ops.nikkiMu.Unlock()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := systemExecCombined(ctx, "/etc/init.d/"+body.Name, body.Action)
	svcs := readHostServices()
	a.cache.mu.Lock()
	a.cache.hostServices = svcs
	a.cache.mu.Unlock()
	a.publishTelemetryOnce()
	level := "notice"
	if body.Action == "stop" {
		level = "warn"
	}
	a.recordAudit("operation", level, fmt.Sprintf("服务控制 %s %s", body.Name, body.Action), map[string]string{
		"service": body.Name,
		"action":  body.Action,
		"ok":      strconv.FormatBool(err == nil),
		"client":  requestClientIP(r),
	})
	if err != nil {
		log.Printf("system: service %s %s failed: %v (output=%q)", body.Name, body.Action, err, strings.TrimSpace(string(out)))
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "服务控制执行失败")
		return
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		log.Printf("system: service %s %s output: %q", body.Name, body.Action, s)
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (h systemRoutes) handleSystemSQM(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if r.Method == http.MethodGet {
		writeJSON(w, readSQMConfig())
		return
	}
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Enabled  bool `json:"enabled"`
		DownKbps int  `json:"downKbps"`
		UpKbps   int  `json:"upKbps"`
	}
	if err := decodeJSONBody(w, r, &body, 4096); err != nil {
		writeDecodeJSONError(w, err, "bad json")
		return
	}
	if body.DownKbps < 1000 || body.DownKbps > 10000000 || body.UpKbps < 1000 || body.UpKbps > 10000000 {
		writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid bandwidth kbps (must be 1000..10000000)")
		return
	}
	mode := sqmOff
	if body.Enabled {
		mode = sqmBoth
	}
	a.recordAudit("operation", "notice", "提交 SQM 带宽队列变更", map[string]string{
		"enabled":  strconv.FormatBool(body.Enabled),
		"downKbps": strconv.Itoa(body.DownKbps),
		"upKbps":   strconv.Itoa(body.UpKbps),
		"client":   requestClientIP(r),
	})
	(opsBridge{a}).applySQM(w, r, mode, body.DownKbps, body.UpKbps)
}

func (h systemRoutes) handleSystemFan(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if a.sub.fan == nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "fan controller unavailable")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, map[string]any{"ok": true, "fan": a.sub.fan.Read()})
		return
	}
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	var req FanControlRequest
	if err := decodeJSONBody(w, r, &req, 4096); err != nil {
		writeDecodeJSONError(w, err, "invalid json")
		return
	}
	tel, err := a.sub.fan.Apply(req, true)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "风扇策略参数无效")
		return
	}
	a.recordAudit("operation", "info", "调整风扇控制策略", map[string]string{
		"mode":   req.Mode,
		"client": requestClientIP(r),
	})
	a.triggerTelemetryRefresh()
	writeJSON(w, map[string]any{"ok": true, "fan": tel})
}

func (h systemRoutes) handleWANReconnect(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	if !a.confirmed(r, "wan-reconnect", "wan") {
		writeAPIError(w, http.StatusPreconditionRequired, httpx.CodeConfirmRequired, "需要二次确认")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := systemExecCombined(ctx, "ifup", "wan")
	a.recordAudit("operation", "warn", "执行 WAN 重新拨号", map[string]string{
		"ok":     strconv.FormatBool(err == nil),
		"client": requestClientIP(r),
	})
	if err != nil {
		log.Printf("system: wan reconnect failed: %v (output=%q)", err, strings.TrimSpace(string(out)))
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "WAN 重新拨号失败")
		return
	}
	if s := strings.TrimSpace(string(out)); s != "" {
		log.Printf("system: wan reconnect output: %q", s)
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (h systemRoutes) handleSystemBackup(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	// Tarring and gzipping the config tree takes ~15 s of one core on this CPU
	// class. 25 s left no margin once the job's cgroup throttled it, so the
	// child was killed mid-archive and the download always failed.
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cmd := sysx.Command(ctx, "sysupgrade", "-b", "-")
	release, err := sysx.PrepareJob(cmd, "backup", installedRouter)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "备份任务不可用")
		return
	}
	defer release()
	file, err := os.CreateTemp(a.life.cfg.DataDir, ".backup-*")
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "无法暂存备份")
		return
	}
	defer file.Close()
	// Unlink immediately. No archive survives a crash.
	if err = os.Remove(file.Name()); err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "无法保护临时文件")
		return
	}
	// A router config archive is not small: this box produces ~37 MiB, and
	// dockerd plus package data can push it past that. 32 MiB used to abort the
	// download with a bare "备份失败或超出大小限制" while sysupgrade itself
	// succeeded. Keep a bound, but one that fits a real archive.
	out := &boundedOutput{w: file, left: backupMaxBytes}
	cmd.Stdout = out
	if err = cmd.Run(); err != nil {
		log.Printf("system: backup failed after %d bytes (cap %d): %v", backupMaxBytes-out.left, backupMaxBytes, err)
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "备份失败或超出大小限制")
		return
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil || size < 1024 {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "备份不可用")
		return
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "备份不可读")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	filename := fmt.Sprintf("%s-backup-%s.tar.gz", backupFileStem(a.siteConfig().HostDisplayName()), time.Now().In(cstZone).Format("20060102-1504"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, file)
}

func (h systemRoutes) handleSystemReboot(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	if !a.confirmed(r, "reboot", "router") {
		writeAPIError(w, http.StatusPreconditionRequired, httpx.CodeConfirmRequired, "需要二次确认")
		return
	}
	a.recordAudit("operation", "warn", "触发主路由重启", map[string]string{"client": requestClientIP(r)})
	writeJSON(w, map[string]any{"ok": true, "accepted": true, "message": "rebooting in 2s"})
	baseCtx := a.agentBaseContext()
	delay := systemRebootDelay
	execReboot := systemRebootExec
	go func() {
		defer recoverTask("routes_system")
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-baseCtx.Done():
			return
		case <-timer.C:
		}
		ctx, cancel := context.WithTimeout(baseCtx, 8*time.Second)
		defer cancel()
		_ = execReboot(ctx)
	}()
}

type boundedOutput struct {
	w    io.Writer
	left int
}

func (b *boundedOutput) Write(data []byte) (int, error) {
	if len(data) > b.left {
		return 0, io.ErrShortWrite
	}
	n, err := b.w.Write(data)
	b.left -= n
	return n, err
}
