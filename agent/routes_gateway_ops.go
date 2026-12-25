package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"homelab-agent/internal/httpx"
	"homelab-agent/internal/safeops"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Gateway A-tier operations: firewall port forwarding (via SafeOps), CPU frequency
// governor, SATA hd-idle policy, Samba share config, Crontab management, and
// on-demand firmware update check.

type gatewayOpsState struct {
	cronMu     sync.Mutex
	cpufreqMu  sync.Mutex
	otaMu      sync.Mutex
	otaRunning bool
	otaCache   *otaCheckResult
}

var (
	sysfsCPUBase       = "/sys/devices/system/cpu"
	crontabFilePath    = "/etc/crontabs/root"
	openwrtRelPath     = "/etc/openwrt_release"
	otaBinaryPath      = "/bin/ota"     // vendor update tool, absent on stock OpenWrt
	otaRuntimeDir      = "/var/run/ota" // scratch directory the vendor tool expects
	openwrtVersionsURL = "https://downloads.openwrt.org/.versions.json"
	firewallConfigPath = "/etc/config/firewall"
)

// Reserved gateway management and core service ports that must never be
// hijacked by a WAN port-forward rule.
var reservedGatewayPorts = []int{22, 53, 80, 443, 4180, 4443, 8080, 8081, 8444, 41641}

var (
	pfNameRe     = regexp.MustCompile(`^[\p{L}\p{N} ._-]{1,48}$`)
	uciSecIDRe   = regexp.MustCompile(`^[A-Za-z0-9_@\[\]-]{1,48}$`)
	sambaNameRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	sambaUserRe  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	openwrtVerRe = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(-rc\d+)?$`)
	otaH3Re      = regexp.MustCompile(`(?is)<h3[^>]*>(.*?)</h3>`)
	otaTagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
	otaURLRe     = regexp.MustCompile(`https?://[^\s"'<>]+`)
	otaImageRe   = regexp.MustCompile(`\.(img\.gz|bin|trx|itb|img)$`)
	cronFieldRe  = regexp.MustCompile(`^(\*|[0-9]+(-[0-9]+)?)(/[1-9][0-9]*)?(,(\*|[0-9]+(-[0-9]+)?)(/[1-9][0-9]*)?)*$`)
	cpuDirNumRe  = regexp.MustCompile(`^cpu([0-9]+)$`)
	disabledPref = "# [hl-disabled] "
)

type gatewayRoutesDeps interface {
	Confirmed(r *http.Request, op, target string) bool
	RecordAudit(kind, level, summary string, fields map[string]string)
	UCIMu() *sync.Mutex
	GatewayOps() *gatewayOpsState
	OSVersion() string
	InventoryUCI(ctx context.Context, pkg string) ([]inventorySection, error)
	StageConfig(w http.ResponseWriter, r *http.Request, old, next safeops.Service, before, after []byte)
}

type agentGatewayDeps struct{ a *Agent }

func (d agentGatewayDeps) Confirmed(r *http.Request, op, target string) bool {
	return d.a.confirmed(r, op, target)
}

func (d agentGatewayDeps) RecordAudit(kind, level, summary string, fields map[string]string) {
	d.a.recordAudit(kind, level, summary, fields)
}

func (d agentGatewayDeps) UCIMu() *sync.Mutex { return &d.a.ops.uciMu }

func (d agentGatewayDeps) GatewayOps() *gatewayOpsState { return &d.a.sub.gatewayOps }

func (d agentGatewayDeps) OSVersion() string { return d.a.life.osVersion }

func (d agentGatewayDeps) InventoryUCI(ctx context.Context, pkg string) ([]inventorySection, error) {
	return gatewayBridge(d).inventoryUCI(ctx, pkg)
}

func (d agentGatewayDeps) StageConfig(w http.ResponseWriter, r *http.Request, old, next safeops.Service, before, after []byte) {
	opsBridge(d).stageConfig(w, r, old, next, before, after)
}

