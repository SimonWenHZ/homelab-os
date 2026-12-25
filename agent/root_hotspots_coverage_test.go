package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homelab-agent/internal/config"
	gw "homelab-agent/internal/gateway"
	"homelab-agent/internal/safeops"
	"homelab-agent/internal/store"
)

// =============================================================================
// Shared test helpers (prefixed with rhc to avoid collisions with existing tests)
// =============================================================================

var rhcOrigObserveCakeStatus = observeCakeStatus

type rhcNoFlushWriter struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (w *rhcNoFlushWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *rhcNoFlushWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *rhcNoFlushWriter) WriteHeader(code int)        { w.code = code }

func rhcRenameNoReplace(oldPath, newPath string) error {
	if _, err := os.Lstat(newPath); err == nil {
		return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: os.ErrExist}
	}
	return os.Rename(oldPath, newPath)
}

func rhcInstallRenameShim(t *testing.T, fn func(string, string) error) {
	t.Helper()
	orig := fileRenameNoReplace
	fileRenameNoReplace = fn
	t.Cleanup(func() { fileRenameNoReplace = orig })
}

func rhcWriteStubBin(t *testing.T, dir, name, script string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatalf("write stub %s: %v", name, err)
	}
	return p
}

func rhcPrependPATH(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func rhcNewAgent(t *testing.T, mihomoURL string) *Agent {
	t.Helper()
	dir := t.TempDir()
	staticDir := filepath.Join(dir, "static")
	_ = os.MkdirAll(staticDir, 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{
		life: agentLifecycle{
			cfg:        Config{DataDir: dir, StaticDir: staticDir, MihomoURL: mihomoURL, MihomoSecret: "lab-secret"},
			ctx:        ctx,
			cancel:     cancel,
			httpClient: &http.Client{Timeout: 3 * time.Second},
			osVersion:  "LabOS 24.10",
		},
		sub: agentSubsystems{
			traffic:      NewTrafficCollector(dir),
			audit:        NewClientAuditStore(dir),
			health:       NewHealthHistory(dir, false),
			notify:       newNotifier(filepath.Join(dir, "notify.sock")),
			ipVendors:    NewIPVendorResolver(dir),
			radioHistory: NewRadioHistoryStore(dir),
			portHistory:  NewPortHistoryStore(dir),
			autopilot:    NewProxyAutopilot(dir, testAutopilotTopology(t)),
		},
		rates: agentRateState{
			prevPortSamples: make(map[string]prevPortState),
		},
		clients: agentClientIdentity{
			aliases:          make(map[string]string),
			clientModels:     make(map[string]string),
			ipToName:         make(map[string]string),
			ipToMac:          make(map[string]string),
			macToIPv4:        make(map[string]string),
			clientSparklines: make(map[string]store.ClientSparkline),
		},
		cache: agentTelemetryCaches{
			dockerStats:    make(map[string]dockerStatSample),
			dockerPrevCPU:  make(map[string][2]uint64),
			sataState:      "standby",
			refreshTelemCh: make(chan struct{}, 1),
			refreshAsyncCh: make(chan struct{}, 1),
		},
		wireless: agentWirelessState{
			apClients: make(map[string]apClientInfo),
		},
		ops: agentOpsLocks{
			proxyTestSem: make(chan struct{}, 1),
			lanSpeedSem:  make(chan struct{}, 2),
		},
	}
	t.Cleanup(func() {
		cancel()
		a.life.workers.Wait()
	})
	return a
}

func rhcRouteReq(h http.Handler, method, target, body, contentType, clientIP, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = clientIP + ":43210"
	req.Host = "console.example"
	req.Header.Set("Origin", "http://console.example")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("X-HL-Confirm", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func rhcMultipartUploadReq(t *testing.T, target string, files map[string]string, extraFields map[string]string, clientIP string) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range extraFields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		p, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.RemoteAddr = clientIP + ":43210"
	req.Host = "console.example"
	req.Header.Set("Origin", "http://console.example")
	return req
}

func rhcSetupMockSafeOps(t *testing.T, cfgMap map[string]string) *safeops.Store {
	t.Helper()
	storeDir := filepath.Join(t.TempDir(), "journal")
	st := &safeops.Store{
		Dir:     storeDir,
		Config:  cfgMap,
		Boot:    "lab-boot-1",
		Elapsed: func() time.Duration { return 10 * time.Second },
		Restore: func(svc safeops.Service) error { return nil },
	}
	origInstalled, origFactory := configInstalledRouter, configStoreFactory
	origAlive, origReload, origVerify := configGuardianAlive, configGuardianReload, configGuardianVerify
	origUCIRun, origUCIOut := configUCIExecRun, configUCIExecOutput
	origTimeout, origTick := configVerifyTimeout, configVerifyTick
	t.Cleanup(func() {
		configInstalledRouter = origInstalled
		configStoreFactory = origFactory
		configGuardianAlive = origAlive
		configGuardianReload = origReload
		configGuardianVerify = origVerify
		configUCIExecRun = origUCIRun
		configUCIExecOutput = origUCIOut
		configVerifyTimeout = origTimeout
		configVerifyTick = origTick
	})
	configInstalledRouter = func() bool { return true }
	configStoreFactory = func() *safeops.Store { return st }
	configGuardianAlive = func() bool { return true }
	configGuardianReload = func(ctx context.Context, svc safeops.Service, restore bool) error { return nil }
	configGuardianVerify = func(id string) bool { return true }
	configUCIExecRun = func(ctx context.Context, args ...string) error { return nil }
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return nil, nil }
	configVerifyTimeout = 60 * time.Millisecond
	configVerifyTick = 10 * time.Millisecond
	return st
}

// =============================================================================
// 1. HOTSPOT: routes_filewrites.go (all 5 write endpoints + rollbacks)
// =============================================================================

func TestHotspot_FileWrites_AllEndpointsAndRollbacks(t *testing.T) {
	installTestSite(t)
	sata, nvme := testDrives(t)
	rhcInstallRenameShim(t, rhcRenameNoReplace)

	a := rhcNewAgent(t, "")
	h := a.routes()
	const client = "192.0.2.50"

	// --- MKDIR ---
	if rec := rhcRouteReq(h, http.MethodGet, "/api/v1/files/mkdir", "", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("mkdir GET: want 405, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", "{bad", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("mkdir bad json: want 400, got %d", rec.Code)
	}
	for _, bad := range []string{"", "..", "a/b"} {
		body := fmt.Sprintf(`{"root":"sata","dir":"/","name":%q}`, bad)
		if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", body, "", client, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("mkdir invalid name %q: want 400, got %d", bad, rec.Code)
		}
	}
	// Protected entry at nvme root
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", `{"root":"nvme","dir":"/","name":"apps"}`, "", client, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("mkdir protected apps: want 403, got %d", rec.Code)
	}
	// exFAT invalid trailing dot
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", `{"root":"sata","dir":"/","name":"bad."}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("mkdir exfat trailing dot: want 400, got %d", rec.Code)
	}
	// Lock contention on all 5 endpoints
	driveFilesMu.Lock()
	for _, ep := range []struct{ path, body string }{
		{"/api/v1/files/mkdir", `{"root":"sata","name":"locked"}`},
		{"/api/v1/files/move", `{"root":"sata","fromDir":"/","toDir":"/dst","names":["a"]}`},
		{"/api/v1/files/batch-rename", `{"root":"sata","dir":"/","items":[{"from":"a","to":"b"}]}`},
		{"/api/v1/files/delete", `{"root":"sata","dir":"/","names":["a"]}`},
		{"/api/v1/files/upload?root=sata&dir=/", ``},
	} {
		if rec := rhcRouteReq(h, http.MethodPost, ep.path, ep.body, "", client, ""); rec.Code != http.StatusConflict {
			driveFilesMu.Unlock()
			t.Fatalf("%s while locked: want 409, got %d", ep.path, rec.Code)
		}
	}
	driveFilesMu.Unlock()

	// Mkdir success + duplicate 409
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", `{"root":"sata","dir":"/","name":"inbox"}`, "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("mkdir success: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", `{"root":"sata","dir":"/","name":"inbox"}`, "", client, ""); rec.Code != http.StatusConflict {
		t.Fatalf("mkdir duplicate: want 409, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/mkdir", `{"root":"sata","dir":"/","name":"archive"}`, "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("mkdir archive: want 200, got %d", rec.Code)
	}

	// --- UPLOAD ---
	if rec := rhcRouteReq(h, http.MethodGet, "/api/v1/files/upload?root=sata&dir=/", "", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("upload GET: want 405, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/upload?root=sata&dir=/missing", "", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("upload missing dir: want 404, got %d", rec.Code)
	}
	_ = os.WriteFile(filepath.Join(sata, "regular.txt"), []byte("x"), 0o644)
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/upload?root=sata&dir=/regular.txt", "", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("upload file-as-dir: want 400, got %d", rec.Code)
	}
	_ = os.Remove(filepath.Join(sata, "regular.txt"))
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/upload?root=sata&dir=/inbox", "not-multipart", "text/plain", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("upload non-multipart: want 400, got %d", rec.Code)
	}
	// Malformed multipart stream
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/upload?root=sata&dir=/inbox", "--broken", "multipart/form-data; boundary=xyz", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("upload broken multipart: want 400, got %d", rec.Code)
	}
	// Empty multipart (form field only, no files)
	recEmpty := httptest.NewRecorder()
	h.ServeHTTP(recEmpty, rhcMultipartUploadReq(t, "/api/v1/files/upload?root=sata&dir=/inbox", nil, map[string]string{"note": "hi"}, client))
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("upload empty multipart: want 400, got %d", recEmpty.Code)
	}
	// Bad exFAT filename
	recBadName := httptest.NewRecorder()
	h.ServeHTTP(recBadName, rhcMultipartUploadReq(t, "/api/v1/files/upload?root=sata&dir=/inbox", map[string]string{"bad?.txt": "x"}, nil, client))
	if recBadName.Code != http.StatusBadRequest {
		t.Fatalf("upload bad exfat name: want 400, got %d", recBadName.Code)
	}
	// Multi-file upload success
	recUp := httptest.NewRecorder()
	h.ServeHTTP(recUp, rhcMultipartUploadReq(t, "/api/v1/files/upload?root=sata&dir=/inbox", map[string]string{"a.txt": "alpha", "b.txt": "beta"}, nil, client))
	if recUp.Code != http.StatusOK || !strings.Contains(recUp.Body.String(), `"uploaded":2`) {
		t.Fatalf("upload success: want 200 uploaded=2, got %d (%s)", recUp.Code, recUp.Body.String())
	}
	// Upload conflict 409
	recDup := httptest.NewRecorder()
	h.ServeHTTP(recDup, rhcMultipartUploadReq(t, "/api/v1/files/upload?root=sata&dir=/inbox", map[string]string{"a.txt": "dup"}, nil, client))
	if recDup.Code != http.StatusConflict {
		t.Fatalf("upload duplicate: want 409, got %d (%s)", recDup.Code, recDup.Body.String())
	}
	// Upload rename generic failure 500
	fileRenameNoReplace = func(oldPath, newPath string) error { return errors.New("io error") }
	recErr := httptest.NewRecorder()
	h.ServeHTTP(recErr, rhcMultipartUploadReq(t, "/api/v1/files/upload?root=sata&dir=/inbox", map[string]string{"c.txt": "gamma"}, nil, client))
	if recErr.Code != http.StatusInternalServerError {
		t.Fatalf("upload rename err: want 500, got %d", recErr.Code)
	}
	fileRenameNoReplace = rhcRenameNoReplace

	// --- MOVE ---
	if rec := rhcRouteReq(h, http.MethodGet, "/api/v1/files/move", "", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("move GET: want 405, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", "{bad", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("move bad json: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/archive","names":[]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("move empty names: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/inbox","names":["a.txt"]}`, "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("move same dir noop: want 200, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/nope","names":["a.txt"]}`, "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("move missing target dir: want 404, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/inbox/a.txt","names":["a.txt"]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("move file-as-target-dir: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/archive","names":[".."]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("move invalid filename: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/archive","names":["missing.txt"]}`, "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("move missing source: want 404, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/","toDir":"/inbox","names":["inbox"]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("move into self: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"nvme","fromDir":"/","toDir":"/","names":["apps"]}`, "", client, ""); rec.Code != http.StatusOK {
		// same dir returns 200; test protected move to a writable subdir on nvme
		_ = rec
	}
	_ = os.MkdirAll(filepath.Join(nvme, "work"), 0o755)
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"nvme","fromDir":"/","toDir":"/work","names":["apps"]}`, "", client, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("move protected entry: want 403, got %d", rec.Code)
	}
	// Conflict rollback: create archive/b.txt then try moving a.txt + b.txt
	if err := os.WriteFile(filepath.Join(sata, "archive", "b.txt"), []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	recMoveRb := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/archive","names":["a.txt","A.TXT","b.txt"]}`, "", client, "")
	if recMoveRb.Code != http.StatusConflict || !strings.Contains(recMoveRb.Body.String(), `"rolledBack":true`) {
		t.Fatalf("move conflict rollback: want 409 rolledBack=true, got %d (%s)", recMoveRb.Code, recMoveRb.Body.String())
	}
	// Verify a.txt was rolled back to inbox
	if _, err := os.Stat(filepath.Join(sata, "inbox", "a.txt")); err != nil {
		t.Fatalf("expected a.txt restored to inbox after rollback: %v", err)
	}
	// Generic error during move rollback (including failed rollback branch)
	var moveCalls int
	fileRenameNoReplace = func(oldPath, newPath string) error {
		moveCalls++
		if moveCalls == 1 {
			return rhcRenameNoReplace(oldPath, newPath)
		}
		return errors.New("disk io fail")
	}
	recMoveErr := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/archive","names":["a.txt","b.txt"]}`, "", client, "")
	if recMoveErr.Code != http.StatusInternalServerError || !strings.Contains(recMoveErr.Body.String(), `"rolledBack":false`) {
		t.Fatalf("move io fail: want 500 rolledBack=false, got %d (%s)", recMoveErr.Code, recMoveErr.Body.String())
	}
	fileRenameNoReplace = rhcRenameNoReplace
	// Move a.txt back from archive to inbox and remove conflict archive/b.txt
	_ = os.Rename(filepath.Join(sata, "archive", "a.txt"), filepath.Join(sata, "inbox", "a.txt"))
	_ = os.Remove(filepath.Join(sata, "archive", "b.txt"))
	// Move success
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/move", `{"root":"sata","fromDir":"/inbox","toDir":"/archive","names":["a.txt","b.txt"]}`, "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"moved":2`) {
		t.Fatalf("move success: want 200 moved=2, got %d (%s)", rec.Code, rec.Body.String())
	}

	// --- BATCH RENAME ---
	if rec := rhcRouteReq(h, http.MethodGet, "/api/v1/files/batch-rename", "", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("batch-rename GET: want 405, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", "{bad", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch-rename bad json: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch-rename empty: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/missing","items":[{"from":"a","to":"b"}]}`, "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("batch-rename missing dir: want 404, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive/a.txt","items":[{"from":"a","to":"b"}]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch-rename file-as-dir: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"nvme","dir":"/","items":[{"from":"docker","to":"docker2"}]}`, "", client, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("batch-rename protected: want 403, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"../x"}]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch-rename bad target: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"bad*.txt"}]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch-rename exfat char: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"a.txt"}]}`, "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"renamed":0`) {
		t.Fatalf("batch-rename noop: want 200 renamed=0, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"x.txt"},{"from":"A.TXT","to":"y.txt"}]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("batch-rename duplicate from: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"x.txt"},{"from":"b.txt","to":"X.TXT"}]}`, "", client, ""); rec.Code != http.StatusConflict {
		t.Fatalf("batch-rename duplicate to: want 409, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"nope.txt","to":"x.txt"}]}`, "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("batch-rename missing src: want 404, got %d", rec.Code)
	}
	// Escaping symlink rejection
	_ = os.Symlink("/etc/hosts", filepath.Join(sata, "archive", "escape.lnk"))
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"escape.lnk","to":"ok.lnk"}]}`, "", client, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("batch-rename escaping symlink: want 403, got %d", rec.Code)
	}
	_ = os.Remove(filepath.Join(sata, "archive", "escape.lnk"))
	// Conflict with existing untouched file
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"B.TXT"}]}`, "", client, ""); rec.Code != http.StatusConflict {
		t.Fatalf("batch-rename conflict existing: want 409, got %d", rec.Code)
	}
	// Swap rename (a.txt <-> b.txt) success!
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"b.txt"},{"from":"b.txt","to":"a.txt"}]}`, "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"renamed":2`) {
		t.Fatalf("batch-rename swap: want 200 renamed=2, got %d (%s)", rec.Code, rec.Body.String())
	}
	// Case-only rename on exFAT
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"a.txt","to":"A.txt"}]}`, "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("batch-rename case-only: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	// Phase-1 failure rollback (2nd tmp rename returns ErrExist)
	var p1 int
	fileRenameNoReplace = func(oldPath, newPath string) error {
		p1++
		if p1 == 2 {
			return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: os.ErrExist}
		}
		return rhcRenameNoReplace(oldPath, newPath)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"A.txt","to":"x.txt"},{"from":"b.txt","to":"y.txt"}]}`, "", client, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"rolledBack":true`) {
		t.Fatalf("batch-rename phase1 rollback: want 409 rolledBack=true, got %d (%s)", rec.Code, rec.Body.String())
	}
	// Phase-2 failure rollback (4th rename returns ErrExist -> rolls back dst + tmp)
	var p2 int
	fileRenameNoReplace = func(oldPath, newPath string) error {
		p2++
		if p2 == 4 {
			return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: os.ErrExist}
		}
		return rhcRenameNoReplace(oldPath, newPath)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/batch-rename", `{"root":"sata","dir":"/archive","items":[{"from":"A.txt","to":"x.txt"},{"from":"b.txt","to":"y.txt"}]}`, "", client, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"rolledBack":true`) {
		t.Fatalf("batch-rename phase2 rollback: want 409 rolledBack=true, got %d (%s)", rec.Code, rec.Body.String())
	}
	fileRenameNoReplace = rhcRenameNoReplace

	// --- DELETE ---
	if rec := rhcRouteReq(h, http.MethodGet, "/api/v1/files/delete", "", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete GET: want 405, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/delete", "{bad", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete bad json: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/delete", `{"root":"sata","dir":"/archive","names":[]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete empty: want 400, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/delete", `{"root":"sata","dir":"/missing","names":["A.txt"]}`, "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing dir: want 404, got %d", rec.Code)
	}
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/delete", `{"root":"sata","dir":"/archive/A.txt","names":["A.txt"]}`, "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delete file-as-dir: want 400, got %d", rec.Code)
	}
	_ = os.Symlink(filepath.Join(sata, "archive", "b.txt"), filepath.Join(sata, "archive", "sym.txt"))
	// Missing confirm -> 428
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/delete", `{"root":"sata","dir":"/archive","names":["A.txt","a.txt","sym.txt"]}`, "", client, ""); rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("delete missing confirm: want 428, got %d", rec.Code)
	}
	tok := issueOpsConfirm(t, a, "drive-delete", driveDeleteTarget("sata", "/archive", []string{"A.txt", "a.txt", "sym.txt"}), client)
	if rec := rhcRouteReq(h, http.MethodPost, "/api/v1/files/delete", `{"root":"sata","dir":"/archive","names":["A.txt","a.txt","sym.txt"]}`, "", client, tok); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":2`) {
		t.Fatalf("delete confirmed: want 200 deleted=2, got %d (%s)", rec.Code, rec.Body.String())
	}
}

