package hardware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"homelab-agent/internal/config"
)

func setupFakeHwmon(t *testing.T, chip string) (root, dir string) {
	t.Helper()
	root = t.TempDir()
	dir = filepath.Join(root, "hwmon0")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"name":                       chip + "\n",
		"fan1_input":                 "1800\n",
		"pwm1":                       "128\n",
		"pwm1_enable":                "2\n",
		"temp1_input":                "38000\n",
		"temp2_input":                "42000\n",
		"temp3_input":                "48000\n",
		"pwm1_auto_point1_temp":      "35000\n",
		"pwm1_auto_point1_temp_hyst": "32000\n",
		"pwm1_auto_point2_temp":      "50000\n",
		"pwm1_auto_point3_temp":      "70000\n",
		"pwm1_auto_start":            "102\n",
	}
	for k, v := range files {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, dir
}

func intPtr(v int) *int { return &v }

func TestFanControllerCurvesGuardAndRestore(t *testing.T) {
	root, dir := setupFakeHwmon(t, "it8728")
	dataDir := t.TempDir()
	runtimeDir := t.TempDir()

	guardianOn := false
	guardianAlive := true
	lockErr := error(nil)
	var cachedPWM int
	fc := NewFanController(dataDir, FanGuardianHooks{
		Enabled:    func() bool { return guardianOn },
		HwmonRoot:  func() string { return root },
		RuntimeDir: runtimeDir,
		Lock: func() (func(), error) {
			if lockErr != nil {
				return nil, lockErr
			}
			return func() {}, nil
		},
		Alive:    func() bool { return guardianAlive },
		CachePWM: func(v int) error { cachedPWM = v; return nil },
	})

	// Read auto telemetry
	tel := fc.Read()
	if !tel.Available || tel.Mode != "auto" || tel.RPM != 1800 || tel.Chip != "ITE IT8784E (it8728)" {
		t.Fatalf("Read auto = %+v", tel)
	}

	// Apply custom auto curve (exercise clamping & setCurve raising/lowering)
	tel, err := fc.Apply(FanControlRequest{
		Mode:         "auto",
		AutoStartC:   intPtr(40),
		AutoRampC:    intPtr(55),
		AutoFullC:    intPtr(75),
		AutoStartPct: intPtr(50),
	}, true)
	if err != nil || tel.Mode != "auto" || tel.AutoStartC != 40 || tel.AutoStopC != 37 || tel.AutoRampC != 55 || tel.AutoFullC != 75 || tel.AutoStartPct != 50 {
		t.Fatalf("Apply auto curve: tel=%+v err=%v", tel, err)
	}

	// computeAutoCurve clamping extremes
	sC, stC, rC, fC, sP := computeAutoCurve(tel, FanControlRequest{
		AutoStartC:   intPtr(10),
		AutoRampC:    intPtr(20),
		AutoFullC:    intPtr(99),
		AutoStartPct: intPtr(10),
	}, nil)
	if sC != 28 || stC != 25 || rC != 30 || fC != 85 || sP != 35 {
		t.Fatalf("computeAutoCurve low clamp = %d/%d/%d/%d/%d", sC, stC, rC, fC, sP)
	}
	sC, _, rC, fC, sP = computeAutoCurve(tel, FanControlRequest{
		AutoStartC:   intPtr(90),
		AutoRampC:    intPtr(90),
		AutoFullC:    intPtr(90),
		AutoStartPct: intPtr(95),
	}, intPtr(128))
	if sC != 60 || rC != 72 || fC != 85 || sP != 80 {
		t.Fatalf("computeAutoCurve high clamp = %d/%d/%d/%d", sC, rC, fC, sP)
	}

	// Apply manual mode (clamps <45 to 45)
	tel, err = fc.Apply(FanControlRequest{Mode: "manual", DutyPct: intPtr(30)}, true)
	if err != nil || tel.Mode != "manual" || tel.DutyPct != 45 {
		t.Fatalf("Apply manual clamp: tel=%+v err=%v", tel, err)
	}

	// Thermal guard triggers when manual mode and CPU >= 75°C
	_ = WriteSysfsInt(filepath.Join(dir, "temp3_input"), 76000)
	// Rejects new manual request while hot
	if _, err := fc.Apply(FanControlRequest{Mode: "manual", DutyPct: intPtr(60)}, false); err == nil {
		t.Fatal("expected manual rejection at 76°C")
	}
	fc.Guard()
	tel = fc.Read()
	if tel.Mode != "auto" || !tel.ThermalGuard {
		t.Fatalf("expected thermal guard override to auto, got %+v", tel)
	}
	_ = WriteSysfsInt(filepath.Join(dir, "temp3_input"), 48000)

	// Guardian hooks: alive=false blocks manual, lock error blocks apply, thermal marker forces auto
	guardianOn = true
	guardianAlive = false
	if _, err := fc.Apply(FanControlRequest{Mode: "manual", DutyPct: intPtr(60)}, false); err == nil {
		t.Fatal("expected guardian alive=false to reject manual")
	}
	guardianAlive = true
	if tel, err := fc.Apply(FanControlRequest{Mode: "manual", DutyPct: intPtr(70)}, true); err != nil || tel.DutyPct != 70 || cachedPWM == 0 {
		t.Fatalf("guardian manual apply: tel=%+v err=%v cachedPWM=%d", tel, err, cachedPWM)
	}
	_ = os.WriteFile(filepath.Join(runtimeDir, "thermal"), []byte("1"), 0o600)
	fc.Guard()
	if _, err := os.Stat(filepath.Join(runtimeDir, "thermal")); !os.IsNotExist(err) {
		t.Fatal("expected Guard to clear thermal marker")
	}
	lockErr = errors.New("busy")
	if _, err := fc.Apply(FanControlRequest{Mode: "full"}, false); err == nil {
		t.Fatal("expected lock error")
	}
	fc.Guard() // returns cleanly on lock error
	lockErr = nil
	guardianOn = false

	// Apply full mode & unsupported mode
	tel, err = fc.Apply(FanControlRequest{Mode: "full"}, true)
	if err != nil || tel.Mode != "full" || tel.DutyPct != 100 {
		t.Fatalf("Apply full: tel=%+v err=%v", tel, err)
	}
	if _, err := fc.Apply(FanControlRequest{Mode: "turbo"}, false); err == nil {
		t.Fatal("expected unsupported mode error")
	}

	// pwmEnable=0 reports full
	_ = WriteSysfsInt(filepath.Join(dir, "pwm1_enable"), 0)
	if tel := fc.Read(); tel.Mode != "full" || tel.PWM != 255 {
		t.Fatalf("pwmEnable=0 read = %+v", tel)
	}

	// RestorePersisted (full mode + curve preserved)
	fc2 := NewFanController(dataDir, FanGuardianHooks{HwmonRoot: func() string { return root }})
	fc2.RestorePersisted()
	if tel := fc2.Read(); tel.Mode != "full" {
		t.Fatalf("RestorePersisted full = %+v", tel)
	}

	// RestorePersisted with manual < 45 falls back to auto
	_ = os.WriteFile(filepath.Join(dataDir, "fan-config.json"), []byte(`{"mode":"manual","dutyPct":20,"autoStartC":38,"autoRampC":52,"autoFullC":72,"autoStartPct":45}`), 0o600)
	fc2.RestorePersisted()
	if tel := fc2.Read(); tel.Mode != "auto" {
		t.Fatalf("RestorePersisted low manual -> auto = %+v", tel)
	}

	// Missing hwmon root -> unavailable
	fcMissing := NewFanController("", FanGuardianHooks{})
	fcMissing.mu.Lock()
	fcMissing.hwmonRoot = t.TempDir()
	fcMissing.cachedDir, fcMissing.cachedChip, fcMissing.cachedName = "", "", ""
	fcMissing.mu.Unlock()
	if tel := fcMissing.Read(); tel.Available {
		t.Fatal("expected unavailable for empty hwmon root")
	}
	if _, err := fcMissing.Apply(FanControlRequest{Mode: "auto"}, false); err == nil {
		t.Fatal("expected error for missing hwmon")
	}
}

func TestPortHistoryStoreRecordFlushReloadAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	st := NewPortHistoryStore(dir)
	if st.Corrupt() {
		t.Fatal("fresh store should not be corrupt")
	}
	now := time.Now().Truncate(5 * time.Minute)
	st.Record(now, nil) // empty no-op
	st.Record(now.Add(-5*time.Minute), []PortSampleInput{
		{ID: "eth0", LinkUp: true, RxDelta: 1000, TxDelta: 500, RxValid: true, TxValid: true, RxMbps: 10.5, TxMbps: 4.2, RatesValid: true, CRCErrors: 2, CRCValid: true},
		{ID: "eth1", LinkUp: false, CRCValid: false},
	})
	// Same bucket update + higher peak + CRC delta
	st.Record(now.Add(-5*time.Minute), []PortSampleInput{
		{ID: "eth0", LinkUp: true, RxDelta: 2000, TxDelta: 1000, RxValid: true, TxValid: true, RxMbps: 22.1, TxMbps: 9.8, RatesValid: true, CRCErrors: 5, CRCValid: true},
	})
	// Next bucket + missing CRC
	st.Record(now, []PortSampleInput{
		{ID: "eth0", LinkUp: true, RxDelta: 500, RxValid: true, CRCValid: false},
	})
	st.Flush()

	snap := st.Snapshot()
	if !snap.OK || len(snap.Ports) != 2 || snap.Ports[0].TotalRxBytes != 3500 || snap.Ports[0].CRCDelta24h != 3 || snap.Ports[0].PeakRxMbps != 22.1 {
		t.Fatalf("PortHistory Snapshot = %+v", snap)
	}

	// Reload from disk
	st2 := NewPortHistoryStore(dir)
	snap2 := st2.Snapshot()
	if len(snap2.Ports) != 2 || snap2.Ports[0].TotalRxBytes != 3500 {
		t.Fatalf("reloaded PortHistory = %+v", snap2)
	}

	// Corrupt JSON triggers lockout + backup
	corruptDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(corruptDir, "port-history.json"), []byte("{corrupt"), 0o600)
	stBad := NewPortHistoryStore(corruptDir)
	if !stBad.Corrupt() {
		t.Fatal("expected Corrupt()=true on invalid JSON")
	}
	stBad.Record(now, []PortSampleInput{{ID: "eth0", LinkUp: true, RxDelta: 10, RxValid: true}})
	stBad.Flush() // locked out, must not overwrite
}

