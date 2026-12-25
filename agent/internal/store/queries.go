package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/netip"
	"strings"
	"time"
)

// CanonicalClientKey builds the stable primary key for per-device telemetry:
// uppercase MAC whenever known; "ip:<addr>" only when MAC cannot be resolved.
func CanonicalClientKey(mac, ip string) string {
	m := normMAC(mac)
	if m != "" {
		return m
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}
	return "ip:" + ip
}

// NormalizeFlowHost collapses raw IPv4 literals to /24 and raw IPv6 literals to /48
// to prevent high-cardinality table blowup across 90 days while keeping domains intact.
func NormalizeFlowHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return ""
	}
	// Strip brackets from [ipv6] if present
	raw := strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if addr, err := netip.ParseAddr(raw); err == nil {
		if addr.Is4() {
			p := netip.PrefixFrom(addr, 24).Masked()
			return p.String()
		}
		if addr.Is4In6() {
			p := netip.PrefixFrom(addr.Unmap(), 24).Masked()
			return p.String()
		}
		p := netip.PrefixFrom(addr, 48).Masked()
		return p.String()
	}
	return h
}

func normMAC(mac string) string {
	return strings.ToUpper(strings.TrimSpace(mac))
}

// ==================== 1. Devices (homelab-config.db) ====================

type DeviceRecord struct {
	MAC        string `json:"mac"`
	Kind       string `json:"kind"` // "lan" | "bluetooth"
	Alias      string `json:"alias"`
	Model      string `json:"model"`
	Role       string `json:"role"`
	FirstSeen  int64  `json:"firstSeen"`
	LastSeen   int64  `json:"lastSeen"`
	LastIP     string `json:"lastIp"`
	LastUplink string `json:"lastUplink"`
	LastSSID   string `json:"lastSsid"`
	LastBand   string `json:"lastBand"`
	MetaJSON   string `json:"metaJson,omitempty"`
	UpdatedAt  int64  `json:"updatedAt"`
}

func (s *Store) UpsertDevice(ctx context.Context, d DeviceRecord) error {
	if s == nil || s.config == nil {
		return nil
	}
	mac := normMAC(d.MAC)
	if mac == "" {
		return nil
	}
	if d.Kind == "" {
		d.Kind = "lan"
	}
	if d.UpdatedAt == 0 {
		d.UpdatedAt = time.Now().Unix()
	}
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO devices(mac, kind, alias, model, role, first_seen, last_seen, last_ip, last_uplink, last_ssid, last_band, meta_json, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(mac) DO UPDATE SET
				kind        = CASE WHEN excluded.kind != '' THEN excluded.kind ELSE devices.kind END,
				alias       = CASE WHEN excluded.alias != '' THEN excluded.alias ELSE devices.alias END,
				model       = CASE WHEN excluded.model != '' THEN excluded.model ELSE devices.model END,
				role        = CASE WHEN excluded.role != '' THEN excluded.role ELSE devices.role END,
				first_seen  = CASE WHEN devices.first_seen > 0 AND excluded.first_seen > 0 THEN MIN(devices.first_seen, excluded.first_seen)
				                   WHEN devices.first_seen > 0 THEN devices.first_seen ELSE excluded.first_seen END,
				last_seen   = MAX(devices.last_seen, excluded.last_seen),
				last_ip     = CASE WHEN excluded.last_ip != '' THEN excluded.last_ip ELSE devices.last_ip END,
				last_uplink = CASE WHEN excluded.last_uplink != '' THEN excluded.last_uplink ELSE devices.last_uplink END,
				last_ssid   = CASE WHEN excluded.last_ssid != '' THEN excluded.last_ssid ELSE devices.last_ssid END,
				last_band   = CASE WHEN excluded.last_band != '' THEN excluded.last_band ELSE devices.last_band END,
				meta_json   = CASE WHEN excluded.meta_json != '' THEN excluded.meta_json ELSE devices.meta_json END,
				updated_at  = MAX(devices.updated_at, excluded.updated_at)
		`, mac, d.Kind, d.Alias, d.Model, d.Role, d.FirstSeen, d.LastSeen, d.LastIP, d.LastUplink, d.LastSSID, d.LastBand, d.MetaJSON, d.UpdatedAt)
		return err
	})
}

func (s *Store) SetDeviceAlias(ctx context.Context, mac, kind, alias string) error {
	if s == nil || s.config == nil {
		return nil
	}
	mac = normMAC(mac)
	if mac == "" {
		return nil
	}
	if kind == "" {
		kind = "lan"
	}
	now := time.Now().Unix()
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO devices(mac, kind, alias, updated_at) VALUES(?, ?, ?, ?)
			ON CONFLICT(mac) DO UPDATE SET alias = excluded.alias, updated_at = excluded.updated_at
		`, mac, kind, strings.TrimSpace(alias), now)
		return err
	})
}

// ==================== 2 & 3. Device Policies & Zone Firewall (homelab-config.db) ====================

type PolicyRow struct {
	MAC             string
	Name            string
	IP              string
	DownMbps        int
	UpMbps          int
	ScheduleEnabled bool
	DailyQuotaGB    float64
	OverrideUntil   int64
	Enabled         bool
	PayloadJSON     string
	UpdatedAt       int64
}