type gatewayOpsRoutes struct{ deps gatewayRoutesDeps }

func (h gatewayOpsRoutes) register(mux *http.ServeMux) {
	diag := gatewayDiagRoutes(h)
	storage := gatewayStorageRoutes(h)
	cron := gatewayCronRoutes(h)
	mux.HandleFunc("GET /api/v1/system/port-forwards", h.handlePortForwardsGet)
	mux.HandleFunc("POST /api/v1/system/port-forwards", h.handlePortForwardsPost)
	mux.HandleFunc("GET /api/v1/system/cpufreq", diag.handleCPUFreqGet)
	mux.HandleFunc("POST /api/v1/system/cpufreq", diag.handleCPUFreqPost)
	mux.HandleFunc("GET /api/v1/system/hd-idle", storage.handleHDIdleGet)
	mux.HandleFunc("POST /api/v1/system/hd-idle", storage.handleHDIdlePost)
	mux.HandleFunc("GET /api/v1/system/samba-shares", storage.handleSambaSharesGet)
	mux.HandleFunc("POST /api/v1/system/samba-shares", storage.handleSambaSharesPost)
	mux.HandleFunc("GET /api/v1/system/crontab", cron.handleCrontabGet)
	mux.HandleFunc("POST /api/v1/system/crontab", cron.handleCrontabPost)
	mux.HandleFunc("GET /api/v1/system/ota", diag.handleOTAGet)
	mux.HandleFunc("POST /api/v1/system/ota", diag.handleOTAPost)
}

// =============================================================================
// 1. Firewall Port Forwarding (UCI firewall.@redirect via SafeOps + Guardian)
// =============================================================================

type portForwardRule struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Proto      string `json:"proto"`
	Src        string `json:"src"`
	SrcDport   string `json:"srcDport"`
	Dest       string `json:"dest"`
	DestIP     string `json:"destIp"`
	DestPort   string `json:"destPort"`
	Reflection bool   `json:"reflection"`
	Managed    bool   `json:"managed"`
}

type portForwardReq struct {
	Action     string `json:"action"` // create, update, toggle, delete
	ID         string `json:"id"`
	Name       string `json:"name"`
	Proto      string `json:"proto"`
	SrcDport   string `json:"srcDport"`
	DestIP     string `json:"destIp"`
	DestPort   string `json:"destPort"`
	Enabled    *bool  `json:"enabled"`
	Reflection *bool  `json:"reflection"`
}

func parsePortRange(raw string) (int, int, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, 0, "", errors.New("端口不能为空")
	}
	if strings.Contains(s, "-") {
		aStr, bStr, ok := strings.Cut(s, "-")
		if !ok || strings.Contains(bStr, "-") {
			return 0, 0, "", errors.New("端口范围格式无效，应为 起始-结束")
		}
		start, err1 := strconv.Atoi(strings.TrimSpace(aStr))
		end, err2 := strconv.Atoi(strings.TrimSpace(bStr))
		if err1 != nil || err2 != nil || start < 1 || end > 65535 || start >= end {
			return 0, 0, "", errors.New("端口范围需在 1 到 65535 之间且起始小于结束")
		}
		if end-start > 1000 {
			return 0, 0, "", errors.New("单条规则端口跨度不能超过 1000")
		}
		return start, end, fmt.Sprintf("%d-%d", start, end), nil
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, 0, "", errors.New("端口需为 1 到 65535 之间的整数")
	}
	return p, p, strconv.Itoa(p), nil
}

func hitsReservedGatewayPort(start, end int) (int, bool) {
	for _, rp := range reservedGatewayPorts {
		if rp >= start && rp <= end {
			return rp, true
		}
	}
	return 0, false
}

func normalizeForwardProto(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tcp":
		return "tcp", nil
	case "udp":
		return "udp", nil
	case "tcp udp", "tcpudp", "tcp+udp", "both", "tcp/udp":
		return "tcp udp", nil
	default:
		return "", errors.New("协议仅支持 tcp、udp 或 tcp udp")
	}
}