// =============================================================================
// 2. HOTSPOT: routes_gateway_ops.go (port-forwards GET/POST + LAN helpers)
// =============================================================================

func TestHotspot_GatewayOps_PortForwardsAndHelpers(t *testing.T) {
	installTestSite(t)
	ms := newMockMihomoServer()
	defer ms.srv.Close()
	a := rhcNewAgent(t, ms.srv.URL)
	mux := http.NewServeMux()
	(gatewayOpsRoutes{deps: agentGatewayDeps{a}}).register(mux)

	// Helper coverage: normalizeForwardProto, detectGatewayLANv4, validateLanTargetIP, extractPortForwards
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"tcp", "tcp", true},
		{"udp", "udp", true},
		{"tcp/udp", "tcp udp", true},
		{"icmp", "", false},
	} {
		got, err := normalizeForwardProto(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("normalizeForwardProto(%q) = (%q, %v)", tc.in, got, err)
		}
	}
	if _, _, _, err := parsePortRange("80-90-100"); err == nil {
		t.Fatal("expected parsePortRange error on triple dash")
	}

	// detectGatewayLANv4 via HOMELAB_LAN_CIDR (network address & host address)
	t.Setenv("HOMELAB_LAN_CIDR", "198.51.100.0/24")
	pfx, gw, ok := detectGatewayLANv4()
	if !ok || pfx.String() != "198.51.100.0/24" || gw.String() != "198.51.100.1" {
		t.Fatalf("detectGatewayLANv4 env network: %v %v %v", pfx, gw, ok)
	}
	t.Setenv("HOMELAB_LAN_CIDR", "203.0.113.5/24")
	pfx, gw, ok = detectGatewayLANv4()
	if !ok || pfx.String() != "203.0.113.0/24" || gw.String() != "203.0.113.5" {
		t.Fatalf("detectGatewayLANv4 env host: %v %v %v", pfx, gw, ok)
	}
	t.Setenv("HOMELAB_LAN_CIDR", "")

	// extractPortForwards edge cases
	parsedPF := extractPortForwards([]inventorySection{
		{id: "cfg01", kind: "zone", options: map[string]string{"name": "wan"}},
		{id: "cfg02", kind: "redirect", options: map[string]string{"target": "SNAT", "name": "skip"}},
		{id: "hl_pf_abcd", kind: "redirect", options: map[string]string{
			"name": "LabHTTP", "target": "DNAT", "proto": "tcpudp",
			"src_dport": "9443", "dest_ip": "192.0.2.20", "enabled": "1", "reflection": "0",
		}},
	})
	if len(parsedPF) != 1 || parsedPF[0].Proto != "tcp udp" || parsedPF[0].DestPort != "9443" || !parsedPF[0].Managed || parsedPF[0].Reflection {
		t.Fatalf("extractPortForwards mismatch: %+v", parsedPF)
	}

	// Prepare temp firewall config + mock safeops + mock inventoryUCI via toolbox().run
	fwFile := filepath.Join(t.TempDir(), "firewall")
	origFWBytes := []byte("config defaults\n\toption input 'ACCEPT'\n")
	if err := os.WriteFile(fwFile, origFWBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	origFWPath := firewallConfigPath
	firewallConfigPath = fwFile
	t.Cleanup(func() { firewallConfigPath = origFWPath })

	st := rhcSetupMockSafeOps(t, map[string]string{"firewall": fwFile})
	uciFirewallOut := strings.Join([]string{
		"firewall.hl_pf_1=redirect",
		"firewall.hl_pf_1.name='Web'",
		"firewall.hl_pf_1.target='DNAT'",
		"firewall.hl_pf_1.src='wan'",
		"firewall.hl_pf_1.dest='lan'",
		"firewall.hl_pf_1.proto='tcp'",
		"firewall.hl_pf_1.src_dport='9000'",
		"firewall.hl_pf_1.dest_ip='192.0.2.20'",
		"firewall.hl_pf_1.dest_port='9000'",
		"firewall.hl_pf_1.enabled='1'",
		"firewall.hl_pf_2=redirect",
		"firewall.hl_pf_2.name='OffBad'",
		"firewall.hl_pf_2.target='DNAT'",
		"firewall.hl_pf_2.src='wan'",
		"firewall.hl_pf_2.dest='lan'",
		"firewall.hl_pf_2.proto='tcp'",
		"firewall.hl_pf_2.src_dport='22'",
		"firewall.hl_pf_2.dest_ip='192.0.2.21'",
		"firewall.hl_pf_2.enabled='0'",
		"firewall.hl_pf_3=redirect",
		"firewall.hl_pf_3.name='OffConflict'",
		"firewall.hl_pf_3.target='DNAT'",
		"firewall.hl_pf_3.src='wan'",
		"firewall.hl_pf_3.dest='lan'",
		"firewall.hl_pf_3.proto='tcp'",
		"firewall.hl_pf_3.src_dport='9000'",
		"firewall.hl_pf_3.dest_ip='192.0.2.22'",
		"firewall.hl_pf_3.enabled='0'",
		"firewall.hl_pf_4=redirect",
		"firewall.hl_pf_4.name='OffBadPort'",
		"firewall.hl_pf_4.target='DNAT'",
		"firewall.hl_pf_4.src='wan'",
		"firewall.hl_pf_4.dest='lan'",
		"firewall.hl_pf_4.proto='tcp'",
		"firewall.hl_pf_4.src_dport='bad'",
		"firewall.hl_pf_4.dest_ip='192.0.2.23'",
		"firewall.hl_pf_4.enabled='0'",
	}, "\n") + "\n"

	var uciErr error
	a.toolbox().run = func(ctx context.Context, cmd toolCmd) ([]byte, error) {
		if uciErr != nil {
			return nil, uciErr
		}
		return []byte(uciFirewallOut), nil
	}

	const client = "192.0.2.100"

	// GET /api/v1/system/port-forwards: success & error
	recGet := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/port-forwards", "", client, "")
	if recGet.Code != http.StatusOK || !strings.Contains(recGet.Body.String(), `"hl_pf_1"`) {
		t.Fatalf("GET port-forwards: want 200, got %d (%s)", recGet.Code, recGet.Body.String())
	}
	uciErr = errors.New("uci failed")
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/port-forwards", "", client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET port-forwards err: want 503, got %d", rec.Code)
	}
	uciErr = nil

	// Helper to send confirmed POST /api/v1/system/port-forwards
	postPF := func(reqObj portForwardReq) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(reqObj)
		tok := issueOpsConfirm(t, a, "port-forward", portForwardConfirmTarget(reqObj), client)
		rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/port-forwards", string(raw), client, tok)
		if p, err := st.Pending(); err == nil && p.ID != "" {
			_ = st.Confirm(p.ID)
		}
		return rec
	}

	// POST bad JSON / invalid action / missing confirm
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/port-forwards", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf bad json: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/port-forwards", `{"action":"wipe"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf invalid action: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/port-forwards", `{"action":"delete","id":"hl_pf_1"}`, client, ""); rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("pf unconfirmed: want 428, got %d", rec.Code)
	}

	// Create validation errors
	if rec := postPF(portForwardReq{Action: "create", Name: "bad!@#", Proto: "tcp", SrcDport: "9100", DestIP: "192.0.2.30"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf bad name: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Ok", Proto: "sctp", SrcDport: "9100", DestIP: "192.0.2.30"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf bad proto: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Ok", Proto: "tcp", SrcDport: "99999", DestIP: "192.0.2.30"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf bad ext port: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Ok", Proto: "tcp", SrcDport: "22", DestIP: "192.0.2.30"}); rec.Code != http.StatusForbidden {
		t.Fatalf("pf reserved port: want 403, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Ok", Proto: "tcp", SrcDport: "9100", DestIP: "198.51.100.9"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf bad destIP: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Ok", Proto: "tcp", SrcDport: "9100", DestIP: "192.0.2.30", DestPort: "bad"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf bad destPort: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Ok", Proto: "tcp", SrcDport: "9100-9105", DestIP: "192.0.2.30", DestPort: "9200-9202"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf mismatched port range: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "create", Name: "Dup", Proto: "tcp", SrcDport: "9000", DestIP: "192.0.2.30"}); rec.Code != http.StatusConflict {
		t.Fatalf("pf conflict: want 409, got %d", rec.Code)
	}

	// Create success -> 202
	fBool := false
	if rec := postPF(portForwardReq{Action: "create", Name: "LabSvc", Proto: "tcp udp", SrcDport: "9100", DestIP: "192.0.2.30", DestPort: "9100", Enabled: &fBool, Reflection: &fBool}); rec.Code != http.StatusAccepted {
		t.Fatalf("pf create success: want 202, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Update: invalid ID, not found, valid -> 202
	if rec := postPF(portForwardReq{Action: "update", ID: "bad!id", Name: "LabSvc", Proto: "tcp", SrcDport: "9101", DestIP: "192.0.2.30"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf update bad id: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "update", ID: "hl_pf_missing", Name: "LabSvc", Proto: "tcp", SrcDport: "9101", DestIP: "192.0.2.30"}); rec.Code != http.StatusNotFound {
		t.Fatalf("pf update missing: want 404, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "update", ID: "hl_pf_1", Name: "Web2", Proto: "tcp", SrcDport: "9001", DestIP: "192.0.2.30"}); rec.Code != http.StatusAccepted {
		t.Fatalf("pf update success: want 202, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Toggle: bad id, not found, bad port, reserved port, conflict, disable success
	if rec := postPF(portForwardReq{Action: "toggle", ID: "bad!id"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf toggle bad id: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "toggle", ID: "hl_pf_missing"}); rec.Code != http.StatusNotFound {
		t.Fatalf("pf toggle missing: want 404, got %d", rec.Code)
	}
	tBool := true
	if rec := postPF(portForwardReq{Action: "toggle", ID: "hl_pf_4", Enabled: &tBool}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf toggle bad port: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "toggle", ID: "hl_pf_2", Enabled: &tBool}); rec.Code != http.StatusForbidden {
		t.Fatalf("pf toggle reserved port: want 403, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "toggle", ID: "hl_pf_3", Enabled: &tBool}); rec.Code != http.StatusConflict {
		t.Fatalf("pf toggle conflict: want 409, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "toggle", ID: "hl_pf_1"}); rec.Code != http.StatusAccepted {
		t.Fatalf("pf toggle disable: want 202, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Delete: bad id, not found, valid -> 202
	if rec := postPF(portForwardReq{Action: "delete", ID: "bad!id"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pf delete bad id: want 400, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "delete", ID: "hl_pf_missing"}); rec.Code != http.StatusNotFound {
		t.Fatalf("pf delete missing: want 404, got %d", rec.Code)
	}
	if rec := postPF(portForwardReq{Action: "delete", ID: "hl_pf_1"}); rec.Code != http.StatusAccepted {
		t.Fatalf("pf delete success: want 202, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Dirty UCI -> 409; stageUCI failure -> 500; inventoryUCI failure -> 503; missing firewall file -> 500
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return []byte("dirty\n"), nil }
	if rec := postPF(portForwardReq{Action: "delete", ID: "hl_pf_1"}); rec.Code != http.StatusConflict {
		t.Fatalf("pf dirty uci: want 409, got %d", rec.Code)
	}
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return nil, nil }
	configUCIExecRun = func(ctx context.Context, args ...string) error { return errors.New("stage fail") }
	if rec := postPF(portForwardReq{Action: "delete", ID: "hl_pf_1"}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("pf stage fail: want 500, got %d", rec.Code)
	}
	configUCIExecRun = func(ctx context.Context, args ...string) error { return nil }
	uciErr = errors.New("inv fail")
	if rec := postPF(portForwardReq{Action: "delete", ID: "hl_pf_1"}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("pf inv fail: want 503, got %d", rec.Code)
	}
	uciErr = nil
	firewallConfigPath = filepath.Join(t.TempDir(), "nonexistent")
	if rec := postPF(portForwardReq{Action: "delete", ID: "hl_pf_1"}); rec.Code != http.StatusInternalServerError {
		t.Fatalf("pf missing cfg: want 500, got %d", rec.Code)
	}
}

// =============================================================================
// 3. HOTSPOT: routes_nikki.go (actions, proxy-provider refresh, rules)
// =============================================================================

func TestHotspot_Nikki_ActionsProvidersAndRules(t *testing.T) {
	var providerMode atomic.Int32 // 0=ok+fail+file, 1=bad json, 2=all fail
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/providers/proxies":
			switch providerMode.Load() {
			case 0:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"providers": map[string]any{
						"PoolA": map[string]any{"vehicleType": "HTTP"},
						"PoolB": map[string]any{"vehicleType": "HTTP"},
						"Local": map[string]any{"vehicleType": "File"},
					},
				})
			case 1:
				_, _ = w.Write([]byte("{malformed"))
			case 2:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"providers": map[string]any{
						"PoolFail": map[string]any{"vehicleType": "HTTP"},
					},
				})
			}
		case r.Method == http.MethodPut && r.URL.Path == "/providers/proxies/PoolA":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && (r.URL.Path == "/providers/proxies/PoolB" || r.URL.Path == "/providers/proxies/PoolFail"):
			w.WriteHeader(http.StatusBadGateway)
		case r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{"proxies": map[string]any{}})
		case r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19"})
		case r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule"})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockSrv.Close()

	a := rhcNewAgent(t, mockSrv.URL)
	mux := http.NewServeMux()
	(nikkiRoutes{a}).register(mux)

	origRun, origOut, origComb := nikkiExecRun, nikkiExecOutput, nikkiExecCombined
	origReadRules := readNikkiCustomRulesWithVersion
	t.Cleanup(func() {
		nikkiExecRun = origRun
		nikkiExecOutput = origOut
		nikkiExecCombined = origComb
		readNikkiCustomRulesWithVersion = origReadRules
	})

	const client = "192.0.2.101"

	// Method not allowed on action & rules
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/nikki/action", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("nikki action GET: want 405, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/nikki/rules", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("nikki rules PUT: want 405, got %d", rec.Code)
	}

	// setNikkiUCIEnabled: uci set fails & uci commit fails
	nikkiExecRun = func(ctx context.Context, name string, args ...string) error {
		return errors.New("uci set fail")
	}
	tokStart := issueOpsConfirm(t, a, "nikki-op", "start", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"start"}`, client, tokStart); rec.Code != http.StatusInternalServerError {
		t.Fatalf("nikki uci set fail: want 500, got %d", rec.Code)
	}
	nikkiExecRun = func(ctx context.Context, name string, args ...string) error {
		if len(args) > 0 && args[0] == "commit" {
			return errors.New("uci commit fail")
		}
		return nil
	}
	tokStop := issueOpsConfirm(t, a, "nikki-op", "stop", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"stop"}`, client, tokStop); rec.Code != http.StatusInternalServerError {
		t.Fatalf("nikki uci commit fail: want 500, got %d", rec.Code)
	}

	// Restart confirmed success
	nikkiExecRun = func(ctx context.Context, name string, args ...string) error { return nil }
	nikkiExecCombined = func(ctx context.Context, name string, args ...string) ([]byte, error) { return []byte("ok"), nil }
	tokRestart := issueOpsConfirm(t, a, "nikki-op", "restart", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"restart"}`, client, tokRestart); rec.Code != http.StatusOK {
		t.Fatalf("nikki restart: want 200, got %d", rec.Code)
	}

	// update_subscription with file: profile -> hot-refresh proxy providers!
	nikkiExecOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("file:main.yaml\n"), nil
	}
	providerMode.Store(0)
	tokSub1 := issueOpsConfirm(t, a, "nikki-op", "update_subscription", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"update_subscription"}`, client, tokSub1); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "热更新 1") {
		t.Fatalf("nikki file profile refresh: want 200 updated=1, got %d (%s)", rec.Code, rec.Body.String())
	}
	// Malformed JSON from Mihomo /providers/proxies -> 502
	providerMode.Store(1)
	tokSub2 := issueOpsConfirm(t, a, "nikki-op", "update_subscription", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"update_subscription"}`, client, tokSub2); rec.Code != http.StatusBadGateway {
		t.Fatalf("nikki malformed provider json: want 502, got %d", rec.Code)
	}
	// All HTTP providers fail -> 502
	providerMode.Store(2)
	tokSub3 := issueOpsConfirm(t, a, "nikki-op", "update_subscription", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"update_subscription"}`, client, tokSub3); rec.Code != http.StatusBadGateway {
		t.Fatalf("nikki all provider fail: want 502, got %d", rec.Code)
	}
	// Mihomo unreachable -> 502
	a.life.cfg.MihomoURL = "http://127.0.0.1:1"
	tokSub4 := issueOpsConfirm(t, a, "nikki-op", "update_subscription", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"update_subscription"}`, client, tokSub4); rec.Code != http.StatusBadGateway {
		t.Fatalf("nikki mihomo unreachable: want 502, got %d", rec.Code)
	}
	a.life.cfg.MihomoURL = mockSrv.URL

	// non-file profile: update_subscription fail -> 500; restart fail -> 500
	nikkiExecOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("subscription:main\n"), nil
	}
	nikkiExecCombined = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("err"), errors.New("sub failed")
	}
	tokSub5 := issueOpsConfirm(t, a, "nikki-op", "update_subscription", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"update_subscription"}`, client, tokSub5); rec.Code != http.StatusInternalServerError {
		t.Fatalf("nikki sub fail: want 500, got %d", rec.Code)
	}
	nikkiExecCombined = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "restart" {
			return []byte("restart err"), errors.New("restart failed")
		}
		return []byte("sub ok"), nil
	}
	tokSub6 := issueOpsConfirm(t, a, "nikki-op", "update_subscription", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/action", `{"action":"update_subscription"}`, client, tokSub6); rec.Code != http.StatusInternalServerError {
		t.Fatalf("nikki sub restart fail: want 500, got %d", rec.Code)
	}

	// GET /api/v1/nikki/rules: ok & error
	readNikkiCustomRulesWithVersion = func() ([]string, string, error) {
		return []string{"DOMAIN,lab.example,DIRECT"}, "v1", nil
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/nikki/rules", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "lab.example") {
		t.Fatalf("GET nikki rules ok: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	readNikkiCustomRulesWithVersion = func() ([]string, string, error) {
		return nil, "", errors.New("read failed")
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/nikki/rules", "", client, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET nikki rules err: want 500, got %d", rec.Code)
	}

	// POST /api/v1/nikki/rules: bad json, canceled ctx, rollback marker 503, missing mixin 500
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/rules", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST nikki rules bad json: want 400, got %d", rec.Code)
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	reqC := httptest.NewRequest(http.MethodPost, "/api/v1/nikki/rules", strings.NewReader(`{"rules":[],"version":"v1"}`)).WithContext(cCtx)
	recC := httptest.NewRecorder()
	mux.ServeHTTP(recC, reqC)

	markerPath := (opsBridge{a}).nikkiPendingRollbackPath()
	_ = os.MkdirAll(filepath.Dir(markerPath), 0o755)
	if err := os.WriteFile(markerPath, []byte("pending"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/rules", `{"rules":[],"version":"v1"}`, client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST nikki rules rollback pending: want 503, got %d", rec.Code)
	}
	_ = os.Remove(markerPath)
	// Without /etc/nikki/mixin.yaml on dev host, hits safeops.Read error -> 500
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/rules", `{"rules":[],"version":"v1"}`, client, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("POST nikki rules missing mixin: want 500, got %d", rec.Code)
	}
}

// =============================================================================
// 4. HOTSPOT: collect_wireless.go (trafficd, iw assoc, radios, refreshRadios)
// =============================================================================

func TestHotspot_CollectWireless_ParsersRadiosAndFetchGuards(t *testing.T) {
	baseTmp := t.TempDir()
	keyPath := filepath.Join(baseTmp, "ap_key")
	if err := os.WriteFile(keyPath, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	site := makeSyntheticWirelessSite(keyPath)
	installWirelessTestEnv(t, site, "")

	// apSSHStateDir fallback when activeDataDir() is empty
	if dir := apSSHStateDir(); !strings.HasSuffix(dir, string(filepath.Separator)+"ssh") {
		t.Fatalf("unexpected apSSHStateDir: %q", dir)
	}
	setActiveDataDir(baseTmp)

	// classifyAPIfname: configured rules + fallback switch branches (empty radios site)
	if u, b, s := classifyAPIfname(site, "wl0"); u != "ap-main" || b != "5g" || s != "LabNet-5G" {
		t.Fatalf("classifyAPIfname wl0: %q %q %q", u, b, s)
	}
	plainSite := &config.SiteConfig{APNodes: []config.APNode{{ID: "ap-primary"}}}
	plainSite.Normalize()
	for _, tc := range []struct{ ifn, band string }{
		{"wl0", "5g"},
		{"wl1", "2.4g"},
		{"wl16", "iot"},
		{"wl17", "iot"},
		{"wl13", "iot"},
		{"eth2", "wired"},
	} {
		u, b, _ := classifyAPIfname(plainSite, tc.ifn)
		if u != "ap-primary" || b != tc.band {
			t.Fatalf("classifyAPIfname(%q) = (%q, %q)", tc.ifn, u, b)
		}
	}

	// parseTrafficdPayload: invalid JSON, malformed entry, valid entries
	if _, ok := parseTrafficdPayload(site, "{broken"); ok {
		t.Fatal("expected parseTrafficdPayload to reject broken JSON")
	}
	trafficJSON := `{
		"02:00:00:11:22:33": {
			"hostname": "Phone-A",
			"ifname": "wl0",
			"assoc": 1,
			"online_timer": 3600,
			"ip_list": [
				{"ip": "192.0.2.50", "rx_bytes": 1073741824, "tx_bytes": 536870912, "rx_rate": 125000, "tx_rate": 62500}
			]
		},
		"02:00:00:44:55:66": {
			"hostname": "Wired-Upgraded",
			"ifname": "eth1",
			"assoc": 0,
			"online_timer": 60,
			"ip_list": []
		},
		"02:00:00:99:99:99": "bad-entry"
	}`
	parsed, ok := parseTrafficdPayload(site, trafficJSON)
	if !ok || len(parsed) != 2 {
		t.Fatalf("parseTrafficdPayload: ok=%v len=%d", ok, len(parsed))
	}
	if p := parsed["02:00:00:11:22:33"]; !p.Online || p.Band != "5g" || p.TotalRxGB != 1 || p.RxMbps != 1 {
		t.Fatalf("unexpected parsed entry: %+v", p)
	}

	// mergeIWAssocList: empty noop, wl0 existing, wl1 upgraded from wired, idle new station, wl5 mesh backhaul (matched + unmatched + default SSID fallback)
	mergeIWAssocList(site, parsed, "")
	assocText := strings.Join([]string{
		"===IF:wl0===",
		"invalid header line",
		"02:00:00:11:22:33  192.0.2.50  0x1  -51 dBm  -95 dBm  44  1201M  80  0  0  0  866M",
		"02:00:00:77:88:99  192.0.2.77  0x1  -68 dBm  -94 dBm  26  433M  40  0  0  0  866M",
		"===IF:wl1===",
		"02:00:00:44:55:66  192.0.2.66  0x1  -62 dBm  -92 dBm  30  144M  20  0  0  0  72M",
		"===IF:wl5===",
		"02:00:00:00:01:55  192.0.2.11  0x1  -48 dBm  -95 dBm  47  2402M  160  0  0  0  2402M",
		"02:00:de:ad:00:01  192.0.2.99  0x1  -70 dBm  -95 dBm  25  866M  80  0  0  0  866M",
	}, "\n")
	mergeIWAssocList(site, parsed, assocText)
	if p := parsed["02:00:00:11:22:33"]; p.SignalDbm != -51 || p.SNR != 44 || p.LinkSpeedMbps != 1201 {
		t.Fatalf("merged existing wl0: %+v", p)
	}
	if p := parsed["02:00:00:44:55:66"]; p.Band != "2.4g" || p.Ifname != "wl1" || !p.Online {
		t.Fatalf("upgraded wired client: %+v", p)
	}
	if p := parsed["02:00:00:77:88:99"]; !p.Online || p.LinkSpeedMbps != 866 || p.Band != "5g" {
		t.Fatalf("idle wl0 station: %+v", p)
	}
	if p := parsed["02:00:00:00:01:01"]; !p.Online || p.SSID != "Lab-Mesh-Backhaul" || p.LinkSpeedMbps != 2402 {
		t.Fatalf("mesh backhaul AP: %+v", p)
	}
	// Mesh backhaul default SSID branch (when UplinkSSID is empty)
	siteNoMeshSSID := makeSyntheticWirelessSite(keyPath)
	siteNoMeshSSID.APNodes[1].UplinkSSID = ""
	siteNoMeshSSID.Normalize()
	resMeshDef := make(map[string]apClientInfo)
	mergeIWAssocList(siteNoMeshSSID, resMeshDef, "===IF:wl5===\n02:00:00:00:01:55  192.0.2.11  0x1  -50 dBm  -95 dBm  45  1201M  80  0  0  0  1201M\n")
	if resMeshDef["02:00:00:00:01:01"].SSID != "5G Mesh 回程" {
		t.Fatalf("expected default mesh SSID, got %+v", resMeshDef["02:00:00:00:01:01"])
	}

	// wifiChannelToFreqMHz
	for _, tc := range []struct{ ch, freq int }{
		{1, 2412}, {13, 2472}, {14, 2484}, {36, 5180}, {0, 0}, {20, 0},
	} {
		if got := wifiChannelToFreqMHz(tc.ch); got != tc.freq {
			t.Fatalf("wifiChannelToFreqMHz(%d) = %d, want %d", tc.ch, got, tc.freq)
		}
	}

	// parseXiaomiRadioSections + applyRadioInfoLine + finalizeRadioTelemetry
	radioRaw := strings.Join([]string{
		"===IF:wl0===",
		`wl0       ESSID: "LabNet-5G"`,
		`          Mode: Master  Channel: 36 (5.180 GHz)`,
		`          Tx-Power: 23 dBm  Link Quality: 70/70`,
		`          Signal: -52 dBm  Noise: -95 dBm`,
		`          Bit Rate: 2402.0 MBit/s`,
		`width: 160 MHz`,
		"===STAS:wl0===",
		"5",
		"===IF:wl1===",
		`wl1       ESSID: "LabNet-2.4G"`,
		`          Mode: Master  Channel: 6 (2.437 GHz)`,
		`          Tx-Power: 20 dBm`,
		`          Noise: -92 dBm`,
		`          Bit Rate: 286.8 MBit/s`,
		`width: 20 MHz`,
		"===STAS:wl1===",
		"3",
		"===IF:wl17===",
		"===STAS:wl17===",
		"0",
		"===SCAN:24===",
		"02:00:00:00:00:02(on wl1) 2437 -40.00",
		"02:00:de:ad:00:01 2437 -68.00",
		"02:00:de:ad:00:02 2437 0.00",
		"02:00:de:ad:00:03 2412 -60.00",
		"===SCAN:5===",
		"02:00:de:ad:00:04 5180 -82.00",
	}, "\n")
	order, byIf, scan24, scan5 := parseXiaomiRadioSections(radioRaw)
	radios := finalizeRadioTelemetry(order, byIf, scan24, scan5)
	if len(radios) != 2 {
		t.Fatalf("expected 2 populated radios (wl17 skipped), got %d: %+v", len(radios), radios)
	}
	if radios[0].Iface != "wl0" || radios[0].WidthMHz != 160 || radios[0].ClientsCount != 5 || radios[0].CoChannelExternal != 1 || radios[0].StrongNeighbors != 0 || radios[0].StrongestDbm != -82 {
		t.Fatalf("unexpected wl0 radio: %+v", radios[0])
	}
	if radios[1].Iface != "wl1" || radios[1].CoChannelExternal != 2 || radios[1].StrongNeighbors != 1 || radios[1].StrongestDbm != -68 {
		t.Fatalf("unexpected wl1 radio: %+v", radios[1])
	}
	// finalizeRadioTelemetry with zero external neighbors sets StrongestDbm = 0
	noExt := finalizeRadioTelemetry(order, byIf, nil, nil)
	if noExt[0].StrongestDbm != 0 {
		t.Fatalf("expected StrongestDbm=0 when no co-channel external APs, got %d", noExt[0].StrongestDbm)
	}

	// refreshRadios cache hit & canceled-ctx fetch guards (instant, zero network!)
	a := rhcNewAgent(t, "")
	a.wireless.cachedRadios = radios
	a.wireless.radiosChecked = time.Now()
	a.wireless.radiosUpdatedAt = "12:00:00"
	gotRadios, ts := a.refreshRadios(false)
	if len(gotRadios) != 2 || ts != "12:00:00" {
		t.Fatalf("refreshRadios cache hit failed: %+v %q", gotRadios, ts)
	}

	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, ok := fetchXiaomiAPTrafficd(canceledCtx); ok {
		t.Fatal("expected canceled fetchXiaomiAPTrafficd to fail immediately")
	}
	if _, ok := fetchXiaomiAPSingleIfaceSample(canceledCtx, "wl0", "02:00:00:11:22:33"); ok {
		t.Fatal("expected canceled fetchXiaomiAPSingleIfaceSample to fail immediately")
	}
	if _, ok := fetchXiaomiAPRadios(canceledCtx); ok {
		t.Fatal("expected canceled fetchXiaomiAPRadios to fail immediately")
	}
}

// =============================================================================
// 5. routes_streams.go & routes_speed.go (mock Mihomo + in-memory RoundTripper)
// =============================================================================

func TestHotspot_StreamsAndSpeedRoutes(t *testing.T) {
	installTestSite(t)
	var delayCalls atomic.Int32
	var speedGroupNow atomic.Value
	speedGroupNow.Store("Node-A")
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"Speedtest": map[string]any{"type": "Selector", "now": speedGroupNow.Load().(string), "all": []string{"Node-A", "Leaf-B"}},
					"Group-X":   map[string]any{"type": "Selector", "now": "Leaf-B", "all": []string{"Leaf-B"}},
					"Node-A":    map[string]any{"type": "Shadowsocks", "now": ""},
					"Leaf-B":    map[string]any{"type": "Shadowsocks", "now": ""},
					"Outside":   map[string]any{"type": "Shadowsocks", "now": ""},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/Speedtest":
			_ = json.NewEncoder(w).Encode(map[string]any{"now": speedGroupNow.Load().(string)})
		case r.Method == http.MethodPut && r.URL.Path == "/proxies/Speedtest":
			var pl struct {
				Name string `json:"name"`
			}
			if json.NewDecoder(r.Body).Decode(&pl) == nil && pl.Name != "" {
				speedGroupNow.Store(pl.Name)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/delay"):
			delayCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"delay": 42})
		case r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19"})
		case r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockSrv.Close()

	a := rhcNewAgent(t, mockSrv.URL)
	mux := http.NewServeMux()
	(streamsRoutes{a}).register(mux)
	(speedRoutes{a}).register(mux)

	// parseProxySpeedtestParams & orderedBenchMirrors & newProxyBenchClient
	reqP := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Node-A&streams=99&source=cloudflare", nil)
	tgt, st, src := parseProxySpeedtestParams(reqP)
	if tgt != "Node-A" || st != 8 || src != "cloudflare" {
		t.Fatalf("parseProxySpeedtestParams: %q %d %q", tgt, st, src)
	}
	reqP2 := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Node-A&streams=0&source=unknown", nil)
	_, st2, src2 := parseProxySpeedtestParams(reqP2)
	if st2 != 1 || src2 != "auto" {
		t.Fatalf("parseProxySpeedtestParams clamp: %d %q", st2, src2)
	}
	if m := orderedBenchMirrors("cloudflare"); len(m) != 3 || m[0].Name != "cloudflare" || !strings.Contains(m[0].URL, "bytes=250000000") {
		t.Fatalf("orderedBenchMirrors cloudflare: %+v", m)
	}
	if m := orderedBenchMirrors("cachefly"); len(m) != 3 || m[0].Name != "cachefly" || !strings.Contains(m[0].URL, "200mb.test") {
		t.Fatalf("orderedBenchMirrors cachefly: %+v", m)
	}
	if proxyDownWarmup != 1800*time.Millisecond || proxyDownDuration != 9500*time.Millisecond {
		t.Fatalf("unexpected proxy download window: warmup=%v duration=%v", proxyDownWarmup, proxyDownDuration)
	}
	if proxyUpWarmup != 2000*time.Millisecond || proxyUpDuration != 7000*time.Millisecond {
		t.Fatalf("unexpected proxy upload window: warmup=%v duration=%v", proxyUpWarmup, proxyUpDuration)
	}
	if m := orderedBenchMirrors("auto"); len(m) != 3 || m[0].Name != "vultr" {
		t.Fatalf("orderedBenchMirrors auto: %+v", m)
	}
	pu, _ := url.Parse("http://127.0.0.1:7890")
	tr, cl := gw.NewProxyBenchClient(pu, &gw.TrafficMeter{})
	tr.CloseIdleConnections()
	if cl == nil {
		t.Fatal("expected non-nil proxy bench client")
	}

	// resolveProxySpeedTarget, measureProxyLatency, switchSpeedtestGroup
	sh := streamsRoutes{a}
	leaf, speedTgt, prev := sh.resolveProxySpeedTarget("Group-X", "Speedtest")
	if leaf != "Leaf-B" || speedTgt != "Leaf-B" || prev != "Node-A" {
		t.Fatalf("resolveProxySpeedTarget Group-X: %q %q %q", leaf, speedTgt, prev)
	}
	leaf2, speedTgt2, _ := sh.resolveProxySpeedTarget("Node-A", "Speedtest")
	if leaf2 != "Node-A" || speedTgt2 != "Node-A" {
		t.Fatalf("resolveProxySpeedTarget Node-A: %q %q", leaf2, speedTgt2)
	}
	_, speedTgt3, _ := sh.resolveProxySpeedTarget("Outside", "Speedtest")
	if speedTgt3 != "" {
		t.Fatalf("expected Outside not in speed group, got %q", speedTgt3)
	}
	lat, aborted := sh.measureProxyLatency(context.Background(), "Leaf-B")
	if aborted || lat != 42 {
		t.Fatalf("measureProxyLatency: %d %v", lat, aborted)
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, ab := sh.measureProxyLatency(cCtx, "Leaf-B"); !ab {
		t.Fatal("expected measureProxyLatency canceled=true")
	}
	restore, switched := sh.switchSpeedtestGroup("Speedtest", "Leaf-B", "Node-A")
	if !switched || restore == nil {
		t.Fatal("expected switchSpeedtestGroup to succeed")
	}
	restore()

	// In-memory fake HTTP client for probeProxyBenchMeta, runProxyDownloadBench, runProxyUploadBench
	var dlHits, ulHits atomic.Int32
	fakeBenchClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.URL.Path == "/meta":
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"clientIp":"203.0.113.9","colo":"SJC","asOrganization":"LabNet"}`)),
					Header:     make(http.Header),
				}, nil
			case r.Method == http.MethodPost:
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				if ulHits.Add(1) > 1 {
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				}
				time.Sleep(240 * time.Millisecond)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
			default:
				if dlHits.Add(1) > 1 {
					return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				}
				time.Sleep(240 * time.Millisecond)
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("x"), 256*1024))),
					Header:     make(http.Header),
				}, nil
			}
		}),
	}
	meta := probeProxyBenchMeta(context.Background(), fakeBenchClient)
	if meta.ExitIP != "203.0.113.9" || meta.ExitColo != "SJC" || meta.ExitOrg != "LabNet" {
		t.Fatalf("probeProxyBenchMeta: %+v", meta)
	}
	var sseEvents []string
	onProxyEvent := func(ev gw.ProxyEvent) {
		sseEvents = append(sseEvents, ev.Phase)
	}
	downRes := gw.RunProxyDownloadBench(context.Background(), fakeBenchClient, 1, "auto", onProxyEvent)
	if !downRes.ThroughputOK || downRes.BytesRead != 256*1024 || downRes.Aborted {
		t.Fatalf("RunProxyDownloadBench: %+v", downRes)
	}
	upRes := gw.RunProxyUploadBench(context.Background(), fakeBenchClient, 1, onProxyEvent)
	if !upRes.UpOK || upRes.Aborted {
		t.Fatalf("RunProxyUploadBench: %+v", upRes)
	}
	if !sh.saveProxySpeedHistory("Group-X", "Leaf-B", 1, 42, downRes, upRes) {
		t.Fatal("expected saveProxySpeedHistory true")
	}
	if sh.saveProxySpeedHistory("Group-X", "Leaf-B", 1, 42, proxyDownResult{}, proxyUpResult{}) {
		t.Fatal("expected saveProxySpeedHistory false when throughputOk=false")
	}

	// Stream handlers error & SSE branches
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/speedtest/stream", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("speedtest stream POST: want 405, got %d", rec.Code)
	}
	nfw := &rhcNoFlushWriter{}
	mux.ServeHTTP(nfw, httptest.NewRequest(http.MethodGet, "/api/v1/speedtest/stream", nil))
	if nfw.code != http.StatusInternalServerError {
		t.Fatalf("speedtest stream no-flusher: want 500, got %d", nfw.code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest/stream", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("proxy-speedtest stream POST: want 405, got %d", rec.Code)
	}
	nfw2 := &rhcNoFlushWriter{}
	mux.ServeHTTP(nfw2, httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Outside", nil))
	if nfw2.code != http.StatusInternalServerError {
		t.Fatalf("proxy-speedtest stream no-flusher: want 500, got %d", nfw2.code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest/stream", "", "192.0.2.5", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("proxy-speedtest stream missing node: want 400, got %d", rec.Code)
	}
	// Stream for node outside speedGroup -> ping + ping_done + done
	recSSE := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Outside", "", "192.0.2.5", "")
	if recSSE.Code != http.StatusOK || !strings.Contains(recSSE.Body.String(), `"phase":"done"`) {
		t.Fatalf("proxy-speedtest stream outside: %d %s", recSSE.Code, recSSE.Body.String())
	}
	// Stream for node inside speedGroup with readNikkiMixedProxyURL error -> error SSE
	origMixed := readNikkiMixedProxyURL
	readNikkiMixedProxyURL = func() (*url.URL, error) { return nil, errors.New("no mixed port") }
	t.Cleanup(func() { readNikkiMixedProxyURL = origMixed })
	recSSEErr := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Group-X", "", "192.0.2.5", "")
	if recSSEErr.Code != http.StatusOK || !strings.Contains(recSSEErr.Body.String(), `"phase":"error"`) {
		t.Fatalf("proxy-speedtest stream mixed err: %d %s", recSSEErr.Code, recSSEErr.Body.String())
	}
	if got := speedGroupNow.Load().(string); got != "Node-A" {
		t.Fatalf("expected Speedtest group restored to Node-A after mixed err, got %q", got)
	}

	// Stream & POST wired through RunProxy worker hook: success, busy, and cancel restore group.
	origRunProxy := runProxySpeed
	t.Cleanup(func() { runProxySpeed = origRunProxy })
	readNikkiMixedProxyURL = func() (*url.URL, error) { return url.Parse("http://127.0.0.1:7890") }

	runProxySpeed = func(ctx context.Context, deps gw.RunProxyDeps, cfg gw.ProxyWorkerConfig, cb func(gw.ProxyEvent)) (gw.ProxyRunResult, error) {
		if cb != nil {
			cb(gw.ProxyEvent{Phase: "meta", Meta: &gw.ProxyBenchMeta{ExitIP: "203.0.113.9", ExitColo: "LAX", ExitOrg: "LabNet"}})
			cb(gw.ProxyEvent{Phase: "down", Ms: 250, Mbps: 1080.5, AvgMbps: 1080.5, Streams: cfg.Streams})
			cb(gw.ProxyEvent{Phase: "up", Ms: 250, Mbps: 42.3})
		}
		return gw.ProxyRunResult{
			Meta: gw.ProxyBenchMeta{ExitIP: "203.0.113.9", ExitColo: "LAX", ExitOrg: "LabNet"},
			Down: gw.ProxyDownResult{DownMbps: 1080.5, PeakDownMbps: 1120.0, BytesRead: 512000, UsedSource: "cloudflare", ThroughputOK: true},
			Up:   gw.ProxyUpResult{UpMbps: 42.3, UpOK: true},
		}, nil
	}
	recSSEOk := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Group-X&streams=6&source=cloudflare", "", "192.0.2.5", "")
	if recSSEOk.Code != http.StatusOK || !strings.Contains(recSSEOk.Body.String(), `"colo":"LAX"`) || !strings.Contains(recSSEOk.Body.String(), `"downMbps":1080.5`) {
		t.Fatalf("proxy-speedtest stream ok: %d %s", recSSEOk.Code, recSSEOk.Body.String())
	}
	if got := speedGroupNow.Load().(string); got != "Node-A" {
		t.Fatalf("expected Speedtest group restored to Node-A after stream ok, got %q", got)
	}

	// Busy slot -> error SSE and restored group
	runProxySpeed = func(ctx context.Context, deps gw.RunProxyDeps, cfg gw.ProxyWorkerConfig, cb func(gw.ProxyEvent)) (gw.ProxyRunResult, error) {
		return gw.ProxyRunResult{}, gw.ErrProxySpeedBusy
	}
	recSSEBusy := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Group-X", "", "192.0.2.5", "")
	if recSSEBusy.Code != http.StatusOK || !strings.Contains(recSSEBusy.Body.String(), "正在进行中") {
		t.Fatalf("proxy-speedtest stream busy: %d %s", recSSEBusy.Code, recSSEBusy.Body.String())
	}
	if got := speedGroupNow.Load().(string); got != "Node-A" {
		t.Fatalf("expected Speedtest group restored after busy, got %q", got)
	}

	// Canceled request -> aborted without done, group restored
	reqCtx, reqCancel := context.WithCancel(context.Background())
	runProxySpeed = func(ctx context.Context, deps gw.RunProxyDeps, cfg gw.ProxyWorkerConfig, cb func(gw.ProxyEvent)) (gw.ProxyRunResult, error) {
		reqCancel()
		return gw.ProxyRunResult{Down: gw.ProxyDownResult{Aborted: true}}, context.Canceled
	}
	cancelReq := httptest.NewRequest(http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Group-X", nil).WithContext(reqCtx)
	cancelReq.RemoteAddr = "192.0.2.5:12345"
	cancelRec := httptest.NewRecorder()
	mux.ServeHTTP(cancelRec, cancelReq)
	if strings.Contains(cancelRec.Body.String(), `"phase":"done"`) {
		t.Fatalf("canceled stream must not emit done: %s", cancelRec.Body.String())
	}
	if got := speedGroupNow.Load().(string); got != "Node-A" {
		t.Fatalf("expected Speedtest group restored after cancel, got %q", got)
	}

	// Restore mixed error for the POST mixed-err assertion below
	readNikkiMixedProxyURL = func() (*url.URL, error) { return nil, errors.New("no mixed port") }

	// --- routes_speed.go ---
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/lan-speed/ping", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("lan-speed ping POST: want 405, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/lan-speed/ping", "", "192.0.2.5", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("lan-speed ping GET: want 204, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/lan-speed/down", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("lan-speed down POST: want 405, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/lan-speed/down?bytes=2048", "", "192.0.2.5", ""); rec.Code != http.StatusOK || rec.Body.Len() != 2048 {
		t.Fatalf("lan-speed down 2048: code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/lan-speed/up", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("lan-speed up GET: want 405, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/lan-speed/up", strings.Repeat("a", 4096), "192.0.2.5", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"bytes":4096`) {
		t.Fatalf("lan-speed up: %d %s", rec.Code, rec.Body.String())
	}
	// Busy semaphore 429
	a.ops.lanSpeedSem <- struct{}{}
	a.ops.lanSpeedSem <- struct{}{}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/lan-speed/down?bytes=10", "", "192.0.2.5", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("lan-speed down busy: want 429, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/lan-speed/up", "x", "192.0.2.5", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("lan-speed up busy: want 429, got %d", rec.Code)
	}
	<-a.ops.lanSpeedSem
	<-a.ops.lanSpeedSem

	// WAN speedtest GET & 405
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/speedtest", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("wan speedtest PUT: want 405, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/speedtest", "", "192.0.2.5", ""); rec.Code != http.StatusOK {
		t.Fatalf("wan speedtest GET: want 200, got %d", rec.Code)
	}

	// Proxy speedtest POST (405, bad json, empty node, outside speedGroup, inside speedGroup mixed err)
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest", "", "192.0.2.5", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("proxy-speedtest GET: want 405, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest", "{bad", "192.0.2.5", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("proxy-speedtest bad json: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest", `{"node":""}`, "192.0.2.5", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("proxy-speedtest empty node: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest", `{"node":"Outside"}`, "192.0.2.5", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latencyMs":42`) {
		t.Fatalf("proxy-speedtest Outside: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest", `{"node":"Node-A"}`, "192.0.2.5", ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("proxy-speedtest Node-A mixed err: want 502, got %d (%s)", rec.Code, rec.Body.String())
	}
	// POST success & busy via shared RunProxy worker
	readNikkiMixedProxyURL = func() (*url.URL, error) { return url.Parse("http://127.0.0.1:7890") }
	runProxySpeed = func(ctx context.Context, deps gw.RunProxyDeps, cfg gw.ProxyWorkerConfig, cb func(gw.ProxyEvent)) (gw.ProxyRunResult, error) {
		if !cfg.SkipUpload || !cfg.SkipMeta {
			t.Fatalf("POST proxy-speedtest should skip meta/upload: %+v", cfg)
		}
		return gw.ProxyRunResult{
			Down: gw.ProxyDownResult{DownMbps: 1120.4, BytesRead: 204800, UsedSource: "cachefly", ThroughputOK: true},
		}, nil
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest", `{"node":"Group-X"}`, "192.0.2.5", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"downMbps":1120.4`) {
		t.Fatalf("proxy-speedtest POST ok: %d %s", rec.Code, rec.Body.String())
	}
	if got := speedGroupNow.Load().(string); got != "Node-A" {
		t.Fatalf("expected Speedtest group restored after POST ok, got %q", got)
	}
	runProxySpeed = func(ctx context.Context, deps gw.RunProxyDeps, cfg gw.ProxyWorkerConfig, cb func(gw.ProxyEvent)) (gw.ProxyRunResult, error) {
		return gw.ProxyRunResult{}, gw.ErrProxySpeedBusy
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/proxy-speedtest", `{"node":"Node-A"}`, "192.0.2.5", ""); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"busy"`) {
		t.Fatalf("proxy-speedtest POST busy: want 503 busy, got %d %s", rec.Code, rec.Body.String())
	}

	// Stream with upload missing (upOk=false) must emit null upMbps instead of 0
	runProxySpeed = func(ctx context.Context, deps gw.RunProxyDeps, cfg gw.ProxyWorkerConfig, cb func(gw.ProxyEvent)) (gw.ProxyRunResult, error) {
		return gw.ProxyRunResult{
			Down: gw.ProxyDownResult{DownMbps: 950.0, BytesRead: 256000, UsedSource: "cloudflare", ThroughputOK: true},
			Up:   gw.ProxyUpResult{UpMbps: 0, UpOK: false},
		}, nil
	}
	recNoUp := doOpsJSONReq(mux, http.MethodGet, "/api/v1/proxy-speedtest/stream?node=Group-X", "", "192.0.2.5", "")
	if recNoUp.Code != http.StatusOK || !strings.Contains(recNoUp.Body.String(), `"upMbps":null`) {
		t.Fatalf("missing upload must emit upMbps:null, got: %d %s", recNoUp.Code, recNoUp.Body.String())
	}

	// Verify restore still succeeds even after agent lifecycle context is canceled (shutdown path)
	restoreAfterShutdown, okSw := sh.switchSpeedtestGroup("Speedtest", "Leaf-B", "Node-A")
	if !okSw {
		t.Fatal("expected switchSpeedtestGroup to succeed before shutdown test")
	}
	a.life.cancel()
	restoreAfterShutdown()
	if got := speedGroupNow.Load().(string); got != "Node-A" {
		t.Fatalf("expected Speedtest group restored after life.ctx cancel, got %q", got)
	}

	// Verify SystemTelemetry populates LanIP from site.GatewayIP and rejects invalid IP
	sys := a.readSystem(-1)
	if sys.LanIP != "192.0.2.1" {
		t.Fatalf("readSystem LanIP = %q, want 192.0.2.1", sys.LanIP)
	}
	if bad := readLanIPv4(&config.SiteConfig{GatewayIP: "not-an-ip"}); bad == "not-an-ip" {
		t.Fatalf("readLanIPv4 must not return invalid gatewayIp, got %q", bad)
	}
}

// =============================================================================
// 6. routes_gateway_storage.go & routes_gateway_diag.go
// =============================================================================

func TestHotspot_GatewayStorageAndDiag(t *testing.T) {
	installTestSite(t)
	a := rhcNewAgent(t, "")
	mux := http.NewServeMux()
	(gatewayOpsRoutes{deps: agentGatewayDeps{a}}).register(mux)

	binDir := t.TempDir()
	rhcWriteStubBin(t, binDir, "pidof", `echo 1234`)
	rhcWriteStubBin(t, binDir, "uci", `
if [ "$1" = "changes" ]; then exit 0; fi
exit 0
`)
	rhcPrependPATH(t, binDir)

	origUCIOut := configUCIExecOutput
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return nil, nil }
	t.Cleanup(func() { configUCIExecOutput = origUCIOut })

	var invResp map[string]string
	var invErr error
	a.toolbox().run = func(ctx context.Context, cmd toolCmd) ([]byte, error) {
		if invErr != nil {
			return nil, invErr
		}
		if len(cmd.Args) >= 3 {
			return []byte(invResp[cmd.Args[2]]), nil
		}
		return nil, nil
	}
	invResp = map[string]string{
		"hd-idle": "hd-idle.cfg01=hd-idle\nhd-idle.cfg01.disk='sda'\nhd-idle.cfg01.enabled='1'\nhd-idle.cfg01.idle_time_unit='seconds'\nhd-idle.cfg01.idle_time_interval='120'\n",
		"samba4":  "samba4.hl_smb_1=sambashare\nsamba4.hl_smb_1.name='Media'\nsamba4.hl_smb_1.path='/mnt/sata2-2/media'\nsamba4.hl_smb_1.users='alice'\nsamba4.hl_smb_1.read_only='yes'\nsamba4.hl_smb_1.guest_ok='no'\nsamba4.hl_smb_1.browseable='no'\n",
	}

	const client = "192.0.2.102"

	// HD-Idle GET (ok + error)
	recHD := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/hd-idle", "", client, "")
	if recHD.Code != http.StatusOK || !strings.Contains(recHD.Body.String(), `"idleMinutes":2`) || !strings.Contains(recHD.Body.String(), `"running":true`) {
		t.Fatalf("GET hd-idle: %d %s", recHD.Code, recHD.Body.String())
	}
	invErr = errors.New("uci fail")
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/hd-idle", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) {
		t.Fatalf("GET hd-idle err: %d %s", rec.Code, rec.Body.String())
	}
	invErr = nil

	// HD-Idle POST validation + !installedRouter + installedRouter path
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/hd-idle", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST hd-idle bad json: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/hd-idle", `{"enabled":true,"idleMinutes":0}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST hd-idle out of range: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/hd-idle", `{"enabled":true,"idleMinutes":15}`, client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST hd-idle non-router: want 503, got %d", rec.Code)
	}
	origRouter := installedRouter
	installedRouter = true
	t.Cleanup(func() { installedRouter = origRouter })

	// Dirty uci -> 409
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return []byte("dirty\n"), nil }
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/hd-idle", `{"enabled":true,"idleMinutes":15}`, client, ""); rec.Code != http.StatusConflict {
		t.Fatalf("POST hd-idle dirty: want 409, got %d", rec.Code)
	}
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return nil, nil }
	// Hits uci set/commit then applyHDIdleService (which fails on /etc/init.d/hd-idle on dev host -> 500)
	_ = doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/hd-idle", `{"enabled":true,"idleMinutes":15}`, client, "")
	_ = doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/hd-idle", `{"enabled":false,"idleMinutes":15}`, client, "")

	// Samba GET & unit helpers (buildSambaUpsertCmds / buildSambaDeleteCmds / extractSambaShares)
	recSmb := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/samba-shares", "", client, "")
	if recSmb.Code != http.StatusOK || !strings.Contains(recSmb.Body.String(), `"Media"`) {
		t.Fatalf("GET samba-shares: %d %s", recSmb.Code, recSmb.Body.String())
	}
	invErr = errors.New("fail")
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/samba-shares", "", client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET samba-shares err: want 503, got %d", rec.Code)
	}
	invErr = nil

	existingShares := []sambaShareItem{{ID: "hl_smb_1", Name: "Media", Path: "/mnt/data/media"}}
	fBool := false
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "create", Name: "bad name!"}, existingShares); sc != http.StatusBadRequest {
		t.Fatalf("samba bad name: %d", sc)
	}
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "create", Name: "Share1", Path: "/etc"}, existingShares); sc != http.StatusBadRequest {
		t.Fatalf("samba bad path: %d", sc)
	}
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "create", Name: "Share1", Path: "/mnt/data/s1", Users: "BAD!"}, existingShares); sc != http.StatusBadRequest {
		t.Fatalf("samba bad user: %d", sc)
	}
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "create", Name: "Share1", Path: "/mnt/data/s1"}, existingShares); sc != http.StatusBadRequest {
		t.Fatalf("samba non-guest empty users: %d", sc)
	}
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "create", Name: "Media", Path: "/mnt/data/s1", GuestOk: true}, existingShares); sc != http.StatusConflict {
		t.Fatalf("samba dup name: %d", sc)
	}
	if cmds, sc, msg := buildSambaUpsertCmds(sambaShareReq{Action: "create", Name: "Share1", Path: "/mnt/data/s1", Users: "bob", ReadOnly: true, Browseable: &fBool}, existingShares); sc != http.StatusOK || msg != "" || len(cmds) < 8 {
		t.Fatalf("samba create ok: %d %q %v", sc, msg, cmds)
	}
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "update", ID: "bad!id", Name: "Share1", Path: "/mnt/data/s1", GuestOk: true}, existingShares); sc != http.StatusBadRequest {
		t.Fatalf("samba update bad id: %d", sc)
	}
	if _, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "update", ID: "hl_smb_missing", Name: "Share1", Path: "/mnt/data/s1", GuestOk: true}, existingShares); sc != http.StatusNotFound {
		t.Fatalf("samba update missing: %d", sc)
	}
	if cmds, sc, _ := buildSambaUpsertCmds(sambaShareReq{Action: "update", ID: "hl_smb_1", Name: "Media2", Path: "/mnt/data/s1", GuestOk: true}, existingShares); sc != http.StatusOK || len(cmds) < 7 {
		t.Fatalf("samba update ok: %d %v", sc, cmds)
	}
	if _, sc, _ := buildSambaDeleteCmds(sambaShareReq{Action: "delete", ID: "bad!"}, existingShares); sc != http.StatusBadRequest {
		t.Fatalf("samba delete bad id: %d", sc)
	}
	if _, sc, _ := buildSambaDeleteCmds(sambaShareReq{Action: "delete", ID: "hl_smb_missing"}, existingShares); sc != http.StatusNotFound {
		t.Fatalf("samba delete missing: %d", sc)
	}
	if cmds, sc, _ := buildSambaDeleteCmds(sambaShareReq{Action: "delete", ID: "hl_smb_1"}, existingShares); sc != http.StatusOK || len(cmds) != 1 {
		t.Fatalf("samba delete ok: %d %v", sc, cmds)
	}

	// Samba POST route
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/samba-shares", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST samba bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/samba-shares", `{"action":"delete","id":"hl_smb_1"}`, client, ""); rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("POST samba unconfirmed: %d", rec.Code)
	}
	tokSmb := issueOpsConfirm(t, a, "samba.write", "delete:hl_smb_1", client)
	_ = doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/samba-shares", `{"action":"delete","id":"hl_smb_1"}`, client, tokSmb)
	tokSmbBadAct := issueOpsConfirm(t, a, "samba.write", "noop:hl_smb_1", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/samba-shares", `{"action":"noop","id":"hl_smb_1"}`, client, tokSmbBadAct); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST samba invalid action: want 400, got %d", rec.Code)
	}
	installedRouter = false
	tokSmbNonRouter := issueOpsConfirm(t, a, "samba.write", "create:ShareX", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/samba-shares", `{"action":"create","name":"ShareX"}`, client, tokSmbNonRouter); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST samba non-router: want 503, got %d", rec.Code)
	}

	// --- routes_gateway_diag.go (CPUFreq + OTA) ---
	cpuDir := t.TempDir()
	for _, cpu := range []string{"cpu0", "cpu1"} {
		p := filepath.Join(cpuDir, cpu, "cpufreq")
		_ = os.MkdirAll(p, 0o755)
		_ = os.WriteFile(filepath.Join(p, "scaling_governor"), []byte("powersave\n"), 0o644)
		_ = os.WriteFile(filepath.Join(p, "scaling_available_governors"), []byte("performance powersave\n"), 0o644)
		_ = os.WriteFile(filepath.Join(p, "scaling_cur_freq"), []byte("1200000\n"), 0o644)
		_ = os.WriteFile(filepath.Join(p, "cpuinfo_min_freq"), []byte("800000\n"), 0o644)
		_ = os.WriteFile(filepath.Join(p, "cpuinfo_max_freq"), []byte("3400000\n"), 0o644)
	}
	origCPU := sysfsCPUBase
	sysfsCPUBase = cpuDir
	t.Cleanup(func() { sysfsCPUBase = origCPU })

	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/cpufreq", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"powersave"`) {
		t.Fatalf("GET cpufreq: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/cpufreq", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST cpufreq bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/cpufreq", `{"governor":"turbo"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST cpufreq unsupported: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/cpufreq", `{"governor":"performance"}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":false`) {
		t.Fatalf("POST cpufreq non-router: %d %s", rec.Code, rec.Body.String())
	}
	// installedRouter=true persistCPUFreqUCI clean + dirty
	installedRouter = true
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/cpufreq", `{"governor":"powersave"}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":true`) {
		t.Fatalf("POST cpufreq router persist: %d %s", rec.Code, rec.Body.String())
	}
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return []byte("dirty\n"), nil }
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/cpufreq", `{"governor":"performance"}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"persisted":false`) {
		t.Fatalf("POST cpufreq dirty uci: %d %s", rec.Code, rec.Body.String())
	}
	configUCIExecOutput = func(ctx context.Context, args ...string) ([]byte, error) { return nil, nil }
	sysfsCPUBase = filepath.Join(t.TempDir(), "none")
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/cpufreq", `{"governor":"powersave"}`, client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST cpufreq unavailable: %d", rec.Code)
	}
	installedRouter = false

	// OpenWrt release & OTA GET/POST
	relFile := filepath.Join(t.TempDir(), "openwrt_release")
	_ = os.WriteFile(relFile, []byte("DISTRIB_RELEASE='24.10'\nDISTRIB_REVISION='r12345'\n"), 0o644)
	origRel, origOTA := openwrtRelPath, otaBinaryPath
	openwrtRelPath = relFile
	t.Cleanup(func() {
		openwrtRelPath = origRel
		otaBinaryPath = origOTA
	})
	if v := parseOpenWrtRelease([]byte("DISTRIB_RELEASE='24.10'\n")); v != "24.10" {
		t.Fatalf("parseOpenWrtRelease release only: %q", v)
	}
	if v := parseOpenWrtRelease([]byte("NO_MATCH\n")); v != "" {
		t.Fatalf("parseOpenWrtRelease empty: %q", v)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/ota", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"idle"`) {
		t.Fatalf("GET ota idle: %d %s", rec.Code, rec.Body.String())
	}
	otaScript := rhcWriteStubBin(t, binDir, "ota_stub", `echo '<h3>v25.01</h3> <a href="https://dl.example/fw.img">dl</a>'; exit 0`)
	otaBinaryPath = otaScript
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/ota", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"update_available"`) {
		t.Fatalf("POST ota update_available: %d %s", rec.Code, rec.Body.String())
	}
	// Cached GET returns cached result
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/ota", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"v25.01"`) {
		t.Fatalf("GET ota cached: %d %s", rec.Code, rec.Body.String())
	}
	// Exit 1 -> up_to_date; missing binary -> error; busy -> 429
	otaBinaryPath = rhcWriteStubBin(t, binDir, "ota_uptodate", `echo 'up to date'; exit 1`)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/ota", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"up_to_date"`) {
		t.Fatalf("POST ota up_to_date: %d %s", rec.Code, rec.Body.String())
	}
	otaBinaryPath = filepath.Join(binDir, "missing_ota")
	origVersions := openwrtVersionsURL
	openwrtVersionsURL = "http://127.0.0.1:1/"
	t.Cleanup(func() { openwrtVersionsURL = origVersions })
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/ota", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"error"`) {
		t.Fatalf("POST ota missing bin: %d %s", rec.Code, rec.Body.String())
	}
	a.sub.gatewayOps.otaRunning = true
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/ota", "", client, ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("POST ota busy: want 429, got %d", rec.Code)
	}
	a.sub.gatewayOps.otaRunning = false
}

