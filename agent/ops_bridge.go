package main

import (
	"bytes"
	"context"
	"homelab-agent/internal/guardian"
	"homelab-agent/internal/ops"
	"homelab-agent/internal/safeops"
	"homelab-agent/internal/sysx"
	"homelab-agent/internal/traffic"
	"io"
	"maps"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const auditQueueSize, auditRingSize, auditKeepDays, confirmTTL, confirmMinAge, confirmCapacity, captureMaxBytes, conntrackMaxLines, conntrackKeepBytes, snapshotDirName, snapshotKeep, redacted, sqmOff, sqmUpload, sqmBoth, sqmManagedSection = ops.AuditQueueSize, ops.AuditRingSize, ops.AuditKeepDays, ops.ConfirmTTL, ops.ConfirmMinAge, ops.ConfirmCapacity, ops.CaptureMaxBytes, ops.ConntrackMaxLines, ops.ConntrackKeepBytes, ops.SnapshotDirName, ops.SnapshotKeep, ops.Redacted, ops.SQMOff, ops.SQMUpload, ops.SQMBoth, ops.SQMManagedSection

var (
	auditLevels, auditCategoryName, snapshotID, captureTemplates, mdnsArgs, errToolTimeout, errToolBusy, errToolOverflow, errToolUnavailable, auditDay, randomHex, notifyDialControl, readSnapshot, listSnapshots, diffLines, redactConfig                              = ops.AuditLevels, ops.AuditCategoryName, ops.SnapshotID, ops.CaptureTemplates, ops.MDNSArgs, ops.ErrToolTimeout, ops.ErrToolBusy, ops.ErrToolOverflow, ops.ErrToolUnavailable, ops.AuditDay, ops.RandomHex, ops.NotifyDialControl, ops.ReadSnapshot, ops.ListSnapshots, ops.DiffLines, ops.RedactConfig
	parseSQMMode, sqmServicePlan, sqmOps, parseTCQdisc, regexpIface, captureArgs, trimPcap, trySlot, busy, cronCreateTarget, isValidCronCreateTarget, driveDeleteTarget, snapshotResources, captureWanDevice, conntrackPathForTools, localAddrsForTools, prepareToolJob = ops.ParseSQMMode, ops.SQMServicePlan, ops.SQMOps, ops.ParseTCQdisc, ops.RegexpIface, ops.CaptureArgs, ops.TrimPcap, ops.TrySlot, ops.WriteBusy, ops.CronCreateTarget, ops.IsValidCronCreateTarget, ops.DriveDeleteTarget, ops.DefaultSnapshotResources(caddyfilePath), detectWanL3Device, defaultConntrackPath, ops.LocalAddrs, sysx.PrepareToolJob
	configInstalledRouter, configStoreFactory, configGuardianAlive, configGuardianReload, configGuardianVerify, configVerifyTimeout, configVerifyTick, configUCIExecRun, configUCIExecOutput                                                                            = func() bool { return installedRouter }, func() *safeops.Store { return safeops.Installed(guardian.Restore) }, guardian.Alive, guardian.Reload, guardian.Verified, 5 * time.Second, 150 * time.Millisecond, func(c cx, a ...string) error { return sysx.Command(c, "uci", a...).Run() }, func(c cx, a ...string) ([]byte, error) { return sysx.Command(c, "uci", a...).Output() }
)

type (
	rw               = http.ResponseWriter
	rq               = *http.Request
	hh               = http.Handler
	mx               = *http.ServeMux
	cx               = context.Context
	hr               = *http.Response
	ms               = map[string]string
	du               = time.Duration
	tm               = time.Time
	fsk              = ops.FailureStreak
	rd               = io.Reader
	svc              = safeops.Service
	AuditEvent       = ops.AuditEvent
	auditQuery       = ops.AuditQuery
	auditPage        = ops.AuditPage
	snapshotResource = ops.SnapshotResource
	configSnapshot   = ops.ConfigSnapshot
	toolCmd          = ops.ToolCmd
	toolExecFn       = ops.ToolExecFn
	notifier         struct{ *ops.Notifier }
	diskHeat         ops.DiskHeat
	failureStreak    ops.FailureStreak
	auditLog         struct {
		*ops.AuditLog
		dir             string
		queue           chan AuditEvent
		started         *sync.Once
		stopped         chan struct{}
		dropped, failed *atomic.Uint64
		now             func() tm
		mu              *sync.Mutex
		ring            []AuditEvent
	}
	confirmItem struct {
		op, target, client string
		issued             tm
	}
	confirmStore struct {
		mu    sync.Mutex
		items map[string]confirmItem
		core  ops.ConfirmStore
	}
	captureStore struct {
		ops.CaptureStore
		id    string
		data  []byte
		timer *time.Timer
	}
	conntrackSnapshot struct {
		*ops.ConntrackSnapshot
		partial bool
		data    []byte
		offsets []uint32
	}
	cappedBuffer struct {
		buf      bytes.Buffer
		max      int
		overflow bool
		stop     func()
	}
	toolsState struct {
		once                                                                                                sync.Once
		audit                                                                                               *auditLog
		confirm                                                                                             confirmStore
		run                                                                                                 toolExecFn
		readLeases                                                                                          func(string) ([]byte, error)
		inventorySlot, logSlots, conntrackSlot, captureSlot, traceSlot, probeSlot, scanSlot, auditReadSlots chan struct{}
		conntrack                                                                                           atomic.Pointer[conntrackSnapshot]
		ctCache                                                                                             atomic.Pointer[ops.ConntrackSnapshot]
		docker                                                                                              dockerHistory
		wake                                                                                                wakeTracer
		usage                                                                                               usageCache
		smart                                                                                               smartCache
		capture                                                                                             captureStore
		snapMu                                                                                              sync.Mutex
		safeops                                                                                             safeopsWatch
	}
)

func un(n *notifier) *ops.Notifier {
	return ops.UnwrapOrNil(n, func(x *notifier) *ops.Notifier { return x.Notifier })
}
func (b *cappedBuffer) Write(p []byte) (int, error) {
	return ops.CW(&b.buf, b.max, &b.overflow, b.stop, p)
}
func notifyPath(d string) string                                  { return ops.NotifyPath(d, installedRouter, onSpinningDisk) }
func newNotifier(p string) *notifier                              { return &notifier{ops.NewNotifier(p)} }
func (n *notifier) run(c cx)                                      { un(n).Run(c) }
func (n *notifier) publish(k, key, l, al string) bool             { return un(n).Publish(k, key, l, al) }
func (h *diskHeat) observe(n *notifier, a string, t float64)      { (*ops.DiskHeat)(h).Observe(un(n), a, t) }
func (f *failureStreak) observe(n *notifier, k, a string, o bool) { (*fsk)(f).Observe(un(n), k, a, o) }

type opsBridge struct{ a *Agent }

func (o opsBridge) listenForRestores(p string) {
	ops.ListenForRestores(o.a.life.ctx, p, un(o.a.sub.notify))
}

// onSpinningDisk decides whether path lives on a spinning disk. A secondary
// mount configured in site.json still wins, because that is an explicit
// statement by the operator. Otherwise the kernel's own answer for the backing
// block device decides: a SATA SSD reports queue/rotational=0 and must not be
// treated as a platter just because its drive root is labelled "sata", which
// used to disable snapshots, the audit log and health history on an all-SSD
// machine. When the backing device cannot be resolved the label heuristic is
// the fallback.
func onSpinningDisk(p string) bool {
	if ops.OnSpinningDisk(p, activeSite(), nil) {
		return true
	}
	if rot, known := ops.RotationalBehind(p); known {
		return rot
	}
	return ops.OnSpinningDiskFromRoots(p, activeSite(), allowedDriveRoots, func(r driveFileRoot) string { return ops.IfEq(r.ID, "sata", r.MountPoint) })
}
func dataFile(d, n string) string { return ops.DataFile(d, n, onSpinningDisk) }
func newAuditLog(d string) *auditLog {
	al := ops.NewAuditLog(d, onSpinningDisk)
	l := &auditLog{AuditLog: al, dir: al.Dir, queue: al.Queue, started: &al.Started, stopped: al.Stopped, dropped: &al.Dropped, failed: &al.Failed, now: time.Now, mu: &al.Mu}
	al.Now, al.OnRingChange, al.BeforeRingRead = func() tm { return l.now() }, func() { l.ring = al.Ring }, func() { al.Ring = l.ring }
	return l
}
func (l *auditLog) query(q auditQuery) auditPage { return l.Query(q) }
func (o opsBridge) startAuditWorker() {
	o.a.toolbox().audit.StartWorker(o.a.life.ctx, &o.a.life.workers)
}
func (a *Agent) recordAudit(c, l, s string, f ms) {
	a.toolbox().audit.Record(a.life.ctx, &a.life.workers, c, l, s, f)
}
func (c *confirmStore) issue(op, t, cl string, n tm) (string, bool) {
	return ops.ConfirmIssueMirror(&c.core, &c.mu, &c.items, op, t, cl, n, func(v ops.ConfirmItem) confirmItem { return confirmItem{v.Op, v.Target, v.Client, v.Issued} })
}
func (c *confirmStore) consume(k, op, t, cl string, n tm) bool {
	return ops.ConfirmConsumeMirror(&c.core, &c.mu, c.items, k, op, t, cl, n, func(v confirmItem) tm { return v.issued })
}
func runToolCmd(c cx, cmd toolCmd) ([]byte, error) {
	return ops.RunToolCmd(c, cmd, ops.ToolRunHooks{InstalledRouter: installedRouter, PrepareJob: prepareToolJob, AllowAPLog: ops.AllowAPLogCmd(installedRouter, primaryAPArgs(btTail), btLimit, apSSHKeyPath())})
}
func (a *Agent) toolbox() *toolsState {
	t := &a.sub.tools
	t.once.Do(func() {
		t.audit, t.run, t.readLeases = newAuditLog(a.life.cfg.DataDir), runToolCmd, readRuntimeLeases
		t.inventorySlot, t.logSlots, t.conntrackSlot, t.captureSlot, t.traceSlot, t.probeSlot, t.scanSlot, t.auditReadSlots = ops.NewToolSlots()
		t.capture.SetOnChange(func(id string, b []byte, tm *time.Timer) { t.capture.id, t.capture.data, t.capture.timer = id, b, tm })
		t.docker.path, t.usage.path, t.wake.procRoot = dataFile(a.life.cfg.DataDir, "docker-history.json"), dataFile(a.life.cfg.DataDir, "usage-cache.json"), "/proc"
		t.wake.statPath, t.wake.mount = ops.SecondaryStatPath(a.siteConfig())
	})
	return t
}
func (a *Agent) confirmed(r rq, op, t string) bool {
	return a.toolbox().confirm.consume(r.Header.Get("X-HL-Confirm"), op, t, clientIP(r), time.Now())
}
func cleanUCI(n string) bool { return ops.CleanUCI(n, configUCIExecOutput) }
func stageUCI(c cx, n string, b []byte, o [][]string) ([]byte, error) {
	return ops.StageUCI(c, n, b, o, configUCIExecRun)
}
func (t *toolsState) scanConntrack(c cx, p string, f bool) (*conntrackSnapshot, error) {
	return ops.ScanConntrackWrapped(c, &t.ctCache, &t.conntrack, p, f, func(s *ops.ConntrackSnapshot) *conntrackSnapshot {
		return &conntrackSnapshot{s, s.Partial, s.Data, s.Offsets}
	}, func(w *conntrackSnapshot) *ops.ConntrackSnapshot { return w.ConntrackSnapshot })
}
func (a *Agent) oh() ops.Host {
	t := a.toolbox()
	o := opsBridge{a}
	ar := auditRoutes{a}
	tr := toolsRoutes{a}
	return ops.Host{
		Ctx: a.life.ctx, DataDir: a.life.cfg.DataDir, Installed: installedRouter, Notifier: un(a.sub.notify),
		Resources: snapshotResources, SnapMu: &t.snapMu, NikkiMu: &a.ops.nikkiMu, UCIMu: &a.ops.uciMu,
		StateMu: &a.mihomo.mu, MetaMu: &a.mihomo.mihomoMetaMu,
		Capture: &t.capture.CaptureStore, CaptureSlot: t.captureSlot, CTSlot: t.conntrackSlot,
		TraceSlot: t.traceSlot, ProbeSlot: t.probeSlot, RunTool: t.run,
		WanDev: currentWanDevice, CapWanDev: captureWanDevice, InitdEnabled: readInitdEnabled,
		Confirmed:   a.confirmed,
		RecordAudit: func(c, l, s string, f ms) { a.recordAudit(c, l, s, f) },
		SetOutcome:  setAuditOutcome,
		ScanCT:      ops.ScanConntrackDep(t.scanConntrack, &conntrackPathForTools, func(w *conntrackSnapshot) *ops.ConntrackSnapshot { return w.ConntrackSnapshot }),
		LocalAddrs:  localAddrsForTools,
		Mihomo:      ops.MihomoClientConfig{BaseURL: a.life.cfg.MihomoURL, Secret: a.life.cfg.MihomoSecret, HTTPClient: a.life.httpClient},
		MihomoVer:   &a.mihomo.mihomoVersion, MihomoMode: &a.mihomo.mihomoMode, MihomoPrx: &a.mihomo.mihomoProxies,
		MihomoSel: &a.mihomo.mihomoSelections, MihomoRSS: &a.mihomo.mihomoRSSMB, MihomoAt: &a.mihomo.mihomoMetaTime,
		RuleProvs: &a.mihomo.ruleProvs,
		LatestSum: ops.LatestSummaryFn(a.sub.traffic, func(tc *TrafficCollector) *traffic.LiveMihomoConnSummary { return tc.LatestSummary() }),
		RSSFn:     mihomoRSS, SelFn: groupSelections, SnapDir: o.snapshotDir(), StageFn: o.stageConfig,
		Config: ops.ConfigHooks{
			InstalledRouter: configInstalledRouter, StoreFactory: configStoreFactory,
			GuardianAlive: configGuardianAlive, GuardianReload: configGuardianReload, GuardianVerify: configGuardianVerify,
			UCIExecRun: configUCIExecRun, UCIExecOutput: configUCIExecOutput, VerifyTimeout: configVerifyTimeout, VerifyTick: configVerifyTick,
			RecoverConfig: ar.recoverConfig, SetAuditOutcome: setAuditOutcome,
			WaitMihomoHealthy: o.waitMihomoHealthyDetached, NoteSafeopsPending: tr.noteSafeopsPending,
			AuditSettled: ar.auditSafeopsSettled, ReadNikkiRules: readNikkiCustomRulesWithVersion,
			RefreshSQMState: func() SQMTelemetry {
				s := readSQMConfig()
				a.cache.mu.Lock()
				a.cache.sqmState = s
				a.cache.mu.Unlock()
				return s
			},
			TriggerTelemetry: a.triggerTelemetryRefresh,
			AuditWrites:      ar.auditWrites,
			CtlRestricts:     ctlRestricts,
		},
	}
}
func (a *Agent) ohWithClients() ops.Host {
	h := a.oh()
	a.clients.mu.Lock()
	h.IPToName = maps.Clone(a.clients.ipToName)
	h.IPToMac = maps.Clone(a.clients.ipToMac)
	a.clients.mu.Unlock()
	return h
}
func (o opsBridge) registerNotify(m mx)                            { o.a.oh().RegNotify(m) }
func (o opsBridge) stageConfig(w rw, r rq, ow, n svc, b, f []byte) { o.a.oh().Stage(w, r, ow, n, b, f) }
func (o opsBridge) registerRecovery(m mx)                          { o.a.oh().RegRecovery(m, o.a.oh) }
func (o opsBridge) networkChanges(n hh) hh                         { return o.a.oh().NetChanges(n, o.a.oh) }
func (o opsBridge) snapshotDir() string                            { return dataFile(o.a.life.cfg.DataDir, snapshotDirName) }
func (o opsBridge) handleSnapshots(w rw, r rq)                     { o.a.oh().Snaps(w, r) }
func (o opsBridge) handleSnapshotRestore(w rw, r rq)               { o.a.oh().SnapRestore(w, r) }
func (o opsBridge) handleSQMMode(w rw, r rq)                       { o.a.oh().SQMMode(w, r) }
func (o opsBridge) applySQM(w rw, r rq, m string, d, u int)        { o.a.oh().SQMApply(w, r, m, d, u) }
func (o opsBridge) mihomoReq(m, p string, b rd) (hr, error) {
	return o.a.oh().MReq(o.a.life.ctx, m, p, b)
}
func (o opsBridge) mihomoReqCtx(c cx, m, p string, b rd) (hr, error) {
	return o.a.oh().MReq(c, m, p, b)
}
func (o opsBridge) nikkiPendingRollbackPath() string {
	return ops.NikkiPendingRollbackPath(o.a.life.cfg.DataDir)
}
func (o opsBridge) waitMihomoHealthyDetached(d du) bool { return o.a.oh().MWait(d) }
func (o opsBridge) recoverPendingNikkiRollback()        { o.a.oh().MRecover() }
func (o opsBridge) fetchMihomoRuleProvidersWithErr() ([]MihomoRuleProvider, error) {
	return o.a.oh().MRulesErr()
}
func (o opsBridge) fetchMihomoRuleProviders() []MihomoRuleProvider { return o.a.oh().MRules() }
func (o opsBridge) refreshMihomoMeta(force bool)                   { o.a.oh().MRefresh(force) }
func (o opsBridge) readMihomoCached() MihomoTelemetry              { return o.a.oh().MRead() }
func (o opsBridge) handleConntrack(w rw, r rq)                     { o.a.ohWithClients().CT(w, r) }
func (o opsBridge) handleSambaSessions(w rw, r rq)                 { o.a.ohWithClients().Samba(w, r) }
func (o opsBridge) handleTraceroute(w rw, r rq)                    { o.a.oh().Trace(w, r) }
func (o opsBridge) handleMDNS(w rw, r rq)                          { o.a.ohWithClients().MDNS(w, r) }
func (o opsBridge) handleCapture(w rw, r rq)                       { o.a.ohWithClients().Cap(w, r) }
