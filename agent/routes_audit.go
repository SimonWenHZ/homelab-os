package main

import (
	"context"
	"errors"
	"homelab-agent/internal/httpx"
	"homelab-agent/internal/safeops"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type auditRoutes struct{ a *Agent }

func (h auditRoutes) register(mux *http.ServeMux) {
	a := h.a
	mux.HandleFunc("/api/v1/audit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
			return
		}
		t := a.toolbox()
		if !trySlot(t.auditReadSlots) {
			busy(w, "读取繁忙，请稍后重试")
			return
		}
		defer func() { <-t.auditReadSlots }()
		now := time.Now().UnixMilli()
		q := auditQuery{Text: r.URL.Query().Get("q"), Until: now, Since: now - 86400_000, Before: r.URL.Query().Get("before")}
		oldest := now - int64(auditKeepDays)*86400_000
		if v, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil {
			q.Since = v
		}
		if v, err := strconv.ParseInt(r.URL.Query().Get("until"), 10, 64); err == nil && v > 0 && v < now {
			q.Until = v
		}
		q.Since = max(q.Since, oldest)
		if q.Since > q.Until || len(q.Before) > 32 {
			writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "无效时间范围")
			return
		}
		if c := r.URL.Query().Get("category"); c != "" {
			if !auditCategoryName.MatchString(c) {
				writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "无效类别")
				return
			}
			q.Category = c
		}
		if lv := r.URL.Query().Get("level"); lv != "" {
			q.Levels = map[string]bool{}
			for _, s := range strings.Split(lv, ",") {
				if !auditLevels[s] {
					writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "无效级别")
					return
				}
				q.Levels[s] = true
			}
		}
		if q.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit")); q.Limit > 200 {
			q.Limit = 50
		}
		writeJSON(w, t.audit.query(q))
	})
}

// ---- existing event sources ----

var auditedWrites = map[string][2]string{
	"/api/v1/notify":                       {"保存通知配置", "info"},
	"/api/v1/notify/test":                  {"发送测试通知", "info"},
	"/api/v1/bluetooth/alias":              {"保存蓝牙设备别名", "info"},
	"/api/v1/service":                      {"系统服务操作", "notice"},
	"/api/v1/dhcp/static":                  {"DHCP 静态绑定变更", "notice"},
	"/api/v1/nikki/action":                 {"代理内核服务操作", "notice"},
	"/api/v1/nikki/rules":                  {"代理规则变更", "notice"},
	"/api/v1/system/sqm":                   {"SQM 队列变更", "notice"},
	"/api/v1/system/wan-reconnect":         {"WAN 重新拨号", "warn"},
	"/api/v1/system/reboot":                {"主路由重启", "warn"},
	"/api/v1/system/config-restore":        {"配置还原点还原", "warn"},
	"/api/v1/system/sqm-mode":              {"SQM 模式变更", "notice"},
	"/api/v1/system/dns-rewrites":          {"本地 DNS 改写变更", "notice"},
	"/api/v1/nikki/dns-rewrites":           {"本地 DNS 改写同步到代理", "notice"},
	"/api/v1/control/wol":                  {"发送唤醒包", "info"},
	"/api/v1/control/upnp/revoke":          {"撤销 UPnP 映射", "warn"},
	"/api/v1/control/role":                 {"设备角色变更", "info"},
	"/api/v1/control/trust":                {"信任新设备", "notice"},
	"/api/v1/system/port-forwards":         {"端口转发规则变更", "warn"},
	"/api/v1/autopilot/mode":               {"代理自动切换模式变更", "notice"},
	"/api/v1/autopilot/lane-lock":          {"代理自动切换线路锁定变更", "notice"},
	"/api/v1/files/delete":                 {"永久删除文件", "warn"},
	"/api/v1/files/batch-rename":           {"批量重命名文件", "notice"},
	"/api/v1/files/mkdir":                  {"新建文件夹", "info"},
	"/api/v1/files/move":                   {"移动文件", "notice"},
	"/api/v1/files/upload":                 {"上传文件", "info"},
	"/api/v1/floorplan/config":             {"更新平面图配置", "info"},
	"/api/v1/floorplan/surveys":            {"变更平面图点测记录", "info"},
	"/api/v1/floorplan/surveys/capture":    {"采集平面图信号点测", "info"},
	"/api/v1/floorplan/surveys/mark-moved": {"标记平面图点测记录过期", "info"},
	"/api/v1/speed-history":                {"变更测速历史记录", "info"},
	"/api/v1/recovery":                     {"配置变更恢复操作", "warn"},
	"/api/v1/auth/password":                {"修改管理密码", "notice"},
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}
func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// A status code can't tell "refused before anything changed" from "changed,
// then failed". A handler that knows better says so through the request.
type auditOutcome struct {
	mu            sync.Mutex
	suffix, level string
}
type auditOutcomeKey struct{}