func protoTokens(proto string) []string {
	switch strings.ToLower(strings.TrimSpace(proto)) {
	case "tcp":
		return []string{"tcp"}
	case "udp":
		return []string{"udp"}
	default:
		return []string{"tcp", "udp"}
	}
}

func protosOverlap(a, b string) bool {
	ta, tb := protoTokens(a), protoTokens(b)
	for _, x := range ta {
		if slices.Contains(tb, x) {
			return true
		}
	}
	return false
}

// detectGatewayLANv4 resolves the active LAN IPv4 prefix and gateway address from
// HOMELAB_LAN_CIDR, activeSite(), or the live br-lan interface.
func detectGatewayLANv4() (netip.Prefix, netip.Addr, bool) {
	if raw := strings.TrimSpace(os.Getenv("HOMELAB_LAN_CIDR")); raw != "" {
		if pfx, err := netip.ParsePrefix(raw); err == nil && pfx.Addr().Is4() {
			gw := pfx.Addr()
			if gw == pfx.Masked().Addr() {
				b := gw.As4()
				b[3]++
				gw = netip.AddrFrom4(b)
			}
			return pfx.Masked(), gw, true
		}
	}
	if site := activeSite(); site != nil && site.LANSubnet != "" {
		if pfx, err := netip.ParsePrefix(site.LANSubnet); err == nil && pfx.Addr().Is4() {
			var gw netip.Addr
			if g, err := netip.ParseAddr(site.GatewayIP); err == nil && g.Is4() {
				gw = g
			}
			return pfx.Masked(), gw, true
		}
	}
	if iface, err := net.InterfaceByName("br-lan"); err == nil {
		if addrs, err := iface.Addrs(); err == nil {
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok || ipNet.IP == nil {
					continue
				}
				v4 := ipNet.IP.To4()
				if v4 == nil || v4.IsLoopback() {
					continue
				}
				ones, bits := ipNet.Mask.Size()
				if bits == 32 && ones > 0 && ones < 31 {
					gw, _ := netip.AddrFromSlice(v4)
					return netip.PrefixFrom(gw, ones).Masked(), gw, true
				}
			}
		}
	}
	return netip.Prefix{}, netip.Addr{}, false
}

func ipv4BroadcastAddr(pfx netip.Prefix) netip.Addr {
	netBytes := pfx.Masked().Addr().As4()
	hostMask := ^uint32(0) >> uint(pfx.Bits())
	bcast := binary.BigEndian.Uint32(netBytes[:]) | hostMask
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], bcast)
	return netip.AddrFrom4(out)
}

func validateLanTargetIP(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return "", errors.New("内网目标 IP 需为有效 IPv4 地址")
	}
	if pfx, gwAddr, ok := detectGatewayLANv4(); ok {
		netAddr := pfx.Masked().Addr()
		bcastAddr := ipv4BroadcastAddr(pfx)
		if !pfx.Contains(addr) || addr == netAddr || addr == bcastAddr || (gwAddr.IsValid() && addr == gwAddr) {
			return "", fmt.Errorf("内网目标 IP 需在 %s 子网内且不可为网关或广播地址", pfx)
		}
		return addr.String(), nil
	}
	b := addr.As4()
	if b[0] != 192 || b[1] != 168 || b[3] <= 1 || b[3] == 255 {
		return "", errors.New("内网目标 IP 需为有效的局域网主机地址（不可为网关或广播地址）")
	}
	return addr.String(), nil
}

