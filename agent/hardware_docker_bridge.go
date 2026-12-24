package main

import (
	"context"
	"homelab-agent/internal/httpx"
	"maps"
	"net/http"
	"regexp"
	"sync"
	"time"

	"homelab-agent/internal/config"
	dc "homelab-agent/internal/dockerctl"
	"homelab-agent/internal/guardian"
	hw "homelab-agent/internal/hardware"
	"homelab-agent/internal/model"
)

const (
	portHistoryStepSec, btLimit, btTail                                        = hw.PortHistoryStepSec, hw.BTLogLimit, hw.BTTailCmd
	dockerHistBucket, dockerHistPoints, dockerLogMaxLines, dockerLogMaxLineLen = dc.HistBucket, dc.HistPoints, dc.LogMaxLines, dc.LogMaxLineLen
)

var (
	readSysfsInt, writeSysfsInt, parseBluetooth, addBluetoothNames = hw.ReadSysfsInt, hw.WriteSysfsInt, hw.ParseBluetooth, hw.AddBluetoothNames
	parseBlockStat, mountedPaths, blockKeyForDevice                = hw.ParseBlockStat, hw.MountedPaths, hw.BlockKeyForDevice
	caddyfilePath, dockerLogWriteTimeout                           = routerDataDir + "/deploy/Caddyfile", dc.DefaultLogWriteTimeout
	macRegex                                                       = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}$`)
	readFixedFile, parseCaddyfile, stripDockerMuxHeaders           = dc.ReadFixedFile, dc.ParseCaddyfile, dc.StripMuxHeaders
)

type (
	FanControlRequest   = hw.FanControlRequest
	PortHistoryPoint    = hw.PortHistoryPoint
	PortHistorySeries   = hw.PortHistorySeries
	PortHistoryResponse = hw.PortHistoryResponse
	portSampleInput     = hw.PortSampleInput
	RadioHistoryPoint   = hw.RadioHistoryPoint
	smartCache          = hw.SmartCache
	usageResult         = hw.UsageResult
	diskIOSample        = hw.DiskIOSample
	dockerHistPoint     = dc.HistPoint
	diskIORate          = hw.DiskIORate
	hardwareCollector   struct{ hw.IOCollector }
	RadioHistoryStore   struct{ *hw.RadioHistoryStore }
	FanController       struct {
		*hw.FanController
		hwmonRoot string
	}
	PortHistoryStore struct {
		*hw.PortHistoryStore
		corrupt bool
	}
	bluetoothStore struct {
		aliasPath, haDir string
		failures         failureStreak
		inner            hw.BluetoothStore
	}
	usageCache struct {
		path    string
		corrupt bool
		inner   hw.UsageCache
	}
	wakeTracer struct {
		mu                                   sync.Mutex
		statPath, procRoot, mount, ownReason string
		prev                                 hw.BlockStat
		havePrev, awake, inferred            bool
		lastIO, quietFrom, ownUntil          time.Time
		inner                                hw.WakeState
	}
	dockerHistory struct {
		mu    sync.Mutex
		path  string
		inner dc.History
	}
)

func handleGET(w http.ResponseWriter, r *http.Request, fn func()) {
	if r.Method == http.MethodGet {
		fn()
		return
	}
	writeAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
}

// Hardware bridge.
func NewFanController(d string) *FanController {
	fc := &FanController{hwmonRoot: hw.DefaultHwmonRoot}
	fc.FanController = hw.NewFanController(d, hw.FanGuardianHooks{
		Enabled: func() bool { return installedRouter }, HwmonRoot: func() string { return fc.hwmonRoot }, RuntimeDir: guardian.Runtime,
		Lock: func() (func(), error) { return guardian.FanLock(guardian.Runtime) }, Alive: guardian.Alive, CachePWM: guardian.CachePWM,
	})
	return fc
}
func (c *hardwareCollector) readHardwareIO(site *config.SiteConfig) *model.HardwareIOTelemetry {
	return c.ReadHardwareIO(site)
}
func NewPortHistoryStore(d string) *PortHistoryStore {
	s := hw.NewPortHistoryStore(d)
	return &PortHistoryStore{s, s.Corrupt()}
}
func NewRadioHistoryStore(d string) *RadioHistoryStore {
	return &RadioHistoryStore{hw.NewRadioHistoryStore(d)}
}
func (s *RadioHistoryStore) Record(now time.Time, radios []RadioTelemetry, ap map[string]apClientInfo) {
	cs := make([]hw.RadioClientSample, 0, len(ap))
	for _, c := range ap {
		cs = append(cs, hw.RadioClientSample{Ifname: c.Ifname, Band: c.Band, Online: c.Online, SignalDbm: c.SignalDbm, SNR: c.SNR})
	}
	s.RadioHistoryStore.Record(now, radios, cs)
}

type hwBridge struct{ a *Agent }

func (h hwBridge) hwRun(ctx context.Context, c hw.ToolCmd) ([]byte, error) {
	out, err := h.a.toolbox().run(ctx, toolCmd{Class: c.Class, Name: c.Name, Args: c.Args, Timeout: c.Timeout, MaxOut: c.MaxOut})
	return out, hw.MapToolErr(err, errToolBusy, errToolTimeout, errToolUnavailable, errToolOverflow)
}
func (h hwBridge) registerBluetooth(mux *http.ServeMux) {
	h.a.sub.bluetooth.inner.RegisterRoutes(mux, hw.BluetoothDeps{
		Ctx:           func() context.Context { return h.a.life.ctx },
		StartWorker:   h.a.startWorker,
		Run:           h.hwRun,
		SSHArgs:       primaryAPArgs,
		AliasPath:     func() string { return h.a.sub.bluetooth.aliasPath },
		HADir:         func() string { return h.a.sub.bluetooth.haDir },
		ObserveStatus: func(ok bool) { h.a.sub.bluetooth.failures.observe(h.a.sub.notify, "bluetooth", "蓝牙网关", ok) },
	})
}
func (c *usageCache) get(k string) (usageResult, bool) { return c.inner.GetAt(c.path, k, &c.corrupt) }
func (c *usageCache) put(k string, r usageResult) error {
	return c.inner.Save(c.path, k, r, &c.corrupt)
}
func (h hwBridge) handleSmart(w http.ResponseWriter, r *http.Request) {
	handleGET(w, r, func() {
		hw.HandleSmart(w, r, hw.SmartDeps{
			Cache:           &h.a.toolbox().smart,
			Devices:         hw.SmartDevices(h.a.siteConfig()),
			SpinKey:         hw.SmartSpinKey(h.a.siteConfig()),
			ProbeSlot:       h.a.toolbox().probeSlot,
			Run:             h.hwRun,
			ObserveSATAHeat: func(v float64) { h.a.cache.sataHeat.observe(h.a.sub.notify, "SATA", v) },
		})
	})
}
func (h hwBridge) handleUsage(w http.ResponseWriter, r *http.Request) {
	t := h.a.toolbox()
	hw.HandleUsage(w, r, hw.UsageDeps{
		GetCached: t.usage.get, PutCached: t.usage.put, ScanSlot: t.scanSlot, Run: h.hwRun, Confirmed: h.a.confirmed, ErrorCode: apiErrorCodeForStatus, MarkOwn: t.wake.markOwn, EndOwn: t.wake.endOwn,
		ResolvePath: func(id, rel string) (bool, string, string, int, string) {
			rt, b, tgt, _, st, msg := resolveSafeDrivePath(id, rel)
			return rt.requireMount, b, tgt, st, msg
		},
		MarkSATAActive: func() {
			h.a.cache.mu.Lock()
			h.a.cache.sataState, h.a.cache.sataLastIO = "active", time.Now()
			h.a.cache.mu.Unlock()
		},
		RecordAudit: func(cat, lvl, sum string, f map[string]string) { h.a.recordAudit(cat, lvl, sum, f) },
	})
}
func (w *wakeTracer) m() hw.WakeMirror {
	return hw.WakeMirror{Mu: &w.mu, StatPath: w.statPath, ProcRoot: w.procRoot, Mount: w.mount, Prev: &w.prev, HavePrev: &w.havePrev, Awake: &w.awake, Inferred: &w.inferred, LastIO: &w.lastIO, QuietFrom: &w.quietFrom, OwnReason: &w.ownReason, OwnUntil: &w.ownUntil}
}
func (w *wakeTracer) markOwn(r string, d time.Duration)          { w.inner.RunMarkOwn(w.m(), r, d) }
func (w *wakeTracer) endOwn(r string, ok bool)                   { w.inner.RunEndOwn(w.m(), r, ok) }
func (w *wakeTracer) sample(t time.Time, p string) *hw.WakeEvent { return w.inner.Sample(w.m(), t, p) }
func (h hwBridge) sataPowerLocked() string {
	h.a.cache.mu.RLock()
	defer h.a.cache.mu.RUnlock()
	return h.a.cache.sataState
}
func (h hwBridge) sampleDiskWake() {
	hw.AuditWakeEvent(h.a.toolbox().wake.sample(time.Now(), h.sataPowerLocked()), h.a.recordAudit)
}
func (h hwBridge) handleDiskWake(w http.ResponseWriter, r *http.Request) {
	handleGET(w, r, func() {
		hw.HandleDiskWakeState(w, r, h.sataPowerLocked, &h.a.toolbox().wake.mu, &h.a.toolbox().wake.inner)
	})
}
func (h hwBridge) sampleDiskIO() (map[string]diskIORate, bool) {
	h.a.cache.mu.Lock()
	defer h.a.cache.mu.Unlock()
	if h.a.cache.diskIORates == nil {
		h.a.cache.diskIORates, h.a.cache.diskIOPrev = map[string]diskIORate{}, map[string]diskIOSample{}
	}
	awake := hw.SampleDiskIO(h.a.siteConfig(), time.Now(), h.a.cache.diskIOPrev, h.a.cache.diskIORates, &h.a.cache.sataState, &h.a.cache.sataLastIO)
	return maps.Clone(h.a.cache.diskIORates), awake
}
func (h hwBridge) readDisks() []DiskTelemetry {
	h.a.cache.mu.RLock()
	st, lastIO, rates := h.a.cache.sataState, h.a.cache.sataLastIO, maps.Clone(h.a.cache.diskIORates)
	h.a.cache.mu.RUnlock()
	return hw.ReadDisks(h.a.siteConfig(), st, lastIO, rates, func(t float64) { h.a.cache.nvmeHeat.observe(h.a.sub.notify, "NVMe", t) })
}
func readSataPowerState() string { return hw.ReadSataPowerState(activeSite()) }

// Docker bridge.
type dockerBridge struct{ a *Agent }

func toDS(stats map[string]dockerStatSample) map[string]dc.StatSample {
	out := make(map[string]dc.StatSample, len(stats))
	for k, v := range stats {
		out[k] = dc.StatSample{CPUPct: v.CPUPct, MemMB: v.MemMB, MemLimitMB: v.MemLimitMB, Name: v.Name, Sampled: v.Sampled, HasNet: v.HasNet, NetRx: v.NetRx, NetTx: v.NetTx}
	}
	return out
}
func (d dockerBridge) dh() *dc.History { return &d.a.toolbox().docker.inner }
func (d dockerBridge) handleCaddyRoutes(w http.ResponseWriter, r *http.Request) {
	handleGET(w, r, func() { dc.HandleCaddyRoutes(w, r, caddyfilePath) })
}
func (d dockerBridge) handleDockerHistory(w http.ResponseWriter, r *http.Request) {
	handleGET(w, r, func() { d.dh().HandleHistoryAt(w, r, d.a.toolbox().docker.path) })
}
func (d dockerBridge) handleDockerInspect(w http.ResponseWriter, r *http.Request) {
	handleGET(w, r, func() { dc.HandleInspect(w, r, d.a.life.dockerClient) })
}
func (d dockerBridge) handleDockerLogStream(w http.ResponseWriter, r *http.Request) {
	handleGET(w, r, func() { dc.HandleLogStream(w, r, d.a.life.dockerClient, d.a.toolbox().logSlots, dockerLogWriteTimeout) })
}
func (d dockerBridge) observeDockerStats(s map[string]dockerStatSample) {
	d.dh().ObserveAndPersistAt(d.a.toolbox().docker.path, time.Now(), toDS(s), d.a.recordAudit)
}
func (d dockerBridge) auditContainerHealth(l []DockerTelemetry) {
	d.dh().AuditContainerHealth(l, d.a.recordAudit)
}
func (d dockerBridge) noteDockerAction(n string) { d.dh().NoteAction(n) }
func (d dockerBridge) dockerActionGuard(r *http.Request, n, act string) (int, string) {
	return dc.ActionGuard(r, n, act, d.a.confirmed)
}
func (d dockerBridge) auditDockerAction(r *http.Request, n, act string, st int) {
	dc.AuditAction(r, n, act, st, d.noteDockerAction, d.a.recordAudit)
}
func (d dockerBridge) readDocker() []DockerTelemetry {
	d.a.cache.mu.RLock()
	s := toDS(d.a.cache.dockerStats)
	d.a.cache.mu.RUnlock()
	return dc.ReadContainers(d.a.life.dockerClient, s)
}