// setAuditOutcome replaces the wrapper's guess for this request. An empty
// level keeps the endpoint's own. Outside an audited request it does nothing.
func setAuditOutcome(ctx context.Context, suffix, level string) {
	if o, ok := ctx.Value(auditOutcomeKey{}).(*auditOutcome); ok && suffix != "" {
		o.mu.Lock()
		o.suffix, o.level = suffix, level
		o.mu.Unlock()
	}
}

// Wraps the network write endpoints. Only the outcome is recorded, never the body.
func (h auditRoutes) auditWrites(next http.Handler) http.Handler {
	a := h.a
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		meta, ok := auditedWrites[r.URL.Path]
		if !ok || (r.Method != http.MethodPost && r.Method != http.MethodDelete && r.Method != http.MethodPut && r.Method != http.MethodPatch) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		said := &auditOutcome{}
		next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), auditOutcomeKey{}, said)))
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		summary, level := meta[0], meta[1]
		said.mu.Lock()
		suffix, saidLevel := said.suffix, said.level
		said.mu.Unlock()
		switch {
		case suffix != "":
			summary += suffix
			if auditLevels[saidLevel] {
				level = saidLevel
			}
		case rec.status == http.StatusAccepted:
			summary += "，等待确认"
		case rec.status >= 400:
			summary += "未执行"
			if level == "notice" {
				level = "info"
			}
		}
		a.recordAudit("operation", level, summary, map[string]string{
			"path": r.URL.Path, "status": strconv.Itoa(rec.status), "client": requestClientIP(r),
		})
	})
}

func (h auditRoutes) auditAutopilot(ev AutopilotDecisionEvent) {
	a := h.a
	var summary, level string
	switch ev.Kind {
	case "switch", "protocol":
		if !ev.Applied {
			return
		}
		summary, level = "自动切换 "+ev.Target, "notice"
	case "freeze":
		summary, level = "自动切换冻结状态变化", "warn"
	case "mode":
		summary, level = "Autopilot 模式变更", "notice"
	case "override":
		summary, level = "手动选择覆盖自动切换 "+ev.Target, "info"
	default:
		return
	}
	a.recordAudit("autopilot", level, summary, map[string]string{
		"kind": ev.Kind, "target": ev.Target, "from": ev.From, "to": ev.To, "reason": ev.Reason,
	})
}

// The guardian rolls back on its own. Notice a pending change that vanished
// without the console confirming or undoing it.
type safeopsWatch struct {
	mu                     sync.Mutex
	pendingID, pendingName string
	settled                string // last ID resolved through this process
}

// What a failed safeops.Recover leaves behind, in words an administrator can act on.
func safeopsRecovery(err error) (state, text, level string) {
	switch {
	case err == nil:
		return "restored", "已还原", "warn"
	case errors.Is(err, safeops.ErrManual):
		return "manual", "原配置已写回，服务恢复需人工检查", "critical"
	case errors.Is(err, safeops.ErrDrift):
		return "drift", "配置已在其他位置变更，未还原，需人工检查", "critical"
	case errors.Is(err, safeops.ErrBusy):
		return "retrying", "还原未完成，等待重试", "warn"
	case errors.Is(err, safeops.ErrStale):
		return "unknown", "恢复记录已过期或不匹配，请核对当前配置", "warn"
	}
	return "failed", "还原失败，待重试或人工检查", "critical"
}

// The journal reserves retries before reloading. Only a successful Recover
// proves that both the original file and the service have been restored.
func (h auditRoutes) recoverConfig(store *safeops.Store, id, name, why string) (text, level string, restored bool) {
	a := h.a
	err := store.Recover(id)
	state, text, level := safeopsRecovery(err)
	if err == nil {
		if why != "手动还原" {
			a.sub.notify.publish("rollback", id, "配置已自动回滚", "")
		}
		h.auditSafeopsSettled(id, name, why+"，"+text, level)
		return text, level, true
	}
	if pending, e := store.Pending(); e == nil && pending.ID == id {
		(toolsRoutes{a}).noteSafeopsPending(id, name)
		if state != "drift" && pending.Restoring {
			switch {
			case pending.Manual:
				state, text, level = safeopsRecovery(safeops.ErrManual)
			case errors.Is(err, safeops.ErrBusy):
				state, text = "restoring", "正在还原或等待重试"
			default:
				state, text = "retrying", "还原未完成，等待重试"
			}
		}
	}
	a.recordAudit("safeops", level, why+"，"+text, map[string]string{"config": name, "id": id, "state": state})
	return text, level, false
}

// Only for a change that is really over: confirmed, or restored successfully.
func (h auditRoutes) auditSafeopsSettled(id, name, outcome, level string) {
	a := h.a
	t := a.toolbox()
	t.safeops.mu.Lock()
	t.safeops.settled = id
	t.safeops.mu.Unlock()
	a.recordAudit("safeops", level, outcome, map[string]string{"config": name, "id": id})
}