func extractPortForwards(secs []inventorySection) []portForwardRule {
	out := make([]portForwardRule, 0)
	for _, s := range secs {
		if s.kind != "redirect" {
			continue
		}
		o := s.options
		target := strings.ToUpper(strings.TrimSpace(o["target"]))
		if target != "" && target != "DNAT" {
			continue
		}
		proto := strings.TrimSpace(o["proto"])
		if proto == "" || strings.EqualFold(proto, "tcpudp") {
			proto = "tcp udp"
		}
		srcDport := strings.TrimSpace(o["src_dport"])
		destPort := strings.TrimSpace(o["dest_port"])
		if destPort == "" {
			destPort = srcDport
		}
		out = append(out, portForwardRule{
			ID:         s.id,
			Name:       strings.TrimSpace(o["name"]),
			Enabled:    o["enabled"] != "0",
			Proto:      proto,
			Src:        defaultString(strings.TrimSpace(o["src"]), "wan"),
			SrcDport:   srcDport,
			Dest:       defaultString(strings.TrimSpace(o["dest"]), "lan"),
			DestIP:     strings.TrimSpace(o["dest_ip"]),
			DestPort:   destPort,
			Reflection: o["reflection"] != "0",
			Managed:    strings.HasPrefix(s.id, "hl_pf_"),
		})
	}
	return out
}

func checkPortForwardConflict(existing []portForwardRule, ignoreID, proto string, extStart, extEnd int, extNorm string) error {
	for _, other := range existing {
		if other.ID == ignoreID || !other.Enabled || other.Src != "wan" {
			continue
		}
		os, oe, _, perr := parsePortRange(other.SrcDport)
		if perr != nil {
			continue
		}
		if extStart <= oe && os <= extEnd && protosOverlap(proto, other.Proto) {
			return fmt.Errorf("外部端口 %s 与现有规则「%s」冲突", extNorm, defaultString(other.Name, other.ID))
		}
	}
	return nil
}

func defaultString(val, fallback string) string {
	if val == "" {
		return fallback
	}
	return val
}

func findPortForwardRule(existing []portForwardRule, id string) (portForwardRule, bool) {
	for _, item := range existing {
		if item.ID == id {
			return item, true
		}
	}
	return portForwardRule{}, false
}

func (h gatewayOpsRoutes) handlePortForwardsGet(w http.ResponseWriter, r *http.Request) {
	secs, err := h.deps.InventoryUCI(r.Context(), "firewall")
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "防火墙配置读取失败")
		return
	}
	writeJSON(w, map[string]any{
		"rules":         extractPortForwards(secs),
		"reservedPorts": reservedGatewayPorts,
	})
}

type canonicalPortForwardRule struct {
	Action     string `json:"action"`
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Proto      string `json:"proto,omitempty"`
	SrcDport   string `json:"srcDport,omitempty"`
	DestIP     string `json:"destIp,omitempty"`
	DestPort   string `json:"destPort,omitempty"`
	Enabled    *bool  `json:"enabled,omitempty"`
	Reflection *bool  `json:"reflection,omitempty"`
}