func TestStorageSmartAndHandlers(t *testing.T) {
	ataOut := `
ID# ATTRIBUTE_NAME          FLAG     VALUE WORST THRESH TYPE      UPDATED  WHEN_FAILED RAW_VALUE
  5 Reallocated_Sector_Ct   0x0033   100   100   010    Pre-fail  Always       -       0
194 Temperature_Celsius     0x0022   062   055   000    Old_age   Always       FAILING_NOW 38 (Min/Max 22/45)
`
	ata := ParseSmartAttrs(ataOut)
	if len(ata) != 2 || ata[0].ID != 5 || ata[1].ID != 194 || !ata[1].Failed {
		t.Fatalf("ParseSmartAttrs ATA = %+v", ata)
	}

	nvmeOut := `
SMART/Health Information (NVMe Log 0x02)
Temperature:                        41 Celsius
Available Spare:                    100%
Percentage Used:                    3%
`
	nvme := ParseSmartAttrs(nvmeOut)
	if len(nvme) != 3 || nvme[0].Name != "Temperature" || nvme[0].Raw != "41 Celsius" {
		t.Fatalf("ParseSmartAttrs NVMe = %+v", nvme)
	}

	if ParseDrivePower("drive state is:  active/idle") != "active" ||
		ParseDrivePower("drive state is:  standby") != "standby" ||
		ParseDrivePower("drive state is:  sleeping") != "standby" ||
		ParseDrivePower("weird") != "unknown" {
		t.Fatal("ParseDrivePower mismatch")
	}

	cache := &SmartCache{}
	slot := make(chan struct{}, 1)
	var observedTemp float64
	sataState := "standby"
	deps := SmartDeps{
		Cache:     cache,
		Devices:   map[string]string{"nvme": "/dev/nvme0", "sata": "/dev/sda"},
		SpinKey:   "sda",
		ProbeSlot: slot,
		Run: func(ctx context.Context, cmd ToolCmd) ([]byte, error) {
			if cmd.Name == "hdparm" {
				return []byte("drive state is: " + sataState), nil
			}
			if strings.Contains(strings.Join(cmd.Args, " "), "nvme") {
				return []byte(nvmeOut), nil
			}
			return []byte(ataOut), nil
		},
		ObserveSATAHeat: func(temp float64) { observedTemp = temp },
	}

	// Bad method & bad disk
	rec := httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodPost, "/smart?disk=nvme", nil), deps)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=usb", nil), deps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad disk status = %d", rec.Code)
	}

	// Busy slot -> 429
	slot <- struct{}{}
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=nvme", nil), deps)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("busy status = %d", rec.Code)
	}
	<-slot

	// NVMe fresh read + cache hit
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=nvme", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "41 Celsius") {
		t.Fatalf("NVMe smart: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=nvme", nil), deps)
	if rec.Code != http.StatusOK {
		t.Fatalf("NVMe cached: %d", rec.Code)
	}

	// SATA standby (no cache yet)
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=sata", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"standby"`) {
		t.Fatalf("SATA standby: %d %s", rec.Code, rec.Body.String())
	}

	// SATA active -> reads smartctl & observes temp 38
	sataState = "active/idle"
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=sata", nil), deps)
	if rec.Code != http.StatusOK || observedTemp != 38 {
		t.Fatalf("SATA active: %d temp=%v body=%s", rec.Code, observedTemp, rec.Body.String())
	}
	// SATA active again -> fresh cache hit
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=sata", nil), deps)
	if rec.Code != http.StatusOK {
		t.Fatalf("SATA active cached: %d", rec.Code)
	}
	// SATA returns to standby -> serves last cached attrs with standby state
	sataState = "standby"
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=sata", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"standby"`) || !strings.Contains(rec.Body.String(), "Temperature Celsius") {
		t.Fatalf("SATA standby cached: %d %s", rec.Code, rec.Body.String())
	}

	// Empty smartctl output -> 502 & ErrToolBusy -> 429
	depsEmpty := SmartDeps{
		Cache:     &SmartCache{},
		Devices:   deps.Devices,
		ProbeSlot: make(chan struct{}, 1),
		Run:       func(context.Context, ToolCmd) ([]byte, error) { return nil, errors.New("fail") },
	}
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=nvme", nil), depsEmpty)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("empty smart status = %d", rec.Code)
	}
	depsEmpty.Run = func(context.Context, ToolCmd) ([]byte, error) { return nil, ErrToolBusy }
	rec = httptest.NewRecorder()
	HandleSmart(rec, httptest.NewRequest(http.MethodGet, "/smart?disk=nvme", nil), depsEmpty)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("busy tool status = %d", rec.Code)
	}
}