// =============================================================================
// 7. routes_proxy.go + proxy_delay.go
// =============================================================================

func TestHotspot_ProxyRoutesAndDelays(t *testing.T) {
	var failMode, failRulesPut, failRulesGet atomic.Bool
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"proxies": map[string]any{
					"GLOBAL":  map[string]any{"type": "Selector", "now": "Grp1", "all": []string{"Grp1"}},
					"Grp1":    map[string]any{"type": "Selector", "now": "N1", "all": []string{"N1"}},
					"GrpFail": map[string]any{"type": "URLTest", "now": "N2", "all": []string{"N2"}},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/group/Grp1/delay":
			_ = json.NewEncoder(w).Encode(map[string]int{"N1": 35})
		case r.Method == http.MethodGet && r.URL.Path == "/group/GrpFail/delay":
			w.WriteHeader(http.StatusBadGateway)
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/DirectNode/delay":
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 28})
		case r.Method == http.MethodGet && r.URL.Path == "/proxies/ProvNode/delay":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/providers/proxies":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"providers": map[string]any{
					"Compat": map[string]any{"vehicleType": "Compatible"},
					"Sub1":   map[string]any{"vehicleType": "HTTP"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/providers/proxies/Sub1/ProvNode/healthcheck":
			_ = json.NewEncoder(w).Encode(map[string]int{"delay": 55})
		case r.Method == http.MethodGet && r.URL.Path == "/providers/rules":
			if failRulesGet.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"providers": map[string]any{
					"RuleA": map[string]any{"name": "RuleA", "ruleCount": 100},
					"RuleB": map[string]any{"name": "RuleB", "ruleCount": 50},
				},
			})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/providers/rules/"):
			if failRulesPut.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPatch && r.URL.Path == "/configs":
			if failMode.Load() {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/proxies/"):
			if strings.Contains(r.URL.Path, "BadGrp") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/connections"):
			if strings.HasSuffix(r.URL.Path, "/err-id") {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/version":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.19"})
		case r.URL.Path == "/configs":
			_ = json.NewEncoder(w).Encode(map[string]any{"mode": "rule"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockSrv.Close()

	a := rhcNewAgent(t, mockSrv.URL)
	mux := http.NewServeMux()
	(proxyRoutes{a}).register(mux)
	const client = "192.0.2.103"

	// measureMihomoNodeDelay direct + provider fallback
	if d := a.measureMihomoNodeDelay(context.Background(), "DirectNode"); d != 28 {
		t.Fatalf("measureMihomoNodeDelay direct: want 28, got %d", d)
	}
	if d := a.measureMihomoNodeDelay(context.Background(), "ProvNode"); d != 55 {
		t.Fatalf("measureMihomoNodeDelay provider fallback: want 55, got %d", d)
	}

	// Method not allowed checks
	for _, ep := range []string{"/api/v1/mihomo/select", "/api/v1/mihomo/mode", "/api/v1/mihomo/delay", "/api/v1/mihomo/connections/close", "/api/v1/mihomo/rules/update"} {
		if rec := doOpsJSONReq(mux, http.MethodGet, ep, "", client, ""); rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s: want 405, got %d", ep, rec.Code)
		}
	}

	// Select: bad json, upstream 502, nil autopilot success
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/select", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("select bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/select", `{"group":"BadGrp","name":"X"}`, client, ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("select upstream err: %d", rec.Code)
	}
	savedAP := a.sub.autopilot
	a.sub.autopilot = nil
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/select", `{"group":"Grp1","name":"N1"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("select nil autopilot: %d", rec.Code)
	}
	a.sub.autopilot = savedAP

	// Mode upstream 502
	failMode.Store(true)
	tokMode := issueOpsConfirm(t, a, "proxy-mode", "direct", client)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/mode", `{"mode":"direct"}`, client, tokMode); rec.Code != http.StatusBadGateway {
		t.Fatalf("mode upstream 502: %d", rec.Code)
	}
	failMode.Store(false)

	// Delay: invalid scope, single group ok, single group fail, all groups partial
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/delay", `{"group":"x","extra":"y"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("delay invalid scope: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/delay", `{"group":"Grp1"}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"N1":35`) {
		t.Fatalf("delay single group: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/delay", `{"group":"GrpFail"}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("delay fail group: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/delay", `{}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"partial":true`) {
		t.Fatalf("delay all groups: %d %s", rec.Code, rec.Body.String())
	}

	// Connections close: bad json, id ok, all ok, upstream err
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/connections/close", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("close bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/connections/close", `{"id":"conn-1"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("close by id: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/connections/close", `{"all":true}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("close all: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/connections/close", `{"id":"err-id"}`, client, ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("close upstream err: %d", rec.Code)
	}

	// Rules update: fetch err 502, all PUT fail 502, success 200
	failRulesGet.Store(true)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/rules/update", "", client, ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("rules update fetch err: %d", rec.Code)
	}
	failRulesGet.Store(false)
	failRulesPut.Store(true)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/rules/update", "", client, ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("rules update all fail: %d", rec.Code)
	}
	failRulesPut.Store(false)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/mihomo/rules/update", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"updated":2`) {
		t.Fatalf("rules update ok: %d %s", rec.Code, rec.Body.String())
	}
}

// =============================================================================
// 8. routes_status.go, routes_files.go, routes_static.go, routes_lookup.go
// =============================================================================

func TestHotspot_StatusFilesStaticAndLookup(t *testing.T) {
	installTestSite(t)
	sata, _ := testDrives(t)
	a := rhcNewAgent(t, "")
	mux := http.NewServeMux()
	(statusRoutes{a}).register(mux)
	(filesRoutes{a}).register(mux)
	(staticRoutes{a}).register(mux)
	(lookupRoutes{a}).register(mux)

	const client = "192.0.2.104"

	// --- routes_status.go ---
	// Floorplan pins: GET default, POST bad json, POST clamp & save, GET saved, PUT 405
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/floorplan/pins", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isDefault":true`) {
		t.Fatalf("GET pins default: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/floorplan/pins", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST pins bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/floorplan/pins", `{"living":{"x":10,"y":99999},"bedroom":{"x":5000,"y":4000}}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"x":150`) {
		t.Fatalf("POST pins clamp: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/floorplan/pins", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isDefault":false`) {
		t.Fatalf("GET pins saved: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/floorplan/pins", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT pins: %d", rec.Code)
	}

	// Ports history
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/ports/history", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST ports history: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/ports/history", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET ports history: %d", rec.Code)
	}
	savedPH := a.sub.portHistory
	a.sub.portHistory = nil
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/ports/history", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("GET ports history nil: %d %s", rec.Code, rec.Body.String())
	}
	a.sub.portHistory = savedPH

	// Radios
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/radios", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST radios: %d", rec.Code)
	}
	a.wireless.cachedRadios = []RadioTelemetry{{Iface: "wl0", Band: "5 GHz", Channel: 36, WidthMHz: 80}}
	a.wireless.radiosSampled = time.Now()
	a.wireless.radiosChecked = time.Now()
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/radios?cached=1", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"wl0"`) {
		t.Fatalf("GET radios cached: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/radios", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"wl0"`) {
		t.Fatalf("GET radios full: %d %s", rec.Code, rec.Body.String())
	}

	// Telemetry HEAD, compact, history, gzip
	a.publishTelemetryOnce()
	for _, tc := range []struct {
		method, path, ae string
		wantGzip         bool
	}{
		{http.MethodHead, "/api/v1/telemetry", "", false},
		{http.MethodGet, "/api/v1/telemetry?compact=1", "gzip", true},
		{http.MethodGet, "/api/v1/telemetry?history=1&compact=1", "gzip", true},
		{http.MethodGet, "/api/v1/telemetry?history=1", "", false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.ae != "" {
			req.Header.Set("Accept-Encoding", tc.ae)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("telemetry %s %s: %d", tc.method, tc.path, rec.Code)
		}
		if tc.wantGzip {
			if rec.Header().Get("Content-Encoding") != "gzip" {
				t.Fatalf("expected gzip header for %s", tc.path)
			}
			gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
			if err != nil {
				t.Fatalf("invalid gzip body: %v", err)
			}
			_ = gr.Close()
		}
	}

	// --- routes_files.go ---
	_ = os.WriteFile(filepath.Join(sata, "hello.txt"), []byte("hello world"), 0o644)
	_ = os.WriteFile(filepath.Join(sata, ".hidden"), []byte("secret"), 0o644)
	_ = os.WriteFile(filepath.Join(sata, "bin.dat"), []byte{0, 1, 2, 3}, 0o644)
	_ = os.Symlink("/etc/hosts", filepath.Join(sata, "bad.lnk"))

	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/files/roots", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("files roots POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/roots", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("files roots GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/files/list", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("files list POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/list?root=sata&path=/missing", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("files list missing: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/list?root=sata&path=/hello.txt", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("files list not dir: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/list?root=sata&path=/&hidden=0", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hiddenCount":1`) {
		t.Fatalf("files list hidden=0: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/list?root=sata&path=/&hidden=1", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `".hidden"`) {
		t.Fatalf("files list hidden=1: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/files/raw", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("files raw POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/raw?root=sata&path=/missing", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("files raw missing: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/raw?root=sata&path=/", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("files raw dir: %d", rec.Code)
	}
	// Inline + Range + Download
	reqRange := httptest.NewRequest(http.MethodGet, "/api/v1/files/raw?root=sata&path=/hello.txt", nil)
	reqRange.Header.Set("Range", "bytes=0-4")
	recRange := httptest.NewRecorder()
	mux.ServeHTTP(recRange, reqRange)
	if recRange.Code != http.StatusPartialContent || recRange.Body.String() != "hello" {
		t.Fatalf("files raw range: %d %q", recRange.Code, recRange.Body.String())
	}
	recDL := doOpsJSONReq(mux, http.MethodGet, "/api/v1/files/raw?root=sata&path=/bin.dat&download=1", "", client, "")
	if recDL.Code != http.StatusOK || !strings.Contains(recDL.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("files raw download: %d %q", recDL.Code, recDL.Header().Get("Content-Disposition"))
	}

	// --- routes_static.go ---
	_ = os.MkdirAll(filepath.Join(a.life.cfg.StaticDir, "assets"), 0o755)
	_ = os.WriteFile(filepath.Join(a.life.cfg.StaticDir, "index.html"), []byte("<html>spa</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(a.life.cfg.StaticDir, "assets", "app.js"), []byte("console.log(1)"), 0o644)
	if rec := doOpsJSONReq(mux, http.MethodGet, "/._index.html", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("static dotfile: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/assets/app.js", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("static asset hit: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/assets/missing.js", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("static missing asset: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/unknown", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("static unknown api: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/missing.css", "", client, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("static missing css: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/overview", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<html>spa</html>") {
		t.Fatalf("static spa fallback: %d %s", rec.Code, rec.Body.String())
	}

	// --- routes_lookup.go ---
	binDir := t.TempDir()
	rhcWriteStubBin(t, binDir, "nslookup", `printf "Server: 127.0.0.1\nAddress: 127.0.0.1:53\n\nName: %s\nAddress 1: 198.18.0.42\nAddress 2: 203.0.113.8\n" "$1"`)
	rhcPrependPATH(t, binDir)

	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/dns/lookup?domain=app.example", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("dns lookup POST: %d", rec.Code)
	}
	for _, bad := range []string{"", "-flag", "bad;cmd"} {
		if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/dns/lookup?domain="+url.QueryEscape(bad), "", client, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("dns lookup bad %q: %d", bad, rec.Code)
		}
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/dns/lookup?domain=app.example", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isFakeIp":true`) {
		t.Fatalf("dns lookup ok: %d %s", rec.Code, rec.Body.String())
	}
}

// =============================================================================
// 9. routes_history.go, routes_monitoring.go, routes_reports.go, routes_devices.go, routes_docker.go, routes_system.go
// =============================================================================

func TestHotspot_HistoryMonitoringReportsDevicesDockerSystem(t *testing.T) {
	installTestSite(t)
	a := rhcNewAgent(t, "")
	mux := http.NewServeMux()
	(historyRoutes{a}).register(mux)
	(monitoringRoutes{a}).register(mux)
	(reportsRoutes{a}).register(mux)
	(systemRoutes{a}).register(mux)

	const client = "192.0.2.105"

	// --- routes_history.go ---
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/speed-history", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("speed-history PUT: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/speed-history", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("speed-history GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/speed-history", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("speed-history bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/speed-history", `{"type":"bad"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("speed-history invalid type: %d", rec.Code)
	}
	// Forbidden on speed.* host
	reqSpeedHost := httptest.NewRequest(http.MethodPost, "/api/v1/speed-history", strings.NewReader(`{"type":"lan","downMbps":100,"latencyMs":2}`))
	reqSpeedHost.Host = "speed.example:443"
	recSH := httptest.NewRecorder()
	mux.ServeHTTP(recSH, reqSpeedHost)
	if recSH.Code != http.StatusForbidden {
		t.Fatalf("speed-history speed host POST: want 403, got %d", recSH.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/speed-history", `{"type":"lan","downMbps":-5}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("speed-history invalid metrics: %d", rec.Code)
	}
	longStr := strings.Repeat("a", 250)
	postBody := fmt.Sprintf(`{"type":"lan","downMbps":850.5,"latencyMs":1.5,"pointX":99999,"pointY":-1,"note":%q,"room":%q,"device":%q}`, longStr, longStr, longStr)
	recPost := doOpsJSONReq(mux, http.MethodPost, "/api/v1/speed-history", postBody, client, "")
	if recPost.Code != http.StatusOK {
		t.Fatalf("speed-history POST ok: %d %s", recPost.Code, recPost.Body.String())
	}
	var shResp struct {
		Items []SpeedHistoryItem `json:"items"`
	}
	_ = json.Unmarshal(recPost.Body.Bytes(), &shResp)
	if len(shResp.Items) != 1 || len(shResp.Items[0].Note) != 200 || len(shResp.Items[0].Room) != 60 {
		t.Fatalf("unexpected saved speed history item: %+v", shResp.Items)
	}
	// DELETE on speed.* host -> 403, missing query -> 400, by id, all=1
	reqDelHost := httptest.NewRequest(http.MethodDelete, "/api/v1/speed-history?all=1", nil)
	reqDelHost.Host = "speed.example"
	recDH := httptest.NewRecorder()
	mux.ServeHTTP(recDH, reqDelHost)
	if recDH.Code != http.StatusForbidden {
		t.Fatalf("speed-history delete speed host: %d", recDH.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodDelete, "/api/v1/speed-history", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("speed-history delete missing query: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodDelete, "/api/v1/speed-history?id="+shResp.Items[0].ID, "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("speed-history delete by id: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodDelete, "/api/v1/speed-history?all=1", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("speed-history delete all: %d", rec.Code)
	}

	// handlePing with fake ping binary
	binDir := t.TempDir()
	rhcWriteStubBin(t, binDir, "ping", `echo "64 bytes from 192.0.2.5: icmp_seq=1 ttl=64 time=1.45 ms"`)
	rhcPrependPATH(t, binDir)
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/ping", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("ping GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/ping", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("ping bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/ping", `{"ip":"not-ip"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("ping invalid ip: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/ping", `{"ip":"192.0.2.5","count":2}`, client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"received":2`) {
		t.Fatalf("ping ok: %d %s", rec.Code, rec.Body.String())
	}

	// --- routes_monitoring.go ---
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/ip-vendors", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("ip-vendors POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/ip-vendors", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("ip-vendors GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/ip-vendors/scan", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("ip-vendors/scan GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/ip-vendors/scan", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("ip-vendors/scan POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/status", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("autopilot status POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/autopilot/status", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("autopilot status GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/autopilot/mode", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("autopilot mode GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/mode", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("autopilot mode bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/mode", `{"mode":"invalid"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("autopilot mode invalid: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/mode", `{"mode":"dry_run"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("autopilot mode ok: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/autopilot/probe", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("autopilot probe GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/probe", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("autopilot probe POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/autopilot/lane-lock", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("autopilot lane-lock GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/lane-lock", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("autopilot lane-lock bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/lane-lock", `{"lane":"nope","locked":true}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("autopilot lane-lock invalid: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/lane-lock", `{"lane":"core","locked":true}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("autopilot lane-lock lock: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/autopilot/lane-lock", `{"lane":"core","locked":false}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("autopilot lane-lock unlock: %d %s", rec.Code, rec.Body.String())
	}

	// --- routes_reports.go ---
	for _, ep := range []string{"/api/v1/analytics/traffic", "/api/v1/security/radar", "/api/v1/clients/audit"} {
		if rec := doOpsJSONReq(mux, http.MethodPost, ep, "", client, ""); rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s: want 405, got %d", ep, rec.Code)
		}
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/analytics/traffic?window=24h", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("analytics/traffic: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/security/radar?window=24h", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("security/radar: %d", rec.Code)
	}
	a.clients.ipToMac["192.0.2.50"] = "02:00:00:00:00:50"
	for _, win := range []string{"1h", "6h", "24h", "7d", "30d", "90d", "unknown"} {
		if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/clients/audit?ip=192.0.2.50&window="+win, "", client, ""); rec.Code != http.StatusOK {
			t.Fatalf("clients/audit window=%s: %d %s", win, rec.Code, rec.Body.String())
		}
	}
	savedTraffic := a.sub.traffic
	a.sub.traffic = nil
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/security/radar", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("security/radar nil traffic: %d %s", rec.Code, rec.Body.String())
	}
	a.sub.traffic = savedTraffic

	// --- routes_devices.go (alias + static DHCP) ---
	devMux := http.NewServeMux()
	dhcpFile := filepath.Join(t.TempDir(), "dhcp")
	_ = os.WriteFile(dhcpFile, []byte("config dnsmasq\n\toption local '/lan/'\n"), 0o600)
	st := rhcSetupMockSafeOps(t, map[string]string{"dhcp": dhcpFile})
	var readDhcpErr error
	(devicesRoutes{a}).register(devMux)
	dhcpMux := http.NewServeMux()
	(devicesRoutes{a}).registerStaticDHCP(dhcpMux, func(path string, max int64) ([]byte, error) {
		if readDhcpErr != nil {
			return nil, readDhcpErr
		}
		return os.ReadFile(dhcpFile)
	})

	if rec := doOpsJSONReq(devMux, http.MethodGet, "/api/v1/clients/alias", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("alias GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(devMux, http.MethodPost, "/api/v1/clients/alias", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("alias bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(devMux, http.MethodPost, "/api/v1/clients/alias", `{"mac":"","alias":"A"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("alias empty mac: %d", rec.Code)
	}
	if rec := doOpsJSONReq(devMux, http.MethodPost, "/api/v1/clients/alias", `{"mac":"02:00:00:00:00:50","alias":"LabPhone"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("alias ok: %d %s", rec.Code, rec.Body.String())
	}

	// Static DHCP route cases
	var dhcpUCI string
	dhcpUCI = "dhcp.lan=dhcp\ndhcp.lan.interface='lan'\ndhcp.lan.start='100'\ndhcp.lan.limit='150'\n"
	a.toolbox().run = func(ctx context.Context, cmd toolCmd) ([]byte, error) {
		return []byte(dhcpUCI), nil
	}
	if rec := doOpsJSONReq(dhcpMux, http.MethodGet, "/api/v1/dhcp/static", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("dhcp static GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("dhcp static bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", `{"mac":"invalid","pin":true}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("dhcp static invalid mac: %d", rec.Code)
	}
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", `{"mac":"02:00:00:00:00:50","ip":"198.51.100.5","pin":true}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("dhcp static out-of-lan ip: %d", rec.Code)
	}
	// Unpin when none exists -> 200 noop
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", `{"mac":"02:00:00:00:00:50","pin":false}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("dhcp unpin noop: %d %s", rec.Code, rec.Body.String())
	}
	// Pin valid -> invokes stageConfig (202 on router, 503 on macOS without /etc/init.d/dnsmasq)
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", `{"mac":"02:00:00:00:00:50","ip":"192.0.2.50","name":"Lab-Phone!","pin":true}`, client, ""); rec.Code != http.StatusAccepted && rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("dhcp pin ok: want 202 or 503, got %d (%s)", rec.Code, rec.Body.String())
	}
	if p, err := st.Pending(); err == nil && p.ID != "" {
		_ = st.Confirm(p.ID)
	}
	// Multi-MAC conflict -> 409
	dhcpUCI += "dhcp.h1=host\ndhcp.h1.mac='02:00:00:00:00:50 02:00:00:00:00:51'\ndhcp.h1.ip='192.0.2.50'\n"
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", `{"mac":"02:00:00:00:00:50","pin":false}`, client, ""); rec.Code != http.StatusConflict {
		t.Fatalf("dhcp multi-mac conflict: want 409, got %d", rec.Code)
	}
	readDhcpErr = errors.New("snap fail")
	if rec := doOpsJSONReq(dhcpMux, http.MethodPost, "/api/v1/dhcp/static", `{"mac":"02:00:00:00:00:50","pin":false}`, client, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("dhcp snap fail: want 500, got %d", rec.Code)
	}
	readDhcpErr = nil

	// --- routes_docker.go ---
	fullID := strings.Repeat("a", 64)
	var dockerFailAction atomic.Bool
	dockerClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/logs"):
				var buf bytes.Buffer
				// Docker multiplexed log frame header (8 bytes) + payload
				payload := []byte("2026-12-21T00:00:00Z hello\n")
				hdr := make([]byte, 8)
				hdr[0] = 1
				binary.BigEndian.PutUint32(hdr[4:8], uint32(len(payload)))
				buf.Write(hdr)
				buf.Write(payload)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(&buf), Header: make(http.Header)}, nil
			case strings.HasSuffix(r.URL.Path, "/json") && strings.Contains(r.URL.Path, "/containers/"+fullID[:12]):
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"Id":%q,"Name":"/openlist"}`, fullID))),
					Header:     make(http.Header),
				}, nil
			case r.URL.Path == "/containers/json":
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[]`)), Header: make(http.Header)}, nil
			case strings.HasSuffix(r.URL.Path, "/restart") || strings.HasSuffix(r.URL.Path, "/start"):
				if dockerFailAction.Load() {
					return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader("err")), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
			}
		}),
	}
	a.life.dockerClient = dockerClient
	a.life.dockerActionClient = dockerClient
	(dockerRoutes{a}).register(mux)

	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/docker/bad", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("docker bad path: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/docker/ZZZZ/logs", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("docker bad id: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/docker/"+fullID[:12]+"/logs", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("docker logs POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/docker/"+fullID[:12]+"/logs", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello") {
		t.Fatalf("docker logs GET: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/docker/"+fullID[:12]+"/restart", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("docker restart GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/docker/"+fullID[:12]+"/kill", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("docker invalid action: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/docker/"+fullID[:12]+"/start", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("docker start ok: %d %s", rec.Code, rec.Body.String())
	}
	dockerFailAction.Store(true)
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/docker/"+fullID[:12]+"/start", "", client, ""); rec.Code != http.StatusBadGateway {
		t.Fatalf("docker start 500 -> 502: %d", rec.Code)
	}
	dockerFailAction.Store(false)

	// --- routes_system.go (fan, sqm, backup, boundedOutput, service error) ---
	// Fan nil -> 503
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/fan", "", client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("fan nil: %d", rec.Code)
	}
	hwRoot, _ := setupFakeHwmon(t, 1200, 128, 2, 42000)
	fc := NewFanController(t.TempDir())
	fc.hwmonRoot = hwRoot
	a.sub.fan = fc
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/fan", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("fan GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/system/fan", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("fan PUT: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/fan", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("fan bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/fan", `{"mode":"invalid"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("fan bad mode: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/fan", `{"mode":"manual","dutyPct":50}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("fan apply manual: %d %s", rec.Code, rec.Body.String())
	}
	// SQM GET & PUT 405 & POST valid
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/sqm", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("sqm GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/system/sqm", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("sqm PUT: %d", rec.Code)
	}
	// System backup with fake sysupgrade
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/backup", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("backup POST: %d", rec.Code)
	}
	rhcWriteStubBin(t, binDir, "sysupgrade", `dd if=/dev/zero bs=2048 count=1 2>/dev/null`)
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/backup", "", client, ""); rec.Code != http.StatusOK || rec.Body.Len() != 2048 {
		t.Fatalf("backup GET ok: %d len=%d (%s)", rec.Code, rec.Body.Len(), rec.Body.String())
	}
	rhcWriteStubBin(t, binDir, "sysupgrade", `printf "tiny"`)
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/backup", "", client, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("backup tiny: want 500, got %d", rec.Code)
	}
	rhcWriteStubBin(t, binDir, "sysupgrade", `exit 1`)
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/system/backup", "", client, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("backup fail: want 500, got %d", rec.Code)
	}
	// boundedOutput overflow
	var outBuf bytes.Buffer
	bo := &boundedOutput{w: &outBuf, left: 4}
	if _, err := bo.Write([]byte("ab")); err != nil {
		t.Fatalf("boundedOutput small: %v", err)
	}
	if _, err := bo.Write([]byte("cdef")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("boundedOutput overflow: want ErrShortWrite, got %v", err)
	}
}