func portForwardConfirmTarget(req portForwardReq) string {
	canon := canonicalPortForwardRule{
		Action:     strings.ToLower(strings.TrimSpace(req.Action)),
		ID:         strings.TrimSpace(req.ID),
		Name:       strings.TrimSpace(req.Name),
		Proto:      strings.ToLower(strings.TrimSpace(req.Proto)),
		SrcDport:   strings.TrimSpace(req.SrcDport),
		DestIP:     strings.TrimSpace(req.DestIP),
		DestPort:   strings.TrimSpace(req.DestPort),
		Enabled:    req.Enabled,
		Reflection: req.Reflection,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return "rules:" + hex.EncodeToString(sum[:])
}

func (h gatewayOpsRoutes) handlePortForwardsPost(w http.ResponseWriter, r *http.Request) {
	var req portForwardReq
	if err := decodeJSONBody(w, r, &req, 8192); err != nil {
		writeDecodeJSONError(w, err, "请求参数格式错误")
		return
	}
	switch req.Action {
	case "create", "update", "toggle", "delete":
	default:
		writeAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "无效操作类型")
		return
	}
	confirmTarget := portForwardConfirmTarget(req)
	if !h.deps.Confirmed(r, "port-forward", confirmTarget) {
		writeJSONStatus(w, http.StatusPreconditionRequired, map[string]any{
			"ok":            false,
			"code":          httpx.CodeConfirmRequired,
			"error":         "需要二次确认",
			"confirmOp":     "port-forward",
			"confirmTarget": confirmTarget,
		})
		return
	}

	uciMu := h.deps.UCIMu()
	uciMu.Lock()
	defer uciMu.Unlock()

	orig, err := safeops.Read(firewallConfigPath, safeops.MaxConfig)
	if err != nil || len(orig) == 0 {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "无法读取防火墙配置快照")
		return
	}
	secs, err := h.deps.InventoryUCI(r.Context(), "firewall")
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, httpx.CodeServiceUnavailable, "防火墙配置读取失败")
		return
	}
	existing := extractPortForwards(secs)

	var (
		ops    [][]string
		status int
		errMsg string
	)
	switch req.Action {
	case "create", "update":
		ops, status, errMsg = buildPortForwardUpsertOps(req, existing)
	case "toggle":
		ops, status, errMsg = buildPortForwardToggleOps(req, existing)
	case "delete":
		ops, status, errMsg = buildPortForwardDeleteOps(req, existing)
	default:
		status, errMsg = http.StatusBadRequest, "无效操作类型"
	}
	if errMsg != "" {
		writeAPIError(w, status, apiErrorCodeForStatus(status), errMsg)
		return
	}
	if !cleanUCI("firewall") {
		writeAPIError(w, http.StatusConflict, httpx.CodeConflict, "存在未提交的防火墙配置")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	after, err := stageUCI(ctx, "firewall", orig, ops)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, httpx.CodeInternalError, "防火墙配置预检失败")
		return
	}
	svc := safeops.Service{Name: "firewall"}
	rec := &statusRecorder{ResponseWriter: w}
	h.deps.StageConfig(rec, r, svc, svc, orig, after)
	if rec.status == http.StatusAccepted || rec.status == http.StatusOK {
		h.deps.RecordAudit("operation", "warn", "提交端口转发规则变更", map[string]string{
			"action": req.Action,
			"target": confirmTarget,
			"name":   strings.TrimSpace(req.Name),
			"id":     strings.TrimSpace(req.ID),
			"client": requestClientIP(r),
		})
	}
}

