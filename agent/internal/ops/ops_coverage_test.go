package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/model"
	"homelab-agent/internal/safeops"
	"homelab-agent/internal/sysx"
	"homelab-agent/internal/traffic"
)

func installOpsStub(t *testing.T, dir, name, script string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write stub %s: %v", name, err)
	}
}

func TestAuditLogRecordPruneQueryAndFailure(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	al := NewAuditLog(dir, nil)
	al.Now = func() time.Time { return now }

	// Seed an old file > 90 days ago so prune removes it, and an older day file outside ring.
	if err := os.MkdirAll(al.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(al.Dir, "audit-2025-01-01.jsonl")
	_ = os.WriteFile(oldFile, []byte(`{"id":"1","ts":1,"category":"wan","level":"info","summary":"old"}`+"\n"), 0o600)
	prevDay := now.Add(-24 * time.Hour)
	prevEv := AuditEvent{ID: "0000000000001-000001", Ts: prevDay.UnixMilli(), Category: "wan", Level: "warn", Summary: "yesterday event", Fields: map[string]string{"src": "probe"}}
	rawPrev, _ := json.Marshal(prevEv)
	_ = os.WriteFile(filepath.Join(al.Dir, "audit-"+AuditDay(prevDay.UnixMilli())+".jsonl"), append(rawPrev, '\n'), 0o600)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	al.StartWorker(ctx, &wg)

	// Record empty summary (ignored) + invalid level/category (normalized) + >12 fields
	al.Record(ctx, &wg, "wan", "info", "   ", nil)
	manyFields := map[string]string{}
	for i := 0; i < 15; i++ {
		manyFields[string(rune('a'+i))] = "val-" + string(rune('a'+i))
	}
	al.Record(ctx, &wg, "BAD CAT!", "bogus", "first event alpha", manyFields)
	now = now.Add(time.Second)
	al.Record(ctx, &wg, "wan", "warn", "second event beta", map[string]string{"host": "gw.example"})
	now = now.Add(time.Second)
	al.Record(ctx, &wg, "wan", "critical", "third event gamma", nil)

	cancel()
	wg.Wait()

	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatal("expected old audit file to be pruned")
	}

	// Query across both days with filters & pagination
	page := al.Query(AuditQuery{
		Since: prevDay.Add(-time.Hour).UnixMilli(),
		Until: now.Add(time.Hour).UnixMilli(),
		Limit: 2,
	})
	if !page.Complete || len(page.Events) != 2 || page.Next == "" || page.Counts["warn"] < 2 {
		t.Fatalf("AuditLog.Query page1 = %+v", page)
	}
	page2 := al.Query(AuditQuery{
		Since:  prevDay.Add(-time.Hour).UnixMilli(),
		Until:  now.Add(time.Hour).UnixMilli(),
		Before: page.Next,
		Limit:  5,
	})
	if len(page2.Events) != 2 {
		t.Fatalf("AuditLog.Query page2 len = %d want 2", len(page2.Events))
	}
	// Filter by category, level, and field text
	filtered := al.Query(AuditQuery{
		Since:    prevDay.Add(-time.Hour).UnixMilli(),
		Until:    now.Add(time.Hour).UnixMilli(),
		Category: "wan",
		Levels:   map[string]bool{"warn": true},
		Text:     "gw.example",
	})
	if len(filtered.Events) != 1 || filtered.Events[0].Summary != "second event beta" {
		t.Fatalf("AuditLog.Query filtered = %+v", filtered)
	}

	// Spinning disk write refusal increments Failed without crashing
	spinLog := NewAuditLog(t.TempDir(), nil)
	spinLog.IsSpinning = func(string) bool { return true }
	spinCtx, spinCancel := context.WithCancel(context.Background())
	var wg2 sync.WaitGroup
	spinLog.StartWorker(spinCtx, &wg2)
	spinLog.Record(spinCtx, &wg2, "wan", "info", "should fail write", nil)
	spinCancel()
	wg2.Wait()
	if spinLog.Failed.Load() == 0 {
		t.Fatal("expected Failed > 0 when IsSpinning returns true")
	}
}