func (s *Store) ReplaceDevicePolicies(ctx context.Context, rows []PolicyRow) error {
	if s == nil || s.config == nil {
		return nil
	}
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM device_policies`); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO device_policies(mac, name, ip, down_mbps, up_mbps, schedule_enabled, daily_quota_gb, override_until, enabled, payload_json, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range rows {
			sched, en := 0, 0
			if r.ScheduleEnabled {
				sched = 1
			}
			if r.Enabled {
				en = 1
			}
			if _, err := stmt.ExecContext(ctx, normMAC(r.MAC), r.Name, r.IP, r.DownMbps, r.UpMbps, sched, r.DailyQuotaGB, r.OverrideUntil, en, r.PayloadJSON, r.UpdatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

type ZoneRuleRow struct {
	ID          string
	SrcZone     string
	DstZone     string
	Action      string
	Enabled     bool
	Builtin     bool
	SortOrder   int
	PayloadJSON string
	UpdatedAt   int64
}

func (s *Store) ReplaceZoneRules(ctx context.Context, rules []ZoneRuleRow) error {
	if s == nil || s.config == nil {
		return nil
	}
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM zone_firewall_rules`); err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO zone_firewall_rules(id, src_zone, dst_zone, action, enabled, builtin, sort_order, payload_json, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, r := range rules {
			en, bi := 0, 0
			if r.Enabled {
				en = 1
			}
			if r.Builtin {
				bi = 1
			}
			if _, err := stmt.ExecContext(ctx, r.ID, r.SrcZone, r.DstZone, r.Action, en, bi, r.SortOrder, r.PayloadJSON, r.UpdatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// ==================== 11. Speedtests (homelab-config.db) ====================

type SpeedtestRow struct {
	ID          string
	TsMs        int64
	Mode        string
	Target      string
	DownMbps    float64
	UpMbps      float64
	PingMs      float64
	JitterMs    float64
	PayloadJSON string
}

func (s *Store) UpsertSpeedtestsBatch(ctx context.Context, items []SpeedtestRow) error {
	if s == nil || s.config == nil || len(items) == 0 {
		return nil
	}
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO speedtests(id, ts_ms, mode, target, down_mbps, up_mbps, ping_ms, jitter_ms, payload_json)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				ts_ms = excluded.ts_ms,
				mode = excluded.mode,
				target = excluded.target,
				down_mbps = excluded.down_mbps,
				up_mbps = excluded.up_mbps,
				ping_ms = excluded.ping_ms,
				jitter_ms = excluded.jitter_ms,
				payload_json = excluded.payload_json
		`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, it := range items {
			if it.ID == "" {
				continue
			}
			if _, err := stmt.ExecContext(ctx, it.ID, it.TsMs, it.Mode, it.Target, it.DownMbps, it.UpMbps, it.PingMs, it.JitterMs, it.PayloadJSON); err != nil {
				return err
			}
		}
		return nil
	})
}

// PruneSpeedtests keeps the table mirroring the on-disk history: every row whose
// id is not in keep is dropped, so the history window stays bounded there too.
func (s *Store) PruneSpeedtests(ctx context.Context, keepIDs []string) error {
	if s == nil || s.config == nil {
		return nil
	}
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		if len(keepIDs) == 0 {
			_, err := tx.ExecContext(ctx, `DELETE FROM speedtests`)
			return err
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(keepIDs)), ",")
		args := make([]any, len(keepIDs))
		for i, id := range keepIDs {
			args[i] = id
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM speedtests WHERE id NOT IN (`+ph+`)`, args...)
		return err
	})
}

// ==================== 12. Settings & TTL KV (homelab-config.db) ====================

func (s *Store) SetKV(ctx context.Context, key string, val any, ttl time.Duration) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	return s.SetKVRaw(ctx, key, string(raw), ttl)
}

func (s *Store) SetKVRaw(ctx context.Context, key, rawJSON string, ttl time.Duration) error {
	if s == nil || s.config == nil || key == "" {
		return nil
	}
	now := time.Now().Unix()
	var exp sql.NullInt64
	if ttl != 0 {
		exp = sql.NullInt64{Int64: now + int64(ttl.Seconds()), Valid: true}
	}
	return s.config.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO settings_kv(key, value_json, updated_at, expires_at)
			VALUES(?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET
				value_json = excluded.value_json,
				updated_at = excluded.updated_at,
				expires_at = excluded.expires_at
		`, key, rawJSON, now, exp)
		return err
	})
}

func (s *Store) GetKVRaw(ctx context.Context, key string) (string, bool, error) {
	if s == nil || s.config == nil || s.config.readDB == nil || key == "" {
		return "", false, nil
	}
	var (
		val string
		exp sql.NullInt64
	)
	err := s.config.readDB.QueryRowContext(ctx, `SELECT value_json, expires_at FROM settings_kv WHERE key = ?`, key).Scan(&val, &exp)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if exp.Valid && exp.Int64 <= time.Now().Unix() {
		return "", false, nil
	}
	return val, true, nil
}

func (s *Store) GetKV(ctx context.Context, key string, dst any) (bool, error) {
	raw, ok, err := s.GetKVRaw(ctx, key)
	if err != nil || !ok {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}