// =============================================================================
// 10. Collectors: collect_services.go, collect_clients.go, collect_host.go, telemetry.go
// =============================================================================

func TestHotspot_CollectorsServicesClientsHostTelemetry(t *testing.T) {
	installTestSite(t)
	binDir := t.TempDir()
	rhcWriteStubBin(t, binDir, "tailscale", `cat <<'EOF'
{"Version":"1.78.0","BackendState":"Running","Self":{"TailscaleIPs":["100.64.0.1"]},"Peer":{"a":{"Online":true,"CurAddr":"198.51.100.2:41641"},"b":{"Online":true,"CurAddr":""},"c":{"Online":false,"CurAddr":""}}}
EOF`)
	rhcWriteStubBin(t, binDir, "ubus", `echo '{"l3_device":"pppoe-wan"}'`)
	rhcWriteStubBin(t, binDir, "uci", `
if [ "$1" = "show" ] && [ "$2" = "sqm" ]; then
  printf "sqm.eth1=queue\nsqm.eth1.interface='pppoe-wan'\nsqm.eth1.enabled='1'\nsqm.eth1.download='500000'\nsqm.eth1.upload='100000'\nsqm.eth1.qdisc='cake'\n"
elif [ "$1" = "show" ] && [ "$2" = "dhcp" ]; then
  printf "dhcp.host1=host\ndhcp.host1.name='NAS'\ndhcp.host1.mac='02:00:00:00:00:60'\n"
fi
`)
	rhcWriteStubBin(t, binDir, "ip", `
if [ "$1" = "-4" ]; then
  printf "192.0.2.60 lladdr 02:00:00:00:00:60 REACHABLE\n192.0.2.61 lladdr 02:00:00:00:00:61 FAILED\n192.0.2.62 INCOMPLETE\n192.0.2.63 lladdr 02:00:00:00:00:63 DELAY\n"
elif [ "$1" = "-6" ]; then
  printf "2001:db8::60 lladdr 02:00:00:00:00:60 REACHABLE\nfe80::1 lladdr 02:00:00:00:00:60 REACHABLE\n2001:db8::99 lladdr 00:00:00:00:00:00 REACHABLE\n2001:db8::61 FAILED\n"
fi
`)
	rhcWriteStubBin(t, binDir, "pidof", `echo 999999`)
	rhcPrependPATH(t, binDir)

	// --- collect_services.go ---
	ts := readTailscaleLive()
	if !ts.Online || ts.Version != "1.78.0" || ts.DirectPeers != 1 || ts.RelayPeers != 1 {
		t.Fatalf("readTailscaleLive: %+v", ts)
	}
	if dev := detectWanL3Device(); dev != "pppoe-wan" {
		t.Fatalf("detectWanL3Device: %q", dev)
	}
	sqm := readSQMConfig()
	if sqm.Iface != "pppoe-wan" || !sqm.Enabled || sqm.DownKbps != 500000 {
		t.Fatalf("readSQMConfig: %+v", sqm)
	}
	_, _ = readInitdEnabled("nonexistent-svc")
	_ = readHostServices()

	// fetchDockerStats: 2 calls to cover precpu_stats AND dockerPrevCPU delta + stale pruning
	a := rhcNewAgent(t, "")
	var statsCall atomic.Int32
	a.life.dockerClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/containers/json" {
				if statsCall.Load() == 0 {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`[{"Id":"111111111111222222222222","Names":["/caddy"]},{"Id":"333333333333444444444444","Names":["/temp"]}]`)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`[{"Id":"111111111111222222222222","Names":["/caddy"]}]`)),
					Header:     make(http.Header),
				}, nil
			}
			n := statsCall.Load()
			cpuTotal := 200 + n*100
			sysTotal := 2000 + n*1000
			body := fmt.Sprintf(`{
				"memory_stats":{"usage":104857600,"limit":536870912,"stats":{"cache":10485760}},
				"cpu_stats":{"cpu_usage":{"total_usage":%d},"system_cpu_usage":%d,"online_cpus":2},
				"precpu_stats":{"cpu_usage":{"total_usage":100},"system_cpu_usage":1000},
				"networks":{"eth0":{"rx_bytes":1000,"tx_bytes":2000}}
			}`, cpuTotal, sysTotal)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		}),
	}
	s1 := a.fetchDockerStats()
	if !s1["111111111111"].Sampled || s1["111111111111"].CPUPct <= 0 || s1["111111111111"].MemMB <= 0 {
		t.Fatalf("fetchDockerStats #1: %+v", s1)
	}
	statsCall.Add(1)
	s2 := a.fetchDockerStats()
	if !s2["111111111111"].Sampled || s2["111111111111"].CPUPct <= 0 {
		t.Fatalf("fetchDockerStats #2: %+v", s2)
	}

	// --- collect_clients.go ---
	staticMACs := readStaticDHCPMACs()
	if staticMACs["02:00:00:00:00:60"] != "NAS" {
		t.Fatalf("readStaticDHCPMACs: %+v", staticMACs)
	}
	byMAC := map[string]*ClientTelemetry{
		"02:00:00:00:00:60": {MAC: "02:00:00:00:00:60", IP: "192.0.2.60", Hostname: "NAS", FixedIP: true, Band: "wired", UplinkNode: "router"},
		"02:00:00:00:00:61": {MAC: "02:00:00:00:00:61", IP: "192.0.2.61", Hostname: "Sleep", Band: "wired", UplinkNode: "router", Online: true},
		"02:00:00:00:00:62": {MAC: "02:00:00:00:00:62", IP: "192.0.2.62", Hostname: "Gone", Band: "wired", UplinkNode: "router", Online: true},
		"02:00:00:00:00:69": {MAC: "02:00:00:00:00:69", IP: "192.0.2.60", Hostname: "DupIP", Band: "wired", UplinkNode: "router"},
		"02:00:00:00:01:01": {MAC: "02:00:00:00:01:01", IP: "192.0.2.2", Hostname: "AP-Main", Band: "wired", UplinkNode: "router"},
	}
	apSnap := map[string]apClientInfo{
		"02:00:00:00:00:60": {UplinkNode: "ap-main", Band: "5g", SSID: "Lab-5G", Online: true, SignalDbm: -50, SNR: 45, LinkSpeedMbps: 1200},
		"02:00:00:00:00:63": {UplinkNode: "ap-main", Band: "2.4g", SSID: "Lab-2.4G", Hostname: "IoT-Sensor", Online: false},
	}
	conns := map[string]int{"192.0.2.60": 5}
	reach, failed := mergeIPv4Neighbors(byMAC, staticMACs, apSnap, conns, activeSite())
	if !reach["02:00:00:00:00:60"] || !failed["02:00:00:00:00:61"] || byMAC["02:00:00:00:00:62"].Online || byMAC["02:00:00:00:00:63"] == nil {
		t.Fatalf("mergeIPv4Neighbors: reach=%v failed=%v byMAC=%v", reach, failed, byMAC)
	}
	best := selectBestClientsByIP(byMAC, apSnap, map[string]bool{"02:00:00:00:00:60": true}, reach, failed)
	if best["192.0.2.60"] != "02:00:00:00:00:60" {
		t.Fatalf("selectBestClientsByIP: %+v", best)
	}
	a.clients.aliases["02:00:00:00:00:60"] = "MyNAS"
	a.clients.clientModels["02:00:00:00:00:60"] = "MiniPC"
	a.clients.clientSparklines[store.CanonicalClientKey("02:00:00:00:00:60", "192.0.2.60")] = store.ClientSparkline{Rx: []float64{1.2}, Tx: []float64{0.4}}
	list, ipNames, ipMacs, macV4 := buildClientsAndIPv4Maps(a, byMAC, best, apSnap, reach)
	populateRouterLocalIPs(ipNames, "Lab Router")
	applyIPv6NeighborsAndSwap(a, byMAC, ipNames, ipMacs, macV4)
	if len(list) == 0 || a.clients.ipToName["2001:db8::60"] != "MyNAS" {
		t.Fatalf("buildClients/IPv6 swap: list=%d ip6=%q", len(list), a.clients.ipToName["2001:db8::60"])
	}
	if ipToUint32("192.0.2.1") == 0xffffffff || ipToUint32("bad") != 0xffffffff {
		t.Fatal("ipToUint32 mismatch")
	}
	_ = a.readClients(conns)

	// --- collect_host.go ---
	tzDir := t.TempDir()
	z0 := filepath.Join(tzDir, "thermal_zone0")
	z1 := filepath.Join(tzDir, "thermal_zone1")
	_ = os.MkdirAll(z0, 0o755)
	_ = os.MkdirAll(z1, 0o755)
	_ = os.WriteFile(filepath.Join(z0, "type"), []byte("acpitz\n"), 0o644)
	_ = os.WriteFile(filepath.Join(z0, "temp"), []byte("35000\n"), 0o644)
	_ = os.WriteFile(filepath.Join(z1, "type"), []byte("x86_pkg_temp\n"), 0o644)
	_ = os.WriteFile(filepath.Join(z1, "temp"), []byte("48500\n"), 0o644)
	if tp := readCPUTempCPtr(filepath.Join(tzDir, "thermal_zone*")); tp == nil || *tp != 48.5 {
		t.Fatalf("readCPUTempCPtr: %v", tp)
	}
	if tp := readCPUTempCPtr(filepath.Join(tzDir, "none*")); tp != nil {
		t.Fatalf("readCPUTempCPtr missing: want nil, got %v", *tp)
	}
	if round3(1.2346) != 1.235 || round4(1.23456) != 1.2346 || maxFloat(1.0, 2.0) != 2.0 || maxFloat(3.0, 2.0) != 3.0 {
		t.Fatal("rounding/max helpers mismatch")
	}
	_, _ = readConntrackStats()
	_, _ = readWanIPv4()
	_ = a.readSystem(10)

	// --- telemetry.go ---
	for _, tc := range []struct {
		ae   string
		want bool
	}{
		{"", false},
		{"deflate, br", false},
		{"gzip;q=0", false},
		{"br, gzip;q=0.8", true},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if tc.ae != "" {
			req.Header.Set("Accept-Encoding", tc.ae)
		}
		if got := acceptsGzip(req); got != tc.want {
			t.Fatalf("acceptsGzip(%q) = %v, want %v", tc.ae, got, tc.want)
		}
	}

	// probeWAN records one observation per probe, online and offline
	state := pingOK
	a.rates.wanPing = func(context.Context, string) (float64, string) { return 5.2, state }
	a.probeWAN()
	if !a.rates.wanProbeOnline || a.rates.wanLatencyMs != 5.2 {
		t.Fatalf("expected probeWAN online: %+v", a.rates.wanLatencyMs)
	}
	if ms, _ := a.rates.wanLatencies(a.rates.wanProbeAt.Add(2 * time.Minute)); ms != nil {
		t.Fatal("an old latency must not pass as current")
	}
	state = pingTimeout
	a.probeWAN()
	if a.rates.wanProbeOnline {
		t.Fatal("expected probeWAN offline when nothing answers")
	}
	if ms, hop := a.rates.wanLatencies(time.Now()); ms != nil || hop != nil {
		t.Fatal("an offline line has no latency")
	}
	if now := a.rates.wanProbeAt; !a.rates.lineDown(now) || a.rates.lineDown(now.Add(2*time.Minute)) {
		t.Fatal("only a recent failed probe may mark the line down")
	}

	// observeClients & publishTelemetryLocked with active UI, fan, disks, clients, proxies
	hwRoot, _ := setupFakeHwmon(t, 1500, 128, 2, 41000)
	fc := NewFanController(t.TempDir())
	fc.hwmonRoot = hwRoot
	a.sub.fan = fc
	a.life.lastUIHit.Store(time.Now().UnixMilli())
	a.cache.cachedDisks = []DiskTelemetry{{Device: "/dev/sda", State: "standby"}}
	a.cache.cachedClients = []ClientTelemetry{{MAC: "02:00:00:00:00:60", IP: "192.0.2.60"}}
	a.mihomo.mihomoProxies = map[string]json.RawMessage{
		"GrpA": json.RawMessage(`{"now":"N1"}`),
		"GrpB": json.RawMessage(`{"now":"N2"}`),
	}
	a.sub.ctl = newControlPlane(a)
	a.observeClients()
	a.publishTelemetryOnce()
	marshaled := marshalTelemetry(TelemetrySnapshot{
		Timestamp:  time.Now().UnixMilli(),
		ActiveApps: &activeAppsSummary{Ts: 1}, // expired -> stripped
		Mihomo:     MihomoTelemetry{Proxies: a.mihomo.mihomoProxies},
	})
	if !strings.Contains(string(marshaled), `"GrpA"`) || strings.Contains(string(marshaled), `"activeApps"`) {
		t.Fatalf("marshalTelemetry unexpected: %s", string(marshaled))
	}

	// refreshAsyncMetrics & worker loop clean exit
	a.refreshAsyncMetrics()
	wCtx, wCancel := context.WithCancel(context.Background())
	a2 := rhcNewAgent(t, "")
	a2.life.ctx = wCtx
	a2.life.cancel = wCancel
	a2.sub.fan = fc
	a2.rates.wanPing = a.rates.wanPing
	wCancel()
	a2.telemetryPublisher()
	a2.portSampler()
	a2.backgroundProber()
	a2.wanProber()
	a2.fanGuardWorker()
}