func TestConfigChangeStageRecoveryAndMiddleware(t *testing.T) {
	// SafeopsErrorMessage
	if !strings.Contains(SafeopsErrorMessage(safeops.ErrBusy, "fb"), "待处理") ||
		!strings.Contains(SafeopsErrorMessage(safeops.ErrDrift, "fb"), "未覆盖") ||
		!strings.Contains(SafeopsErrorMessage(safeops.ErrStale, "fb"), "过期") ||
		!strings.Contains(SafeopsErrorMessage(safeops.ErrManual, "fb"), "人工") ||
		SafeopsErrorMessage(errors.New("other"), "fb") != "fb" {
		t.Fatal("SafeopsErrorMessage mismatch")
	}

	// CleanUCI
	if !CleanUCI("sqm", func(context.Context, ...string) ([]byte, error) { return []byte(" \n"), nil }) {
		t.Fatal("expected CleanUCI true")
	}
	if CleanUCI("sqm", func(context.Context, ...string) ([]byte, error) { return []byte("sqm.a.b=1\n"), nil }) {
		t.Fatal("expected CleanUCI false")
	}

	// StageUCI
	if _, err := StageUCI(context.Background(), "network", []byte("x"), nil, nil); !errors.Is(err, safeops.ErrStale) {
		t.Fatalf("StageUCI invalid pkg = %v", err)
	}
	if _, err := StageUCI(context.Background(), "sqm", []byte("x"), [][]string{{"onlyone"}}, func(context.Context, ...string) error { return nil }); !errors.Is(err, safeops.ErrStale) {
		t.Fatalf("StageUCI bad op len = %v", err)
	}
	if _, err := StageUCI(context.Background(), "sqm", []byte("x"), [][]string{{"set", "other.x=1"}}, func(context.Context, ...string) error { return nil }); !errors.Is(err, safeops.ErrStale) {
		t.Fatalf("StageUCI wrong prefix = %v", err)
	}
	staged, err := StageUCI(context.Background(), "sqm", []byte("config queue\n"), [][]string{{"set", "sqm.homelab_wan.enabled=1"}}, func(ctx context.Context, args ...string) error {
		return nil
	})
	if err != nil || string(staged) != "config queue\n" {
		t.Fatalf("StageUCI ok = %q err=%v", string(staged), err)
	}

	// StageConfig + Recovery routes using temp safeops.Store
	storeDir := t.TempDir()
	cfgFile := filepath.Join(t.TempDir(), "sqm")
	_ = os.WriteFile(cfgFile, []byte("before\n"), 0o600)
	elapsed := time.Second
	st := &safeops.Store{
		Dir: storeDir,
		Config: map[string]string{
			"sqm":   cfgFile,
			"nikki": cfgFile,
		},
		Boot:    "test-boot-1",
		Elapsed: func() time.Duration { return elapsed },
		Restore: func(safeops.Service) error { return nil },
	}

	guardianAlive := true
	verifyOK := true
	reloadErr := error(nil)
	mihomoOK := true
	var settledCalled, triggerCalled bool
	hooks := ConfigHooks{
		InstalledRouter: func() bool { return true },
		StoreFactory:    func() *safeops.Store { return st },
		GuardianAlive:   func() bool { return guardianAlive },
		GuardianReload:  func(context.Context, safeops.Service, bool) error { return reloadErr },
		GuardianVerify:  func(string) bool { return verifyOK },
		UCIExecOutput:   func(context.Context, ...string) ([]byte, error) { return nil, nil },
		VerifyTimeout:   60 * time.Millisecond,
		VerifyTick:      10 * time.Millisecond,
		RecoverConfig: func(s *safeops.Store, id, name, why string) (string, string, bool) {
			_ = s.Recover(id)
			return "已还原", "notice", true
		},
		SetAuditOutcome:    func(context.Context, string, string) {},
		WaitMihomoHealthy:  func(time.Duration) bool { return mihomoOK },
		NoteSafeopsPending: func(id, name string) {},
		AuditSettled:       func(id, name, outcome, level string) { settledCalled = true },
		ReadNikkiRules:     func() ([]string, string, error) { return []string{"DOMAIN,a.example,DIRECT"}, "v1", nil },
		RefreshSQMState:    func() model.SQMTelemetry { return model.SQMTelemetry{Enabled: true} },
		TriggerTelemetry:   func() { triggerCalled = true },
	}

	// Non-router -> 503
	hOff := hooks
	hOff.InstalledRouter = func() bool { return false }
	rec := httptest.NewRecorder()
	StageConfig(rec, httptest.NewRequest(http.MethodPost, "/stage", nil), safeops.Service{Name: "sqm"}, safeops.Service{Name: "sqm"}, []byte("before\n"), []byte("after\n"), hOff)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("StageConfig non-router status = %d", rec.Code)
	}

	// Dirty UCI -> 409
	hDirty := hooks
	hDirty.UCIExecOutput = func(context.Context, ...string) ([]byte, error) { return []byte("sqm.x=1"), nil }
	rec = httptest.NewRecorder()
	StageConfig(rec, httptest.NewRequest(http.MethodPost, "/stage", nil), safeops.Service{Name: "sqm"}, safeops.Service{Name: "sqm"}, []byte("before\n"), []byte("after\n"), hDirty)
	if rec.Code != http.StatusConflict {
		t.Fatalf("StageConfig dirty UCI status = %d", rec.Code)
	}

	// Reload fail -> rollback + 503
	reloadErr = errors.New("reload boom")
	rec = httptest.NewRecorder()
	StageConfig(rec, httptest.NewRequest(http.MethodPost, "/stage", nil), safeops.Service{Name: "sqm"}, safeops.Service{Name: "sqm"}, []byte("before\n"), []byte("after\n"), hooks)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("StageConfig reload fail status = %d", rec.Code)
	}
	reloadErr = nil

	// Verify timeout -> rollback + 503
	verifyOK = false
	rec = httptest.NewRecorder()
	StageConfig(rec, httptest.NewRequest(http.MethodPost, "/stage", nil), safeops.Service{Name: "sqm"}, safeops.Service{Name: "sqm"}, []byte("before\n"), []byte("after\n"), hooks)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("StageConfig verify fail status = %d", rec.Code)
	}
	verifyOK = true

	// StageConfig success -> 202 Accepted
	rec = httptest.NewRecorder()
	StageConfig(rec, httptest.NewRequest(http.MethodPost, "/stage", nil), safeops.Service{Name: "sqm"}, safeops.Service{Name: "sqm"}, []byte("before\n"), []byte("after\n"), hooks)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("StageConfig ok status = %d body=%s", rec.Code, rec.Body.String())
	}
	var stageResp struct {
		Pending safeops.Pending `json:"pending"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stageResp)
	pendingID := stageResp.Pending.ID

	// RegisterRecoveryRoutes: GET pending, POST confirm
	mux := http.NewServeMux()
	RegisterRecoveryRoutes(mux, func() ConfigHooks { return hooks })

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/recovery", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":true`) {
		t.Fatalf("GET recovery pending = %d %s", rec.Code, rec.Body.String())
	}

	// POST invalid action -> 400
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/recovery", strings.NewReader(`{"id":"`+pendingID+`","action":"nope"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid action = %d", rec.Code)
	}

	// POST confirm -> 200 ok
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/recovery", strings.NewReader(`{"id":"`+pendingID+`","action":"confirm"}`)))
	if rec.Code != http.StatusOK || !settledCalled || !triggerCalled {
		t.Fatalf("POST confirm = %d body=%s", rec.Code, rec.Body.String())
	}

	// GET no pending
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/recovery", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending":false`) {
		t.Fatalf("GET recovery idle = %d %s", rec.Code, rec.Body.String())
	}

	// Stage again and test POST undo
	_ = os.WriteFile(cfgFile, []byte("before2\n"), 0o600)
	rec = httptest.NewRecorder()
	StageConfig(rec, httptest.NewRequest(http.MethodPost, "/stage", nil), safeops.Service{Name: "nikki"}, safeops.Service{Name: "nikki"}, []byte("before2\n"), []byte("after2\n"), hooks)
	_ = json.Unmarshal(rec.Body.Bytes(), &stageResp)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/recovery", strings.NewReader(`{"id":"`+stageResp.Pending.ID+`","action":"undo"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"rolledBack":true`) {
		t.Fatalf("POST undo = %d %s", rec.Code, rec.Body.String())
	}

	// NetworkChangesMiddleware
	auditWrapped := false
	mwHooks := ConfigHooks{
		InstalledRouter: func() bool { return false },
		AuditWrites: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				auditWrapped = true
				next.ServeHTTP(w, r)
			})
		},
	}
	mw := NetworkChangesMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), func() ConfigHooks { return mwHooks })
	rec = httptest.NewRecorder()
	mw.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/service", nil))
	if rec.Code != http.StatusOK || !auditWrapped {
		t.Fatalf("NetworkChangesMiddleware = %d wrapped=%v", rec.Code, auditWrapped)
	}
}

func TestSnapshotsRedactDiffAndRestore(t *testing.T) {
	defs := DefaultSnapshotResources("/etc/caddy/Caddyfile")
	if _, ok := SnapshotResourceByID(defs, "sqm"); !ok {
		t.Fatal("expected sqm in DefaultSnapshotResources")
	}
	if _, ok := SnapshotResourceByID(defs, "missing"); ok {
		t.Fatal("expected missing not found")
	}

	// RedactConfig across UCI, YAML list, Caddy basic_auth, acme_dns, bare & inline secrets
	secretSample := strings.Join([]string{
		`option password 'supersecret'`,
		`api_token: tok123`,
		`authentication:`,
		`  - user:pass`,
		`basic_auth /admin {`,
		`  admin $2a$14$hash`,
		`}`,
		`acme_dns cloudflare cf_secret_key`,
		`psk mywifi`,
		`{"uuid":"abc-123","other":"ok"}`,
	}, "\n")
	redacted := string(RedactConfig([]byte(secretSample)))
	for _, leaked := range []string{"supersecret", "tok123", "user:pass", "$2a$14$hash", "cf_secret_key", "mywifi", "abc-123"} {
		if strings.Contains(redacted, leaked) {
			t.Errorf("RedactConfig leaked %q in:\n%s", leaked, redacted)
		}
	}

	// DiffLines with long line clipping
	longA := strings.Repeat("a", 450)
	diff := DiffLines([]byte("line1\n"+longA+"\nline3\n"), []byte("line1\nchanged\nline3\n"))
	if len(diff) == 0 || !strings.HasSuffix(diff[2].Text, "…") {
		t.Fatalf("DiffLines = %+v", diff)
	}
	if len(DiffLines([]byte("same\n"), []byte("same\n"))) != 0 {
		t.Fatal("identical DiffLines should be empty")
	}

	// HandleSnapshots & HandleSnapshotRestore
	snapDir := t.TempDir()
	cfgDir := t.TempDir()
	sqmPath := filepath.Join(cfgDir, "sqm")
	netPath := filepath.Join(cfgDir, "network")
	_ = os.WriteFile(sqmPath, []byte("config queue 'homelab_wan'\n\toption enabled '1'\n"), 0o600)
	_ = os.WriteFile(netPath, []byte("option password 'secret'\n"), 0o600)

	var snapMu, nikkiMu, uciMu sync.Mutex
	var stagedCalled bool
	deps := SnapshotDeps{
		Dir: snapDir,
		Resources: []SnapshotResource{
			{ID: "sqm", Label: "SQM", Path: sqmPath, Restore: true},
			{ID: "network", Label: "Net", Path: netPath, Secret: true},
		},
		SnapMu:           &snapMu,
		NikkiMu:          &nikkiMu,
		UCIMu:            &uciMu,
		Confirmed:        func(r *http.Request, op, target string) bool { return r.Header.Get("X-OK") == "1" },
		ReadInitdEnabled: func(service string) (bool, error) { return true, nil },
		StageConfig: func(w http.ResponseWriter, r *http.Request, old, next safeops.Service, before, after []byte) {
			stagedCalled = true
			w.WriteHeader(http.StatusAccepted)
		},
		RecordAudit: func(string, string, string, map[string]string) {},
	}

	// POST create snapshot
	rec := httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodPost, "/snapshots", strings.NewReader(`{"note":"baseline"}`)), deps)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST snapshots = %d %s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Snapshot ConfigSnapshot `json:"snapshot"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &createResp)
	snapID := createResp.Snapshot.ID

	// GET list & GET diff
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodGet, "/snapshots", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), snapID) {
		t.Fatalf("GET list = %d %s", rec.Code, rec.Body.String())
	}
	_ = os.WriteFile(sqmPath, []byte("config queue 'homelab_wan'\n\toption enabled '0'\n"), 0o600)
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodGet, "/snapshots?id="+snapID+"&resource=sqm", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"same":false`) {
		t.Fatalf("GET diff = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodGet, "/snapshots?id="+snapID+"&resource=nope", nil), deps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET bad resource = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodDelete, "/snapshots", nil), deps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE snapshots without id = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodDelete, "/snapshots?id=../../etc/passwd", nil), deps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE snapshots traversal = %d", rec.Code)
	}
	// A second restore point, so deleting it leaves the one the restore test uses.
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodPost, "/snapshots", strings.NewReader(`{"note":"to delete"}`)), deps)
	var extraResp struct {
		Snapshot ConfigSnapshot `json:"snapshot"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &extraResp)
	if extraResp.Snapshot.ID == "" {
		t.Fatalf("second snapshot not created: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodDelete, "/snapshots?id="+extraResp.Snapshot.ID, nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("DELETE snapshots = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(snapDir, extraResp.Snapshot.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("snapshot file survived delete: %v", err)
	}
	rec = httptest.NewRecorder()
	HandleSnapshots(rec, httptest.NewRequest(http.MethodDelete, "/snapshots?id="+extraResp.Snapshot.ID, nil), deps)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing snapshot = %d", rec.Code)
	}

	// HandleSnapshotRestore: bad method, secret forbidden, unconfirmed, valid restore
	rec = httptest.NewRecorder()
	HandleSnapshotRestore(rec, httptest.NewRequest(http.MethodGet, "/restore", nil), deps)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET restore = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleSnapshotRestore(rec, httptest.NewRequest(http.MethodPost, "/restore", strings.NewReader(`{"id":"`+snapID+`","resource":"network"}`)), deps)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restore secret = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleSnapshotRestore(rec, httptest.NewRequest(http.MethodPost, "/restore", strings.NewReader(`{"id":"`+snapID+`","resource":"sqm"}`)), deps)
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("restore unconfirmed = %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/restore", strings.NewReader(`{"id":"`+snapID+`","resource":"sqm"}`))
	req.Header.Set("X-OK", "1")
	rec = httptest.NewRecorder()
	HandleSnapshotRestore(rec, req, deps)
	if rec.Code != http.StatusAccepted || !stagedCalled {
		t.Fatalf("restore ok = %d staged=%v body=%s", rec.Code, stagedCalled, rec.Body.String())
	}
}

