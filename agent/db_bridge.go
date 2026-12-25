package main

import (
	"homelab-agent/internal/bridge"
	"homelab-agent/internal/store"
	"homelab-agent/internal/traffic"
	"sync"
)

type dbBridge struct{ a *Agent }

func (a *Agent) bh() bridge.Host {
	return bridge.Host{
		DataDir:        a.life.cfg.DataDir,
		DB:             a.sub.db,
		Traffic:        bridge.UnwrapPtr(a.sub.traffic, func(t *TrafficCollector) *traffic.Collector { return t.Collector }),
		Audit:          bridge.UnwrapPtr(a.sub.audit, func(s *ClientAuditStore) *traffic.ClientAuditStore { return s.ClientAuditStore }),
		BaseContext:    a.agentBaseContext,
		SnapshotIPMaps: func() (ms, ms) { return bridge.CloneIPMaps(&a.clients.mu, a.clients.ipToMac, a.clients.macToIPv4) },
		LookupIPToMAC:  func(ip string) string { return bridge.LookupIP(&a.clients.mu, a.clients.ipToMac, ip) },
		SetSparklines: func(sp map[string]store.ClientSparkline) {
			bridge.SetLocked(&a.clients.mu, &a.clients.clientSparklines, sp)
		},
		SetDayDownUp: func(du map[string][2]uint64) {
			bridge.SetLocked(&a.clients.mu, &a.clients.clientDayDownUp, du)
		},
		MigrateAliases: bridge.MigrateAliasesFn(a.sub.db, &a.clients.aliasMu, &a.clients.mu, a.clients.ipToMac, a.clients.macToIPv4, a.clients.aliases, a.clients.clientModels),
		SyncInitialPolicies: bridge.SyncPoliciesFn(
			a.sub.policy6,
			func(p *policy6State) *sync.Mutex { return &p.mu },
			func(p *policy6State) (DeviceControlStore, ZoneFirewallStore) { return p.devStore, p.zoneStore },
			(dbBridge{a}).syncPolicy6ToDB,
		),
		SyncInitialSpeeds: func(cx) {
			bridge.SyncSpeedsIfAny(func() ([]SpeedHistoryItem, error) { return loadSpeedHistoryStrict(a) }, (dbBridge{a}).syncSpeedHistoryToDB)
		},
	}
}
func (b dbBridge) initSQLiteStore(d string)                  { b.a.sub.db = bridge.InitStore(d) }

// syncSpeedsOnBoot mirrors the JSON speed history into SQLite on every start,
// not only during the one-shot legacy migration, so the table converges to the
// same short window the API serves.
func (b dbBridge) syncSpeedsOnBoot() {
	bridge.SyncSpeedsIfAny(func() ([]SpeedHistoryItem, error) { return loadSpeedHistoryStrict(b.a) }, b.syncSpeedHistoryToDB)
}
func (b dbBridge) closeSQLiteStore()                         { bridge.CloseStore(b.a.sub.db) }
func (b dbBridge) hydrateFromSQLite(c cx)                    { bridge.Hydrate(c, b.a.bh()) }
func (b dbBridge) migrateLegacyToSQLite(c cx)                { bridge.MigrateLegacy(c, b.a.bh()) }
func (b dbBridge) refreshClientSparklinesLoop(c cx)          { bridge.RefreshClientSparklinesLoop(c, b.a.bh()) }
func (b dbBridge) registerDBRoutes(m mx)                     { bridge.RegisterRoutes(m, b.a.bh()) }
func (b dbBridge) syncAliasToDB(m, al string)                { bridge.SyncAlias(b.a.bh(), m, al) }
func (b dbBridge) syncSpeedHistoryToDB(l []SpeedHistoryItem) { bridge.SyncSpeedHistory(b.a.bh(), l) }
func (b dbBridge) syncPolicy6ToDB(d DeviceControlStore, z ZoneFirewallStore) {
	bridge.SyncPolicy6(b.a.bh(), d, z)
}
func (b dbBridge) wireSQLiteHooks() {
	bridge.WireAgentHooks(b.a.bh(), b.a.sub.traffic != nil, b.a.sub.audit != nil, func(s func(*TrafficMinuteBucket) error, l func(cx, int64, int64) ([]*HourlyTrafficRollup, error)) {
		b.a.sub.traffic.onSeal, b.a.sub.traffic.hourLoader = s, l
	}, func(e func([]ClientEvent)) { b.a.sub.audit.onEvents = e })
}