// =============================================================================
// 11. routes_observe.go, routes_control.go, routes_floorplan.go, ha_presence.go, live_rates.go, state.go, router_budget.go
// =============================================================================

func TestHotspot_ObserveControlFloorplanRatesAndBudget(t *testing.T) {
	installTestSite(t)
	a := rhcNewAgent(t, "")
	mux := http.NewServeMux()
	(observeRoutes{a}).register(mux)

	const client = "192.0.2.106"

	// --- routes_observe.go helpers & endpoints ---
	origCake := observeCakeStatus
	observeCakeStatus = rhcOrigObserveCakeStatus
	t.Cleanup(func() { observeCakeStatus = origCake })
	a.cache.sqmState = SQMTelemetry{}
	if v := observeCakeStatus(a); v != nil {
		t.Fatalf("expected nil cake status without iface: %v", v)
	}
	a.cache.sqmState = SQMTelemetry{Iface: "pppoe-wan", Enabled: false}
	if m := observeCakeStatus(a).(map[string]any); m["mode"] != "off" {
		t.Fatalf("expected off cake status: %v", m)
	}
	a.cache.sqmState = SQMTelemetry{Iface: "pppoe-wan", Enabled: true, UpKbps: 50000}
	if m := observeCakeStatus(a).(map[string]any); m["mode"] != "upload" {
		t.Fatalf("expected upload cake status: %v", m)
	}
	a.cache.sqmState = SQMTelemetry{Iface: "pppoe-wan", Enabled: true, DownKbps: 500000, UpKbps: 50000}
	if m := observeCakeStatus(a).(map[string]any); m["mode"] != "both" {
		t.Fatalf("expected both cake status: %v", m)
	}
	if _, ok := dnsRewriteChangeUserMsg(errors.New("域名无效")); !ok {
		t.Fatal("expected user msg for 域名无效")
	}
	if _, ok := dnsRewriteChangeUserMsg(errors.New("最多 64 条")); !ok {
		t.Fatal("expected user msg for max limit")
	}
	if _, ok := dnsRewriteChangeUserMsg(errors.New("internal")); ok {
		t.Fatal("unexpected user msg for internal error")
	}
	if _, ok := mixinRewriteUserMsg(errors.New("mixin 标记不完整")); !ok {
		t.Fatal("expected user msg for mixin marker")
	}
	if _, ok := mixinRewriteUserMsg(errors.New("other")); ok {
		t.Fatal("unexpected mixin msg")
	}
	observeLog(strings.Repeat("z", 350))

	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/observe/health", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("observe health POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/observe/health?window=bad", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("observe health bad window: %d", rec.Code)
	}
	for _, win := range []string{"1h", "1d", "1w", "1m"} {
		if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/observe/health?window="+win, "", client, ""); rec.Code != http.StatusOK {
			t.Fatalf("observe health %s: %d", win, rec.Code)
		}
	}
	a.wireless.cachedRadios = []RadioTelemetry{{Iface: "wl0", Band: "5 GHz", Channel: 36, WidthMHz: 80}}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/observe/overview", "", client, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"wifi"`) {
		t.Fatalf("observe overview: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/observe/dns/queries", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("observe dns queries: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/observe/topology/events?hours=0", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("observe topology events: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPut, "/api/v1/system/dns-rewrites", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("dns-rewrites PUT: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/dns-rewrites", "{bad", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("dns-rewrites bad json: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/dns-rewrites", `{"action":"bad","domain":"a.example"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("dns-rewrites bad action: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/dns-rewrites", `{"action":"set","domain":"bad..host"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("dns-rewrites bad domain: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/system/dns-rewrites", `{"action":"set","domain":"app.example","a":"192.0.2.50"}`, client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("dns-rewrites closed: want 503, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(mux, http.MethodGet, "/api/v1/nikki/dns-rewrites", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("nikki dns-rewrites GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(mux, http.MethodPost, "/api/v1/nikki/dns-rewrites", "", client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nikki dns-rewrites closed: %d", rec.Code)
	}

	// --- routes_control.go helpers & routes ---
	for _, errVal := range []error{errCtlUnavailable, errCtlDisarmed, errCtlBusy, errCtlImmune, errCtlOperator, errCtlTicket, errCtlFull, errCtlKernel, errCtlGuardLost, errors.New("other")} {
		rec := httptest.NewRecorder()
		ctlFail(rec, errVal)
		if rec.Code < 400 {
			t.Fatalf("ctlFail(%v): expected 4xx/5xx, got %d", errVal, rec.Code)
		}
	}
	for _, msg := range []string{"无效参数", "标签数量已达上限", "boom"} {
		rec := httptest.NewRecorder()
		writeControlDeviceBookErr(rec, "op", errors.New(msg))
		if rec.Code < 400 {
			t.Fatalf("writeControlDeviceBookErr(%q): %d", msg, rec.Code)
		}
	}
	if _, ok := upnpRevokeUserMsg(errors.New("映射已不存在")); !ok {
		t.Fatal("expected upnpRevokeUserMsg hit")
	}
	if _, ok := upnpRevokeUserMsg(errors.New("other")); ok {
		t.Fatal("unexpected upnpRevokeUserMsg hit")
	}
	if !ctlRestricts(httptest.NewRequest(http.MethodPost, "/api/v1/policy/device-control", nil)) ||
		!ctlRestricts(httptest.NewRequest(http.MethodPost, "/api/v1/control/emergency", nil)) ||
		!ctlRestricts(httptest.NewRequest(http.MethodPost, "/api/v1/control/device", strings.NewReader(`{"action":"pause"}`))) ||
		ctlRestricts(httptest.NewRequest(http.MethodPost, "/api/v1/control/device", strings.NewReader(`{"action":"release"}`))) ||
		ctlRestricts(httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)) {
		t.Fatal("ctlRestricts mismatch")
	}

	ctlAgent, _, _ := testControl(t, true)
	ctlMux := http.NewServeMux()
	(controlRoutes{deps: agentPolicyDeps{ctlAgent}}).register(ctlMux)
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/status", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("control status POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodGet, "/api/v1/control/status", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("control status GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/wol", `{"mac":"bad"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("control wol bad mac: %d", rec.Code)
	}
	ctlAgent.sub.ctl.run.wake = func(ctx context.Context, mac string) error { return nil }
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/wol", `{"mac":"02:00:00:00:00:50"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("control wol ok: %d", rec.Code)
	}
	ctlAgent.sub.ctl.run.wake = func(ctx context.Context, mac string) error { return errors.New("wake err") }
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/wol", `{"mac":"02:00:00:00:00:50"}`, client, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("control wol err: %d", rec.Code)
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/role", `{"mac":"02:00:00:00:00:50","role":"badrole"}`, client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("control role invalid: want 400, got %d", rec.Code)
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/role", `{"mac":"02:00:00:00:00:50","role":"main"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("control role: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/trust", `{"mac":"02:00:00:00:00:50","role":"iot"}`, client, ""); rec.Code != http.StatusOK {
		t.Fatalf("control trust: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodPost, "/api/v1/control/diagnose", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("control diagnose POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodGet, "/api/v1/control/diagnose", "", client, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("control diagnose empty: %d", rec.Code)
	}
	if rec := doOpsJSONReq(ctlMux, http.MethodGet, "/api/v1/control/upnp", "", client, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("control upnp non-router: %d", rec.Code)
	}

	// --- routes_floorplan.go & ha_presence.go ---
	fpMux := http.NewServeMux()
	(floorplanRoutes{a}).register(fpMux)
	if rec := doOpsJSONReq(fpMux, http.MethodPost, "/api/v1/floorplan/config", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("floorplan config POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodGet, "/api/v1/floorplan/config", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("floorplan config GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodPut, "/api/v1/floorplan/surveys", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("floorplan surveys PUT: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodGet, "/api/v1/floorplan/surveys", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("floorplan surveys GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodDelete, "/api/v1/floorplan/surveys", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("floorplan surveys DELETE nil db: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodPost, "/api/v1/floorplan/presence", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("floorplan presence POST: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodGet, "/api/v1/floorplan/presence", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("floorplan presence GET: %d", rec.Code)
	}
	// ha_presence with non-empty haDir + cache hit
	a.sub.bluetooth.haDir = filepath.Join(t.TempDir(), ".storage")
	_ = readFloorplanPresence(context.Background(), a)
	_ = readFloorplanPresence(context.Background(), a)
	if rec := doOpsJSONReq(fpMux, http.MethodGet, "/api/v1/floorplan/surveys/mark-moved", "", client, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("floorplan mark-moved GET: %d", rec.Code)
	}
	if rec := doOpsJSONReq(fpMux, http.MethodPost, "/api/v1/floorplan/surveys/mark-moved", "", client, ""); rec.Code != http.StatusOK {
		t.Fatalf("floorplan mark-moved POST: %d", rec.Code)
	}

	// --- live_rates.go, state.go, router_budget.go ---
	nowMs := time.Now().UnixMilli()
	lat := 12.5
	a.rates.wanHours = a.recordWAN(nowMs-3600000, SystemTelemetry{WanOnline: true, WanLatencyMs: &lat})
	a.rates.wanHours = a.recordWAN(nowMs, SystemTelemetry{WanOnline: false})
	a.rates.wanHours = a.recordWAN(nowMs+1000, SystemTelemetry{WanOnline: true, WanLatencyMs: &lat})
	a.rates.wanRates = appendRate(nil, time.Now(), 2.0, 2000, 4000, 1000, 2000)
	if appendRate(nil, time.Now(), 0.1, 2000, 4000, 1000, 2000) != nil {
		t.Fatal("expected nil on dt < 0.2")
	}
	a.publishTelemetryOnce()
	a.saveRates()
	a.restoreRates()
	if sel := groupSelections(map[string]json.RawMessage{"G1": json.RawMessage(`{"now":"N1"}`)}); sel["G1"] != "N1" {
		t.Fatalf("groupSelections: %+v", sel)
	}
	_ = mihomoRSS()

	// state.go helpers: loadClientModels, saveSpeedTest/loadSpeedTest, saveSpeedHistory rolling cap
	_ = os.WriteFile(filepath.Join(a.life.cfg.DataDir, "client-models.json"), []byte(`{"02:00:00:00:00:70":"LabTop","invalid":"skip"}`), 0o644)
	if mods := loadClientModels(a.life.cfg.DataDir); mods["02:00:00:00:00:70"] != "LabTop" {
		t.Fatalf("loadClientModels: %+v", mods)
	}
	saveSpeedTest(a, SpeedTestResult{DownMbps: 920.5, UpMbps: 110.2, Server: "Lab"})
	if loaded := loadSpeedTest(a); loaded.DownMbps != 920.5 {
		t.Fatalf("loadSpeedTest: %+v", loaded)
	}
	many := make([]SpeedHistoryItem, 205)
	if capped, err := saveSpeedHistory(a, many); err != nil || len(capped) != speedHistoryLimit {
		t.Fatalf("saveSpeedHistory cap: len=%d err=%v", len(capped), err)
	}

	// router_budget.go: enterBudget against temp cgroup files
	cgDir := filepath.Join(t.TempDir(), "cg")
	_ = os.MkdirAll(cgDir, 0o755)
	for _, fn := range []string{"memory.max", "memory.high", "cpu.max", "cpu.weight", "memory.oom.group", "pids.max", "cgroup.procs"} {
		_ = os.WriteFile(filepath.Join(cgDir, fn), nil, 0o644)
	}
	if err := enterBudget(cgDir, os.Getpid()); err != nil {
		t.Fatalf("enterBudget: %v", err)
	}
	if err := enterBudget(filepath.Join(t.TempDir(), "missing_files"), os.Getpid()); err == nil {
		t.Fatal("expected enterBudget error when control files absent")
	}
}