func TestSQMAndProxyCoreAndHelpers(t *testing.T) {
	// ParseTCQdisc & ReadSQMQueues with stub tc
	tcJSON := `[{"kind":"cake","root":true,"options":{"bandwidth":12500000},"bytes":1000,"packets":10,"drops":1,"overlimits":2,"backlog":0,"qlen":0,"ecn_mark":3,"tins":[{"ecn_mark":4}]}]`
	q, ok := ParseTCQdisc([]byte(tcJSON), "eth0", "up")
	if !ok || q.Kind != "cake" || q.BandwidthKbps != 100000 || q.EcnMarks != 7 {
		t.Fatalf("ParseTCQdisc = %+v ok=%v", q, ok)
	}
	if _, ok := ParseTCQdisc([]byte(`bad`), "eth0", "up"); ok {
		t.Fatal("expected ParseTCQdisc false on bad json")
	}

	binDir := t.TempDir()
	installOpsStub(t, binDir, "tc", `echo '`+tcJSON+`'`)
	installOpsStub(t, binDir, "uci", `cat <<'EOF'
sqm.homelab_wan=queue
sqm.homelab_wan.enabled='1'
sqm.homelab_wan.interface='pppoe-wan'
sqm.homelab_wan.download='500000'
sqm.homelab_wan.upload='50000'
sqm.homelab_wan.qdisc='cake'
EOF`)
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	qs := ReadSQMQueues(context.Background(), "pppoe-wan")
	if len(qs) != 2 {
		t.Fatalf("ReadSQMQueues = %+v", qs)
	}
	if len(ReadSQMQueues(context.Background(), "bad iface!")) != 0 {
		t.Fatal("invalid iface should return empty queues")
	}

	// HandleSQMMode GET & POST invalid json & not installed
	var uciMu sync.Mutex
	sqmDeps := SQMDeps{
		InstalledRouter:  true,
		UCIMu:            &uciMu,
		CurrentWanDevice: func() string { return "pppoe-wan" },
		ReadInitdEnabled: func(string) (bool, error) { return true, nil },
	}
	rec := httptest.NewRecorder()
	HandleSQMMode(rec, httptest.NewRequest(http.MethodGet, "/sqm", nil), sqmDeps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"mode":"both"`) {
		t.Fatalf("GET sqm = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleSQMMode(rec, httptest.NewRequest(http.MethodPost, "/sqm", strings.NewReader("{bad")), sqmDeps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST sqm bad json = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleSQMMode(rec, httptest.NewRequest(http.MethodDelete, "/sqm", nil), sqmDeps)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE sqm = %d", rec.Code)
	}
	sqmDeps.InstalledRouter = false
	rec = httptest.NewRecorder()
	HandleSQMMode(rec, httptest.NewRequest(http.MethodGet, "/sqm", nil), sqmDeps)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("non-router sqm = %d", rec.Code)
	}

	// Proxy core: httptest Mihomo server + RefreshMihomoMetaDirect + BuildMihomoTelemetry
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"v1.18.0"}`))
		case "/configs":
			_, _ = w.Write([]byte(`{"mode":"Rule"}`))
		case "/proxies":
			_, _ = w.Write([]byte(`{"proxies":{"Proxy":{"type":"Selector","now":"NodeA"}}}`))
		case "/providers/proxies":
			_, _ = w.Write([]byte(`{"providers":{"p1":{"vehicleType":"HTTP","proxies":[{"name":"NodeA"}]},"p2":{"vehicleType":"Compatible"}}}`))
		case "/providers/rules":
			_, _ = w.Write([]byte(`{"providers":{"r1":{"name":"r1","behavior":"domain","ruleCount":42,"updatedAt":"2026-06-15T10:00:00Z"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := MihomoClientConfig{BaseURL: srv.URL, Secret: "sec", HTTPClient: srv.Client()}
	var metaMu, stateMu sync.Mutex
	var ver, mode string
	var proxies map[string]json.RawMessage
	var sel map[string]string
	var rss float64
	var at time.Time
	RefreshMihomoMetaDirect(context.Background(), cfg, true, &metaMu, &stateMu, &ver, &mode, &proxies, &sel, &rss, &at,
		func() float64 { return 64.5 },
		func(p map[string]json.RawMessage) map[string]string { return map[string]string{"Proxy": "NodeA"} })
	if ver != "v1.18.0" || mode != "rule" || len(proxies) != 2 || sel["Proxy"] != "NodeA" {
		t.Fatalf("RefreshMihomoMetaDirect mismatch: ver=%q mode=%q proxies=%d sel=%v", ver, mode, len(proxies), sel)
	}
	rprovs := FetchMihomoRuleProvidersOrNil(context.Background(), cfg)
	if len(rprovs) != 1 || rprovs[0].RuleCount != 42 {
		t.Fatalf("FetchMihomoRuleProvidersOrNil = %+v", rprovs)
	}
	tel := ReadMihomoTelemetryLocked(&stateMu, &traffic.LiveMihomoConnSummary{Online: true}, &ver, &mode, &proxies, &sel, &rss, &rprovs)
	if !tel.Online || tel.MemorySource != "rss" || tel.MemoryMB != 64.5 {
		t.Fatalf("ReadMihomoTelemetryLocked = %+v", tel)
	}
	RecoverPendingNikkiRollback("", cfg)
	RecoverPendingNikkiRollback(t.TempDir(), cfg)
	if !strings.HasSuffix(NikkiPendingRollbackPath("/tmp/x"), "nikki-mixin.pending-rollback.yaml") {
		t.Fatal("NikkiPendingRollbackPath mismatch")
	}

	// helpers.go functions
	m := map[string]string{"192.0.2.1": "BoxA"}
	if got := LookupLocked(&stateMu, m, []string{"192.0.2.1", "192.0.2.2"}); got["192.0.2.1"] != "BoxA" || len(got) != 1 {
		t.Fatalf("LookupLocked = %v", got)
	}
	if !HasKeyLocked(&stateMu, m, "192.0.2.1") || HasKeyLocked(&stateMu, m, "192.0.2.2") {
		t.Fatal("HasKeyLocked mismatch")
	}
	var buf bytes.Buffer
	ov := false
	_, _ = CappedWrite(&buf, 3, &ov, func() {}, []byte("abcd"))
	if !ov {
		t.Fatal("CappedWrite expected overflow")
	}
	if LatestSummarySafe[int](nil, nil) != nil || UnwrapOrNil[int](nil, nil) != nil {
		t.Fatal("nil helpers failed")
	}
	if LatestSummaryFn(&ov, func(*bool) *traffic.LiveMihomoConnSummary { return &traffic.LiveMihomoConnSummary{Online: true} })().Online != true {
		t.Fatal("LatestSummaryFn failed")
	}
	_, _, _, _, _, _, _, _ = NewToolSlots()
	if IfEq("a", "a", "yes") != "yes" || IfEq("a", "b", "yes") != "" {
		t.Fatal("IfEq failed")
	}
	site := &config.SiteConfig{StorageMounts: config.StorageMountsConfig{SecondaryMount: "/mnt/sata", SecondaryBlock: "/dev/sda1"}}
	if !OnSpinningDiskFromRoots("/mnt/sata/f", site, []string{"/mnt/extra"}, func(s string) string { return s }) {
		t.Fatal("OnSpinningDiskFromRoots failed")
	}
	sp, mp := SecondaryStatPath(site)
	if sp != "/sys/block/sda/stat" || mp != "/mnt/sata" {
		t.Fatalf("SecondaryStatPath = %q %q", sp, mp)
	}
	if sp0, mp0 := SecondaryStatPath(nil); sp0 != "" || mp0 != "" {
		t.Fatal("SecondaryStatPath(nil) should be empty")
	}
}

func makeTestPcap(little bool, pktLen int) []byte {
	var order binary.ByteOrder = binary.LittleEndian
	magic := []byte{0xd4, 0xc3, 0xb2, 0xa1}
	if !little {
		order = binary.BigEndian
		magic = []byte{0xa1, 0xb2, 0xc3, 0xd4}
	}
	hdr := make([]byte, 24)
	copy(hdr, magic)
	pkt := make([]byte, 16+pktLen)
	order.PutUint32(pkt[8:12], uint32(pktLen))
	order.PutUint32(pkt[12:16], uint32(pktLen))
	return append(hdr, pkt...)
}

func TestCaptureConntrackProbeAndToolsState(t *testing.T) {
	// CaptureArgs, TrimPcap, CaptureStore, HandleCapture
	args := CaptureArgs(CaptureTemplates[3], netip.MustParseAddr("192.0.2.5"))
	if args[len(args)-2] != "host" || args[len(args)-1] != "192.0.2.5" {
		t.Fatalf("CaptureArgs device = %v", args)
	}
	argsDNS := CaptureArgs(CaptureTemplates[1], netip.Addr{})
	if argsDNS[len(argsDNS)-1] != "53" {
		t.Fatalf("CaptureArgs dns = %v", argsDNS)
	}
	truncTail := make([]byte, 20)
	binary.LittleEndian.PutUint32(truncTail[8:12], 500) // declares 500 bytes, only 4 remain
	pcapLE := append(makeTestPcap(true, 10), truncTail...)
	if trimmed := TrimPcap(pcapLE); len(trimmed) != 24+16+10 {
		t.Fatalf("TrimPcap LE len = %d", len(trimmed))
	}
	pcapBE := makeTestPcap(false, 8)
	if trimmed := TrimPcap(pcapBE); len(trimmed) != 24+16+8 {
		t.Fatalf("TrimPcap BE len = %d", len(trimmed))
	}

	var changed int
	cs := &CaptureStore{}
	cs.SetOnChange(func(id string, data []byte, timer *time.Timer) { changed++ })
	capID := cs.Put("a.pcap", pcapBE)
	if name, data, ok := cs.Take(capID); !ok || name != "a.pcap" || len(data) != len(pcapBE) {
		t.Fatalf("CaptureStore.Take = %q %d %v", name, len(data), ok)
	}
	if _, _, ok := cs.Take(capID); ok {
		t.Fatal("second Take should fail")
	}

	var capOut []byte
	var capErr error
	capDeps := CaptureDeps{
		Store:       cs,
		Slot:        make(chan struct{}, 1),
		Run:         func(context.Context, ToolCmd) ([]byte, error) { return capOut, capErr },
		WanDevice:   func() string { return "pppoe-wan" },
		IsKnownIP:   func(ip string) bool { return false },
		Confirmed:   func(r *http.Request, op, target string) bool { return r.Header.Get("X-OK") == "1" },
		RecordAudit: func(string, string, string, map[string]string) {},
	}
	// GET templates & GET gone
	rec := httptest.NewRecorder()
	HandleCapture(rec, httptest.NewRequest(http.MethodGet, "/capture", nil), capDeps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "lan-dns") {
		t.Fatalf("GET capture templates = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleCapture(rec, httptest.NewRequest(http.MethodGet, "/capture?id=missing", nil), capDeps)
	if rec.Code != http.StatusGone {
		t.Fatalf("GET missing capture = %d", rec.Code)
	}
	// POST validations & errors & success + download
	rec = httptest.NewRecorder()
	HandleCapture(rec, httptest.NewRequest(http.MethodPost, "/capture", strings.NewReader(`{"template":"bad"}`)), capDeps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad template = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleCapture(rec, httptest.NewRequest(http.MethodPost, "/capture", strings.NewReader(`{"template":"device","ip":"192.0.2.5"}`)), capDeps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("non-private device ip = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleCapture(rec, httptest.NewRequest(http.MethodPost, "/capture", strings.NewReader(`{"template":"lan-dns"}`)), capDeps)
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("unconfirmed capture = %d", rec.Code)
	}
	capOut, capErr = pcapLE, ErrToolOverflow
	req := httptest.NewRequest(http.MethodPost, "/capture", strings.NewReader(`{"template":"wan"}`))
	req.Header.Set("X-OK", "1")
	rec = httptest.NewRecorder()
	HandleCapture(rec, req, capDeps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"capped":true`) {
		t.Fatalf("POST capture capped = %d %s", rec.Code, rec.Body.String())
	}
	var capResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &capResp)
	rec = httptest.NewRecorder()
	HandleCapture(rec, httptest.NewRequest(http.MethodGet, "/capture?id="+capResp.ID, nil), capDeps)
	if rec.Code != http.StatusOK || !PcapMagic(rec.Body.Bytes()) {
		t.Fatalf("GET capture download = %d", rec.Code)
	}

	// Conntrack: ScanConntrackWrapped, SelectRows, HandleConntrack, HandleSambaSessions, LocalAddrs
	ctFile := filepath.Join(t.TempDir(), "nf_conntrack")
	ctContent := strings.Join([]string{
		"ipv4 2 tcp 6 300 ESTABLISHED src=192.0.2.10 dst=192.0.2.1 sport=51234 dport=445 packets=10 bytes=4096 src=192.0.2.1 dst=192.0.2.10 sport=445 dport=51234 packets=8 bytes=2048 [ASSURED] mark=0",
		"ipv6 10 udp 17 60 src=2001:db8::10 dst=2001:db8::53 sport=40000 dport=53 packets=1 bytes=80 [UNREPLIED] src=2001:db8::53 dst=2001:db8::10 sport=53 dport=40000 packets=0 bytes=0",
	}, "\n") + "\n"
	_ = os.WriteFile(ctFile, []byte(ctContent), 0o600)

	var cache atomic.Pointer[ConntrackSnapshot]
	var wrapped atomic.Pointer[ConntrackSnapshot]
	snap, err := ScanConntrackWrapped(context.Background(), &cache, &wrapped, ctFile, false,
		func(s *ConntrackSnapshot) *ConntrackSnapshot { return s },
		func(s *ConntrackSnapshot) *ConntrackSnapshot { return s })
	if err != nil || len(snap.Offsets) != 2 || len(snap.Samba) != 1 {
		t.Fatalf("ScanConntrackWrapped = %+v err=%v", snap, err)
	}
	// Cache hit
	if snap2, err := ScanConntrackWrapped(context.Background(), &cache, &wrapped, ctFile, false,
		func(s *ConntrackSnapshot) *ConntrackSnapshot { return s },
		func(s *ConntrackSnapshot) *ConntrackSnapshot { return s }); err != nil || snap2 != snap {
		t.Fatalf("expected cached conntrack snapshot")
	}

	ctPath := ctFile
	scanDep := ScanConntrackDep(func(ctx context.Context, p string, fresh bool) (*ConntrackSnapshot, error) {
		return ScanConntrack(ctx, &cache, p, fresh, nil)
	}, &ctPath, func(s *ConntrackSnapshot) *ConntrackSnapshot { return s })
	ctDeps := ConntrackDeps{
		Slot:       make(chan struct{}, 1),
		Scan:       scanDep,
		LocalAddrs: func() map[string]bool { return map[string]bool{"192.0.2.1": true} },
		LookupName: func(ips []string) map[string]string { return map[string]string{"192.0.2.10": "Laptop"} },
	}
	rec = httptest.NewRecorder()
	HandleConntrack(rec, httptest.NewRequest(http.MethodGet, "/ct?q=2001:db8::10&proto=udp", nil), ctDeps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"matched":1`) {
		t.Fatalf("HandleConntrack v6 filter = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleConntrack(rec, httptest.NewRequest(http.MethodGet, "/ct?q=established&state=ESTABLISHED", nil), ctDeps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Laptop") {
		t.Fatalf("HandleConntrack text filter = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleSambaSessions(rec, httptest.NewRequest(http.MethodGet, "/samba", nil), ctDeps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"inBytes":4096`) {
		t.Fatalf("HandleSambaSessions = %d %s", rec.Code, rec.Body.String())
	}
	_ = LocalAddrs()

	// Probe: TraceArgs, ParseTraceHop, HandleTraceroute, HandleMDNS
	if a := TraceArgs("example.invalid", false); a[0] != "-4" {
		t.Fatalf("TraceArgs v4 = %v", a)
	}
	if a := TraceArgs("2001:db8::1", true); a[0] != "-6" {
		t.Fatalf("TraceArgs v6 = %v", a)
	}
	if h, ok := ParseTraceHop("1 100.64.1.1 3.5 ms"); !ok || h.Scope != "cgnat" || *h.Ms != 3.5 {
		t.Fatalf("ParseTraceHop cgnat = %+v ok=%v", h, ok)
	}
	if h, ok := ParseTraceHop("2 127.0.0.1 0.5 ms"); !ok || h.Scope != "lan" {
		t.Fatalf("ParseTraceHop lan = %+v ok=%v", h, ok)
	}
	if h, ok := ParseTraceHop("3 *"); !ok || !h.Lost {
		t.Fatalf("ParseTraceHop lost = %+v ok=%v", h, ok)
	}
	rec = httptest.NewRecorder()
	HandleTraceroute(rec, httptest.NewRequest(http.MethodGet, "/trace?target=203.0.113.1", nil), make(chan struct{}, 1), func(ctx context.Context, c ToolCmd) ([]byte, error) {
		c.OnLine("1 203.0.113.1 4.2 ms")
		return nil, nil
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"end":"done"`) {
		t.Fatalf("HandleTraceroute = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleMDNS(rec, httptest.NewRequest(http.MethodGet, "/mdns", nil), make(chan struct{}, 1), func(ctx context.Context, c ToolCmd) ([]byte, error) {
		return []byte("=;br-lan;IPv4;Lab\\032Printer;_http._tcp;local;printer.example;192.0.2.40;80;\"path=/\"\n"), nil
	}, func(ips []string) map[string]string { return map[string]string{"192.0.2.40": "Printer"} })
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Lab Printer") {
		t.Fatalf("HandleMDNS = %d %s", rec.Code, rec.Body.String())
	}

	// tools_state.go: RunToolCmd, AllowAPLogCmd, ConfirmStore, targets
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	_ = os.WriteFile(keyPath, []byte("k"), 0o600)
	allowAP := AllowAPLogCmd(true, []string{"-i", keyPath, "host"}, 1024, keyPath)
	if !allowAP(ToolCmd{Name: "/usr/bin/ssh", Args: []string{"-i", keyPath, "host"}, MaxOut: 512, Timeout: 2 * time.Second}) {
		t.Fatal("AllowAPLogCmd should allow valid cmd")
	}
	if allowAP(ToolCmd{Name: "/bin/sh"}) {
		t.Fatal("AllowAPLogCmd should reject non-ssh")
	}

	// RunToolCmd: invalid limits, ap-log denied, job busy, normal + OnLine, overflow
	if _, err := RunToolCmd(context.Background(), ToolCmd{Timeout: 0, MaxOut: 10}, ToolRunHooks{}); err == nil {
		t.Fatal("expected invalid limits error")
	}
	if _, err := RunToolCmd(context.Background(), ToolCmd{Class: "ap-log", Name: "echo", Timeout: time.Second, MaxOut: 64}, ToolRunHooks{}); !errors.Is(err, ErrToolUnavailable) {
		t.Fatalf("ap-log denied = %v", err)
	}
	if _, err := RunToolCmd(context.Background(), ToolCmd{Class: "probe", Name: "echo", Timeout: time.Second, MaxOut: 64}, ToolRunHooks{
		PrepareJob: func(*exec.Cmd, string, bool) (func(), error) { return nil, sysx.ErrJobBusy },
	}); !errors.Is(err, ErrToolBusy) {
		t.Fatalf("job busy = %v", err)
	}
	var lines []string
	out, err := RunToolCmd(context.Background(), ToolCmd{
		Class: "probe", Name: "printf", Args: []string{"l1\nl2\n"}, Timeout: 2 * time.Second, MaxOut: 64,
		OnLine: func(l string) { lines = append(lines, l) },
	}, ToolRunHooks{PrepareJob: func(*exec.Cmd, string, bool) (func(), error) { return func() {}, nil }})
	if err != nil || len(lines) != 2 || !strings.Contains(string(out), "l1") {
		t.Fatalf("RunToolCmd ok: out=%q lines=%v err=%v", string(out), lines, err)
	}
	if _, err := RunToolCmd(context.Background(), ToolCmd{
		Class: "probe", Name: "printf", Args: []string{"0123456789abcdef"}, Timeout: 2 * time.Second, MaxOut: 4,
	}, ToolRunHooks{PrepareJob: func(*exec.Cmd, string, bool) (func(), error) { return func() {}, nil }}); !errors.Is(err, ErrToolOverflow) {
		t.Fatalf("RunToolCmd overflow = %v", err)
	}

	// Targets & ConfirmStore + ConfirmIssueMirror/ConfirmConsumeMirror
	sum := sha256.Sum256([]byte("rules"))
	pfTarget := "rules:" + hex.EncodeToString(sum[:])
	if !IsValidPortForwardTarget(pfTarget) || IsValidPortForwardTarget("rules:short") {
		t.Fatal("IsValidPortForwardTarget mismatch")
	}
	ctTgt := CronCreateTarget("0 * * * *", "/bin/true")
	if !IsValidCronCreateTarget(ctTgt) {
		t.Fatal("CronCreateTarget invalid")
	}
	if !strings.HasPrefix(DriveDeleteTarget("nvme", "/a/b", []string{"z", "a"}), "nvme:/a/b:") {
		t.Fatal("DriveDeleteTarget mismatch")
	}

	var cStore ConfirmStore
	var mMu sync.Mutex
	var mItems map[string]ConfirmItem
	t0 := time.Now()
	if _, ok := cStore.Issue("port-forward", "bad", "192.0.2.9", t0); ok {
		t.Fatal("invalid port-forward target should fail")
	}
	tok, ok := ConfirmIssueMirror(&cStore, &mMu, &mItems, "port-forward", pfTarget, "192.0.2.9", t0, func(i ConfirmItem) ConfirmItem { return i })
	if !ok || tok == "" {
		t.Fatal("ConfirmIssueMirror failed")
	}
	if !ConfirmConsumeMirror(&cStore, &mMu, mItems, tok, "port-forward", pfTarget, "192.0.2.9", t0.Add(time.Second), func(i ConfirmItem) time.Time { return i.Issued }) {
		t.Fatal("ConfirmConsumeMirror failed")
	}
	// Eviction beyond ConfirmCapacity
	for i := 0; i < ConfirmCapacity+3; i++ {
		_, _ = cStore.Issue("reboot", "now", "192.0.2.9", t0.Add(time.Duration(i)*time.Millisecond))
	}
}

func TestHostWrappersAndNotifierRun(t *testing.T) {
	// NotifyPath + Notifier.Run exit on cancel
	if NotifyPath(t.TempDir(), false, nil) == "" {
		t.Fatal("NotifyPath should return path")
	}
	n := NewNotifier(filepath.Join(t.TempDir(), "notify.json"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	n.Run(ctx)

	// Host forwarding wrappers
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"version":"v1.18.0"}`))
		case "/providers/rules":
			_, _ = w.Write([]byte(`{"providers":{}}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	var snapMu, nikkiMu, uciMu, stateMu, metaMu sync.Mutex
	ver, mode := "", ""
	var prx map[string]json.RawMessage
	var sel map[string]string
	var rss float64
	var at time.Time
	var rprovs []model.MihomoRuleProvider
	snapDir := t.TempDir()
	cfgFile := filepath.Join(t.TempDir(), "sqm")
	_ = os.WriteFile(cfgFile, []byte("config queue 'homelab_wan'\n\toption enabled '1'\n"), 0o600)

	h := Host{
		Ctx:       context.Background(),
		DataDir:   t.TempDir(),
		Installed: false,
		Notifier:  n,
		Config:    ConfigHooks{InstalledRouter: func() bool { return false }},
		Resources: []SnapshotResource{{ID: "sqm", Label: "SQM", Path: cfgFile, Restore: true}},
		SnapMu:    &snapMu, NikkiMu: &nikkiMu, UCIMu: &uciMu, StateMu: &stateMu, MetaMu: &metaMu,
		Capture:     &CaptureStore{},
		CaptureSlot: make(chan struct{}, 1),
		CTSlot:      make(chan struct{}, 1),
		TraceSlot:   make(chan struct{}, 1),
		ProbeSlot:   make(chan struct{}, 1),
		RunTool: func(context.Context, ToolCmd) ([]byte, error) {
			return nil, nil
		},
		WanDev:       func() string { return "pppoe-wan" },
		CapWanDev:    func() string { return "pppoe-wan" },
		InitdEnabled: func(string) (bool, error) { return true, nil },
		Confirmed:    func(*http.Request, string, string) bool { return false },
		IPToName:     map[string]string{"192.0.2.1": "Box"},
		IPToMac:      map[string]string{"192.0.2.1": "02:00:00:00:00:01"},
		ScanCT: func(context.Context, bool) (*ConntrackSnapshot, error) {
			return &ConntrackSnapshot{}, nil
		},
		LocalAddrs: func() map[string]bool { return map[string]bool{"192.0.2.1": true} },
		Mihomo:     MihomoClientConfig{BaseURL: srv.URL, HTTPClient: srv.Client()},
		MihomoVer:  &ver, MihomoMode: &mode, MihomoPrx: &prx, MihomoSel: &sel, MihomoRSS: &rss, MihomoAt: &at,
		RuleProvs: &rprovs,
		LatestSum: func() *traffic.LiveMihomoConnSummary { return &traffic.LiveMihomoConnSummary{Online: true} },
		SnapDir:   snapDir,
		StageFn:   func(http.ResponseWriter, *http.Request, safeops.Service, safeops.Service, []byte, []byte) {},
	}

	mux := http.NewServeMux()
	h.RegNotify(mux)
	h.RegRecovery(mux, func() Host { return h })
	mw := h.NetChanges(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), func() Host { return h })
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if rec.Code != 200 {
		t.Fatalf("NetChanges status = %d", rec.Code)
	}
	if _, err := CreateSnapshot(h.SnapDir, h.Resources, "host-snap"); err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	h.Stage(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/s", nil), safeops.Service{Name: "sqm"}, safeops.Service{Name: "sqm"}, nil, nil)
	h.Snaps(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/snaps", nil))
	h.SnapRestore(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/restore", nil))
	h.SQMMode(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/sqm", nil))
	h.SQMApply(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/sqm", nil), SQMOff, 0, 0)
	if resp, err := h.MReq(context.Background(), http.MethodGet, "/version", nil); err != nil {
		t.Fatalf("MReq: %v", err)
	} else {
		_ = resp.Body.Close()
	}
	if !h.MWait(time.Second) {
		t.Fatal("MWait should succeed")
	}
	h.MRecover()
	_, _ = h.MRulesErr()
	_ = h.MRules()
	h.MRefresh(true)
	_ = h.MRead()
	h.CT(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ct", nil))
	h.Samba(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/samba", nil))
	h.Trace(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/trace?target=203.0.113.1", nil))
	h.MDNS(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/mdns", nil))
	h.Cap(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/cap", nil))
}