func TestStorageUsageCacheParserAndHandler(t *testing.T) {
	// CleanUsagePath & DuArgs & ParseDu
	if p, ok := CleanUsagePath("/media/sub"); !ok || p != "/media/sub" {
		t.Fatalf("CleanUsagePath valid = %q %v", p, ok)
	}
	if _, ok := CleanUsagePath("../etc"); ok {
		t.Fatal("CleanUsagePath should reject ..")
	}
	if _, ok := CleanUsagePath("a\x00b"); ok {
		t.Fatal("CleanUsagePath should reject NUL")
	}
	if len(DuArgs("/mnt/data")) != 7 {
		t.Fatalf("DuArgs = %v", DuArgs("/mnt/data"))
	}
	duOut := "120\t/mnt/data/alpha\n300\t/mnt/data/beta\n10\t/mnt/data/beta/deep\n420\t/mnt/data\nbadline\n"
	tot, entries, seen := ParseDu([]byte(duOut), "/mnt/data")
	if !seen || tot != 420 || len(entries) != 2 || entries[0].Name != "beta" {
		t.Fatalf("ParseDu = tot=%d entries=%+v seen=%v", tot, entries, seen)
	}

	// UsageCache persistence, eviction > 32, and corrupt lockout
	cachePath := filepath.Join(t.TempDir(), "usage-cache.json")
	var uc UsageCache
	var isCorrupt bool
	for i := 0; i < 35; i++ {
		err := uc.Save(cachePath, "nvme:/d"+strconv.Itoa(i), UsageResult{Root: "nvme", Path: "/d" + strconv.Itoa(i), TotalKB: int64(i), ScannedAt: int64(1000 + i)}, &isCorrupt)
		if err != nil || isCorrupt {
			t.Fatalf("UsageCache.Save(%d): err=%v corrupt=%v", i, err, isCorrupt)
		}
	}
	if _, ok := uc.GetAt(cachePath, "nvme:/d34", &isCorrupt); !ok {
		t.Fatal("expected newest entry present")
	}
	if _, ok := uc.Get("nvme:/d0"); ok {
		t.Fatal("expected oldest entry evicted")
	}
	var ucReload UsageCache
	if res, ok := ucReload.GetAt(cachePath, "nvme:/d34", &isCorrupt); !ok || res.TotalKB != 34 {
		t.Fatalf("reloaded cache = %+v ok=%v", res, ok)
	}
	corruptPath := filepath.Join(t.TempDir(), "usage-corrupt.json")
	_ = os.WriteFile(corruptPath, []byte("{bad"), 0o600)
	var ucBad UsageCache
	if err := ucBad.Save(corruptPath, "nvme:/", UsageResult{}, &isCorrupt); err == nil || !isCorrupt {
		t.Fatalf("expected corrupt lockout error: err=%v corrupt=%v", err, isCorrupt)
	}

	// HandleUsage tests
	scanDir := t.TempDir()
	_ = os.Mkdir(filepath.Join(scanDir, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(scanDir, "file.bin"), []byte("x"), 0o600)

	stored := map[string]UsageResult{}
	var markCalled, endCalled, activeCalled, auditCalled bool
	var runErr error
	var runOut []byte
	deps := UsageDeps{
		GetCached: func(k string) (UsageResult, bool) { v, ok := stored[k]; return v, ok },
		PutCached: func(k string, r UsageResult) error { stored[k] = r; return nil },
		ScanSlot:  make(chan struct{}, 1),
		Run:       func(context.Context, ToolCmd) ([]byte, error) { return runOut, runErr },
		Confirmed: func(r *http.Request, op, target string) bool { return r.Header.Get("X-Confirm") == "yes" },
		ResolvePath: func(rootID, rel string) (bool, string, string, int, string) {
			if rel == "/denied" {
				return false, "", "", http.StatusForbidden, "forbidden"
			}
			return false, scanDir, scanDir, 0, ""
		},
		MarkOwn:        func(string, time.Duration) { markCalled = true },
		EndOwn:         func(string, bool) { endCalled = true },
		MarkSATAActive: func() { activeCalled = true },
		RecordAudit:    func(string, string, string, map[string]string) { auditCalled = true },
	}

	// GET miss
	rec := httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodGet, "/usage?root=nvme&path=/", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cached":false`) {
		t.Fatalf("GET miss: %d %s", rec.Code, rec.Body.String())
	}
	// Bad method & bad root & bad json
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodDelete, "/usage", nil), deps)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader("{bad")), deps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"usb","path":"/"}`)), deps)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad root status = %d", rec.Code)
	}
	// SATA unconfirmed -> 428
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"sata","path":"/"}`)), deps)
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("sata unconfirmed status = %d", rec.Code)
	}
	// ResolvePath error -> 403
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"nvme","path":"/denied"}`)), deps)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("resolve denied status = %d", rec.Code)
	}

	// POST nvme success -> caches result
	runOut = []byte("10\t" + filepath.Join(scanDir, "sub") + "\n5\t" + filepath.Join(scanDir, "file.bin") + "\n15\t" + scanDir + "\n")
	runErr = nil
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"nvme","path":"/"}`)), deps)
	if rec.Code != http.StatusOK || len(stored) != 1 {
		t.Fatalf("POST nvme ok: %d %s", rec.Code, rec.Body.String())
	}
	// GET hit
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodGet, "/usage?root=nvme&path=/", nil), deps)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cached":true`) {
		t.Fatalf("GET hit: %d %s", rec.Code, rec.Body.String())
	}

	// POST sata confirmed + partial error (du exited non-zero but printed total)
	runErr = errors.New("permission denied on one subdir")
	req := httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"sata","path":"/"}`))
	req.Header.Set("X-Confirm", "yes")
	rec = httptest.NewRecorder()
	HandleUsage(rec, req, deps)
	if rec.Code != http.StatusOK || !markCalled || !endCalled || !activeCalled || !auditCalled {
		t.Fatalf("POST sata partial: %d marks=%v/%v/%v/%v", rec.Code, markCalled, endCalled, activeCalled, auditCalled)
	}

	// Tool error mappings
	for _, tc := range []struct {
		err  error
		code int
	}{
		{ErrToolBusy, http.StatusTooManyRequests},
		{ErrToolUnavailable, http.StatusServiceUnavailable},
		{ErrToolTimeout, http.StatusGatewayTimeout},
		{ErrToolOverflow, http.StatusGatewayTimeout},
	} {
		runErr = tc.err
		rec = httptest.NewRecorder()
		HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"nvme","path":"/"}`)), deps)
		if rec.Code != tc.code {
			t.Fatalf("tool err %v -> status %d want %d", tc.err, rec.Code, tc.code)
		}
	}
	// Unseen target -> 502
	runErr = nil
	runOut = []byte("10\t/other/dir\n")
	rec = httptest.NewRecorder()
	HandleUsage(rec, httptest.NewRequest(http.MethodPost, "/usage", strings.NewReader(`{"root":"nvme","path":"/"}`)), deps)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unseen target status = %d", rec.Code)
	}
}