func buildPortForwardUpsertOps(req portForwardReq, existing []portForwardRule) ([][]string, int, string) {
	name := strings.TrimSpace(req.Name)
	if !pfNameRe.MatchString(name) {
		return nil, http.StatusBadRequest, "规则名称需为 1 到 48 个常规字符"
	}
	proto, err := normalizeForwardProto(req.Proto)
	if err != nil {
		return nil, http.StatusBadRequest, err.Error()
	}
	extStart, extEnd, extNorm, err := parsePortRange(req.SrcDport)
	if err != nil {
		return nil, http.StatusBadRequest, "外部端口无效: " + err.Error()
	}
	if rp, blocked := hitsReservedGatewayPort(extStart, extEnd); blocked {
		return nil, http.StatusForbidden, fmt.Sprintf("外部端口 %d 为网关管理或核心服务保留端口，禁止转发", rp)
	}
	destIP, err := validateLanTargetIP(req.DestIP)
	if err != nil {
		return nil, http.StatusBadRequest, err.Error()
	}
	destPortRaw := defaultString(strings.TrimSpace(req.DestPort), extNorm)
	intStart, intEnd, intNorm, err := parsePortRange(destPortRaw)
	if err != nil {
		return nil, http.StatusBadRequest, "内网端口无效: " + err.Error()
	}
	if (extEnd-extStart) > 0 && (intEnd-intStart) != (extEnd-extStart) && intStart != intEnd {
		return nil, http.StatusBadRequest, "端口范围转发时，内网端口需与外部范围等长或为单端口"
	}
	enabled := req.Enabled == nil || *req.Enabled
	reflection := req.Reflection == nil || *req.Reflection

	secID := ""
	if req.Action == "update" {
		if !uciSecIDRe.MatchString(req.ID) {
			return nil, http.StatusBadRequest, "无效的规则标识"
		}
		if _, ok := findPortForwardRule(existing, req.ID); !ok {
			return nil, http.StatusNotFound, "端口转发规则不存在"
		}
		secID = req.ID
	} else {
		for range 8 {
			cand := "hl_pf_" + randomHex(4)
			if _, exists := findPortForwardRule(existing, cand); !exists {
				secID = cand
				break
			}
		}
		if secID == "" {
			return nil, http.StatusInternalServerError, "无法分配规则标识"
		}
	}
	if enabled {
		if cerr := checkPortForwardConflict(existing, secID, proto, extStart, extEnd, extNorm); cerr != nil {
			return nil, http.StatusConflict, cerr.Error()
		}
	}

	enabledStr, reflStr := "1", "1"
	if !enabled {
		enabledStr = "0"
	}
	if !reflection {
		reflStr = "0"
	}
	var ops [][]string
	if req.Action == "create" {
		ops = append(ops, []string{"set", "firewall." + secID + "=redirect"})
	}
	ops = append(ops,
		[]string{"set", "firewall." + secID + ".name=" + name},
		[]string{"set", "firewall." + secID + ".target=DNAT"},
		[]string{"set", "firewall." + secID + ".src=wan"},
		[]string{"set", "firewall." + secID + ".dest=lan"},
		[]string{"set", "firewall." + secID + ".proto=" + proto},
		[]string{"set", "firewall." + secID + ".src_dport=" + extNorm},
		[]string{"set", "firewall." + secID + ".dest_ip=" + destIP},
		[]string{"set", "firewall." + secID + ".dest_port=" + intNorm},
		[]string{"set", "firewall." + secID + ".enabled=" + enabledStr},
		[]string{"set", "firewall." + secID + ".reflection=" + reflStr},
	)
	return ops, http.StatusOK, ""
}

func buildPortForwardToggleOps(req portForwardReq, existing []portForwardRule) ([][]string, int, string) {
	if !uciSecIDRe.MatchString(req.ID) {
		return nil, http.StatusBadRequest, "无效的规则标识"
	}
	cur, ok := findPortForwardRule(existing, req.ID)
	if !ok {
		return nil, http.StatusNotFound, "端口转发规则不存在"
	}
	nextEn := !cur.Enabled
	if req.Enabled != nil {
		nextEn = *req.Enabled
	}
	if nextEn {
		s, e, norm, perr := parsePortRange(cur.SrcDport)
		if perr != nil {
			return nil, http.StatusBadRequest, "规则外部端口无效，无法启用"
		}
		if rp, blocked := hitsReservedGatewayPort(s, e); blocked {
			return nil, http.StatusForbidden, fmt.Sprintf("外部端口 %d 为网关保留端口，禁止启用", rp)
		}
		if cur.Src == "wan" {
			if cerr := checkPortForwardConflict(existing, cur.ID, cur.Proto, s, e, norm); cerr != nil {
				return nil, http.StatusConflict, cerr.Error()
			}
		}
	}
	val := "0"
	if nextEn {
		val = "1"
	}
	return [][]string{{"set", "firewall." + cur.ID + ".enabled=" + val}}, http.StatusOK, ""
}

func buildPortForwardDeleteOps(req portForwardReq, existing []portForwardRule) ([][]string, int, string) {
	if !uciSecIDRe.MatchString(req.ID) {
		return nil, http.StatusBadRequest, "无效的规则标识"
	}
	if _, ok := findPortForwardRule(existing, req.ID); !ok {
		return nil, http.StatusNotFound, "端口转发规则不存在"
	}
	return [][]string{{"delete", "firewall." + req.ID}}, http.StatusOK, ""
}
