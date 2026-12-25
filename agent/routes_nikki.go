package main

import (
	"context"
	"encoding/json"
	"fmt"
	"homelab-agent/internal/httpx"
	"homelab-agent/internal/safeops"
	"homelab-agent/internal/sysx"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	nikkiExecRun = func(ctx context.Context, name string, args ...string) error {
		return sysx.Command(ctx, name, args...).Run()
	}
	nikkiExecOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return sysx.Command(ctx, name, args...).Output()
	}
	nikkiExecCombined = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return sysx.Command(ctx, name, args...).CombinedOutput()
	}
)

type nikkiRoutes struct{ a *Agent }

func (h nikkiRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/nikki/action", h.handleNikkiAction)
	mux.HandleFunc("/api/v1/nikki/rules", h.handleNikkiRules)
}

func (h nikkiRoutes) handleNikkiAction(w http.ResponseWriter, r *http.Request) {
	a := h.a
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := decodeJSONBody(w, r, &body, 4096); err != nil {
		writeDecodeJSONError(w, err, "bad json")
		return
	}
	switch body.Action {
	case "start", "stop", "restart", "update_subscription":
	default:
		writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid action")
		return
	}
	if !a.confirmed(r, "nikki-op", body.Action) {
		writeAPIError(w, http.StatusPreconditionRequired, httpx.CodeConfirmRequired, "需要二次确认")
		return
	}
	a.ops.nikkiMu.Lock()
	defer a.ops.nikkiMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	switch body.Action {
	case "start":
		if !h.setNikkiUCIEnabled(ctx, w, "1") {
			return
		}
		h.runNikkiInitAction(ctx, w, r, body.Action, "restart")
	case "stop":
		if !h.setNikkiUCIEnabled(ctx, w, "0") {
			return
		}
		h.runNikkiInitAction(ctx, w, r, body.Action, "stop")
	case "restart":
		h.runNikkiInitAction(ctx, w, r, body.Action, "restart")
	case "update_subscription":
		h.handleNikkiSubscriptionUpdate(ctx, w, r, body.Action)
	}
}

func (h nikkiRoutes) setNikkiUCIEnabled(ctx context.Context, w http.ResponseWriter, val string) bool {
	uCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := nikkiExecRun(uCtx, "uci", "set", "nikki.config.enabled="+val); err != nil {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "写入代理内核开关配置失败")
		return false
	}
	cCtx, cCancel := context.WithTimeout(ctx, 5*time.Second)
	defer cCancel()
	if err := nikkiExecRun(cCtx, "uci", "commit", "nikki"); err != nil {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "提交代理内核开关配置失败")
		return false
	}
	return true
}

func (h nikkiRoutes) runNikkiInitAction(ctx context.Context, w http.ResponseWriter, r *http.Request, action, initArg string) {
	out, err := nikkiExecCombined(ctx, "/etc/init.d/nikki", initArg)
	level := "notice"
	if action == "stop" {
		level = "warn"
	}
	h.a.recordAudit("operation", level, "代理内核执行操作: "+action, map[string]string{
		"action": action,
		"ok":     fmt.Sprintf("%t", err == nil),
		"client": requestClientIP(r),
	})
	if err != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "代理内核操作执行失败", "output": string(out)})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "output": string(out)})
}

func (h nikkiRoutes) handleNikkiSubscriptionUpdate(ctx context.Context, w http.ResponseWriter, r *http.Request, action string) {
	a := h.a
	profOut, _ := nikkiExecOutput(ctx, "uci", "-q", "get", "nikki.config.profile")
	prof := strings.TrimSpace(string(profOut))
	if strings.HasPrefix(prof, "file:") {
		// Router-native profile with live proxy-providers: hot-refresh proxy providers via Mihomo API (zero disconnect).
		updated, failed := h.refreshMihomoProxyProviders(ctx)
		(opsBridge{a}).refreshMihomoMeta(true)
		a.publishTelemetryOnce()
		if updated == 0 && failed > 0 {
			a.recordAudit("operation", "warn", "代理内核远端节点池更新失败", map[string]string{"action": action, "client": requestClientIP(r)})
			writeJSONStatus(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "远端节点池更新失败"})
			return
		}
		a.recordAudit("operation", "notice", fmt.Sprintf("代理内核热更新 %d 个远端节点池", updated), map[string]string{"action": action, "client": requestClientIP(r)})
		writeJSON(w, map[string]any{"ok": true, "output": fmt.Sprintf("已无感热更新 %d 个远端节点池", updated)})
		return
	}
	out, err := nikkiExecCombined(ctx, "/etc/init.d/nikki", "update_subscription", "main")
	if err != nil {
		a.recordAudit("operation", "warn", "代理内核订阅更新失败", map[string]string{"action": action, "client": requestClientIP(r)})
		writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "output": string(out), "error": "代理内核订阅更新失败"})
		return
	}
	out2, err2 := nikkiExecCombined(ctx, "/etc/init.d/nikki", "restart")
	a.recordAudit("operation", "notice", "代理内核订阅更新并重启", map[string]string{"action": action, "ok": fmt.Sprintf("%t", err2 == nil), "client": requestClientIP(r)})
	if err2 != nil {
		writeJSONStatus(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "代理内核重启失败", "output": string(out) + "\n" + string(out2)})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "output": string(out) + "\n" + string(out2)})
}