func TestStorageWakeCollectStorageAndCommon(t *testing.T) {
	// ParseBlockStat
	st, ok := ParseBlockStat("10 0 200 5 20 0 400 8 1 10 20")
	if !ok || st.ReadIOs != 10 || st.ReadSectors != 200 || st.WriteIOs != 20 || st.WriteSectors != 400 || st.InFlight != 1 {
		t.Fatalf("ParseBlockStat = %+v ok=%v", st, ok)
	}
	if _, ok := ParseBlockStat("1 2 3"); ok {
		t.Fatal("short ParseBlockStat should fail")
	}
	if _, ok := ParseBlockStat("a b c d e f g h i"); ok {
		t.Fatal("non-numeric ParseBlockStat should fail")
	}

	// VolumeHolders with fake procRoot
	procRoot := t.TempDir()
	mount := "/mnt/sata"
	p1 := filepath.Join(procRoot, "101")
	p2 := filepath.Join(procRoot, "102")
	_ = os.MkdirAll(filepath.Join(p1, "fd"), 0o755)
	_ = os.MkdirAll(filepath.Join(p2, "fd"), 0o755)
	_ = os.WriteFile(filepath.Join(p1, "comm"), []byte("smbd\n"), 0o600)
	_ = os.WriteFile(filepath.Join(p2, "comm"), []byte("rsync\n"), 0o600)
	_ = os.Symlink("/mnt/sata/share", filepath.Join(p1, "cwd"))
	_ = os.Symlink("/mnt/sata/file.mkv", filepath.Join(p2, "fd", "3"))
	holders := VolumeHolders(procRoot, mount)
	if strings.Join(holders, ",") != "rsync,smbd" {
		t.Fatalf("VolumeHolders = %v", holders)
	}

	// WakeState lifecycle via WakeMirror & Sample
	statFile := filepath.Join(t.TempDir(), "stat")
	writeStat := func(r, rs, w, ws uint64) {
		line := strconv.FormatUint(r, 10) + " 0 " + strconv.FormatUint(rs, 10) + " 0 " +
			strconv.FormatUint(w, 10) + " 0 " + strconv.FormatUint(ws, 10) + " 0 0\n"
		_ = os.WriteFile(statFile, []byte(line), 0o600)
	}
	writeStat(100, 1000, 50, 500)
	var mu sync.Mutex
	var prev BlockStat
	var havePrev, awake, inferred bool
	var lastIO, quietFrom, ownUntil time.Time
	var ownReason string
	mirror := WakeMirror{
		Mu: &mu, StatPath: statFile, ProcRoot: procRoot, Mount: mount,
		Prev: &prev, HavePrev: &havePrev, Awake: &awake, Inferred: &inferred,
		LastIO: &lastIO, QuietFrom: &quietFrom, OwnReason: &ownReason, OwnUntil: &ownUntil,
	}
	ws := &WakeState{}
	t0 := time.Now().Add(-30 * time.Minute)
	if ev := ws.Sample(mirror, t0, "active"); ev != nil {
		t.Fatalf("first baseline should not emit wake event: %+v", ev)
	}
	// Quiet for >20m with unknown power -> inferred sleep
	if ev := ws.Sample(mirror, t0.Add(21*time.Minute), "unknown"); ev != nil || awake || !inferred {
		t.Fatalf("expected inferred sleep: ev=%v awake=%v inferred=%v", ev, awake, inferred)
	}
	// Confirmed standby clears inferred
	ws.Sample(mirror, t0.Add(22*time.Minute), "standby")
	if inferred {
		t.Fatal("standby should clear inferred")
	}
	// Mark own IO, advance counters, sample -> emits WakeEvent with holders + Internal
	ws.RunMarkOwn(mirror, "目录空间扫描", time.Minute)
	writeStat(105, 1040, 52, 520)
	ev := ws.Sample(mirror, time.Now(), "active")
	if ev == nil || ev.Reads != 5 || ev.Writes != 2 || ev.Internal != "目录空间扫描" || len(ev.Holders) != 2 {
		t.Fatalf("expected wake event with internal reason + holders, got %+v", ev)
	}
	ws.RunEndOwn(mirror, "目录空间扫描", true)

	// AuditWakeEvent & FormatWakeAudit (inferred + internal)
	var auditSum string
	ev.Inferred = true
	AuditWakeEvent(ev, func(category, level, summary string, fields map[string]string) {
		auditSum = summary
	})
	if !strings.Contains(auditSum, "静默") || !strings.Contains(auditSum, "目录空间扫描") {
		t.Fatalf("FormatWakeAudit summary = %q", auditSum)
	}
	AuditWakeEvent(nil, nil)

	// HandleDiskWakeState
	rec := httptest.NewRecorder()
	HandleDiskWakeState(rec, httptest.NewRequest(http.MethodGet, "/wake", nil), func() string { return "active" }, &mu, ws)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"active"`) {
		t.Fatalf("HandleDiskWakeState: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	HandleDiskWake(rec, httptest.NewRequest(http.MethodPost, "/wake", nil), func() map[string]any { return nil })
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HandleDiskWake POST status = %d", rec.Code)
	}

	// collect_storage.go helpers & ReadDisks & ReadSataPowerState
	priDir := t.TempDir()
	secDir := t.TempDir()
	ovlDir := t.TempDir()
	site := &config.SiteConfig{
		StorageMounts: config.StorageMountsConfig{
			PrimaryMount:   priDir,
			PrimaryBlock:   "/dev/nvme0n1p1",
			SecondaryMount: secDir,
			SecondaryBlock: "/dev/sda1",
			OverlayMount:   ovlDir,
			OverlayBlock:   "/dev/nvme0n1p2",
		},
	}
	pDev, sDev := TrackedBlockDevices(site)
	if pDev != "nvme0n1" || sDev != "sda" || BlockKeyForDevice("/dev/sda1") != "sda" || nvmeControllerName("nvme0n1") != "nvme0" || nvmeControllerName("sda") != "" {
		t.Fatalf("block device helpers mismatch: p=%q s=%q", pDev, sDev)
	}
	if p0, s0 := TrackedBlockDevices(nil); p0 != "" || s0 != "" {
		t.Fatal("TrackedBlockDevices(nil) should be empty")
	}

	prevIO := map[string]DiskIOSample{}
	rates := map[string]DiskIORate{}
	tStart := time.Now()
	if UpdateDiskIORates(site, tStart, map[string][2]uint64{"nvme0n1": {100, 200}, "sda": {10, 20}}, prevIO, rates) {
		t.Fatal("first sample should not mark sataActive")
	}
	if !UpdateDiskIORates(site, tStart.Add(2*time.Second), map[string][2]uint64{"nvme0n1": {500, 600}, "sda": {30, 40}}, prevIO, rates) {
		t.Fatal("expected sataActive=true on sda delta")
	}
	if rates["sda"].ReadMBs <= 0 {
		t.Fatalf("expected positive sda read rate: %+v", rates["sda"])
	}

	sState := "active"
	var sLast time.Time
	if !SampleDiskIO(site, time.Now(), map[string]DiskIOSample{}, map[string]DiskIORate{}, &sState, &sLast) {
		t.Fatal("SampleDiskIO active should return true")
	}

	disks := ReadDisks(site, "active", time.Now(), map[string]DiskIORate{"sda": {ReadMBs: 1.2, WriteMBs: 3.4}}, func(float64) {})
	// Where the mount table is readable (Linux), plain directories are not disks.
	wantDisks := 3
	if len(MountedPaths()) > 0 {
		wantDisks = 0
	}
	if len(disks) != wantDisks {
		t.Fatalf("ReadDisks len = %d, want %d: %+v", len(disks), wantDisks, disks)
	}
	if ReadDisks(&config.SiteConfig{}, "", time.Time{}, nil, nil) != nil {
		t.Fatal("empty site ReadDisks should be nil")
	}

	// ReadSataPowerState with stub hdparm in PATH
	binDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(binDir, "hdparm"), []byte("#!/bin/sh\necho 'drive state is: standby'\n"), 0o755)
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	if got := ReadSataPowerState(site); got != "standby" {
		t.Fatalf("ReadSataPowerState = %q want standby", got)
	}
	if got := ReadSataPowerState(&config.SiteConfig{}); got != "unknown" {
		t.Fatalf("ReadSataPowerState empty = %q", got)
	}

	// common.go helpers
	eB, eT, eU, eO, eX := errors.New("b"), errors.New("t"), errors.New("u"), errors.New("o"), errors.New("x")
	if MapToolErr(nil, eB, eT, eU, eO) != nil ||
		!errors.Is(MapToolErr(eB, eB, eT, eU, eO), ErrToolBusy) ||
		!errors.Is(MapToolErr(eT, eB, eT, eU, eO), ErrToolTimeout) ||
		!errors.Is(MapToolErr(eU, eB, eT, eU, eO), ErrToolUnavailable) ||
		!errors.Is(MapToolErr(eO, eB, eT, eU, eO), ErrToolOverflow) ||
		!errors.Is(MapToolErr(eX, eB, eT, eU, eO), eX) {
		t.Fatal("MapToolErr mismatch")
	}
	if ClipText("abcdef", 3) != "abc" || !IsSubpath("/a", "/a/b") || IsSubpath("", "/a") || !TrySlot(nil) {
		t.Fatal("common helper mismatch")
	}
	var dummy any
	_ = json.Unmarshal([]byte(`{}`), &dummy)
}