func (h nikkiRoutes) refreshMihomoProxyProviders(ctx context.Context) (updated, failed int) {
	ob := opsBridge(h)
	resp, err := ob.mihomoReqCtx(ctx, http.MethodGet, "/providers/proxies", nil)
	if err != nil {
		return 0, 1
	}
	var pr struct {
		Providers map[string]struct {
			VehicleType string `json:"vehicleType"`
		} `json:"providers"`
	}
	rawProviders, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	_ = resp.Body.Close()
	if readErr != nil {
		log.Printf("nikki: read proxy providers failed: %v", readErr)
		return 0, 1
	}
	if err := json.Unmarshal(rawProviders, &pr); err != nil {
		log.Printf("nikki: decode proxy providers failed: %v", err)
		return 0, 1
	}
	for name, p := range pr.Providers {
		if !strings.EqualFold(p.VehicleType, "HTTP") {
			continue
		}
		r2, e2 := ob.mihomoReqCtx(ctx, http.MethodPut, "/providers/proxies/"+url.PathEscape(name), nil)
		if e2 != nil {
			failed++
			continue
		}
		_ = r2.Body.Close()
		if r2.StatusCode < 400 {
			updated++
		} else {
			failed++
		}
	}
	return updated, failed
}

func (h nikkiRoutes) handleNikkiRules(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		h.handleNikkiRulesGet(w)
		return
	}
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	h.handleNikkiRulesPost(w, r)
}

func (h nikkiRoutes) handleNikkiRulesGet(w http.ResponseWriter) {
	h.a.ops.nikkiMu.Lock()
	rules, ver, err := readNikkiCustomRulesWithVersion()
	h.a.ops.nikkiMu.Unlock()
	if err != nil {
		log.Printf("nikki: read custom rules failed: %v", err)
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "读取代理内核自定义规则失败")
		return
	}
	writeJSON(w, map[string]any{"ok": true, "rules": rules, "version": ver})
}

func (h nikkiRoutes) handleNikkiRulesPost(w http.ResponseWriter, r *http.Request) {
	a := h.a
	var body struct {
		Rules   []string `json:"rules"`
		Version string   `json:"version"`
	}
	if err := decodeJSONBody(w, r, &body, safeops.MaxConfig); err != nil {
		writeDecodeJSONError(w, err, "bad json")
		return
	}
	if r.Context().Err() != nil {
		return
	}
	a.ops.nikkiMu.Lock()
	defer a.ops.nikkiMu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	markerPath := (opsBridge{a}).nikkiPendingRollbackPath()
	// Never overwrite an unrecovered rollback backup from a previously failed transaction.
	if _, statErr := os.Stat(markerPath); statErr == nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeRollbackPending, "存在未恢复的代理内核回滚备份标记，请先排查 /etc/nikki/mixin.yaml 后再保存")
		return
	} else if !os.IsNotExist(statErr) {
		log.Printf("nikki: stat rollback marker failed: %v", statErr)
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "检查回滚标记失败")
		return
	}

	curRaw, err := safeops.Read("/etc/nikki/mixin.yaml", safeops.MaxConfig)
	if err != nil {
		log.Printf("nikki: read mixin failed: %v", err)
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "无法读取代理内核配置")
		return
	}
	next, err := renderNikkiRules(curRaw, body.Rules, body.Version)
	if err != nil {
		if strings.HasPrefix(err.Error(), "CONFLICT:") {
			rules, ver, _ := readNikkiCustomRulesWithVersion()
			writeJSONStatus(w, http.StatusConflict, map[string]any{
				"ok":      false,
				"code":    httpx.CodeConflict,
				"error":   "CONFLICT: 规则已被其他窗口修改，请刷新后重试",
				"rules":   rules,
				"version": ver,
			})
		} else {
			msg := "规则格式无效"
			switch {
			case strings.Contains(err.Error(), "missing required rules version"):
				msg = "缺少规则版本信息，请先刷新规则后重试"
			case strings.Contains(err.Error(), "control characters"):
				msg = "规则包含非法控制字符"
			case strings.Contains(err.Error(), "invalid rule format"):
				msg = "规则格式无效，需为 TYPE,VALUE,POLICY 格式"
			default:
				log.Printf("nikki: render rules failed: %v", err)
			}
			writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, msg)
		}
		return
	}
	a.recordAudit("operation", "notice", fmt.Sprintf("提交代理内核自定义规则变更 (%d 条)", len(body.Rules)), map[string]string{
		"rules":  fmt.Sprintf("%d", len(body.Rules)),
		"client": requestClientIP(r),
	})
	svc := safeops.Service{Name: "nikki"}
	(opsBridge{a}).stageConfig(w, r, svc, svc, curRaw, next)
}
