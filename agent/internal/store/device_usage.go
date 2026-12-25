package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// DeviceDayBytes uses only sealed minutes from the current local day. Rollups
// duplicate those minutes. An IP without a MAC is never charged to a later tenant.
func (s *Store) DeviceDayBytes(ctx context.Context, now time.Time, macs []string) (map[string]int64, error) {
	result := make(map[string]int64, len(macs))
	if len(macs) == 0 {
		return result, nil
	}
	if s == nil || s.metrics == nil || s.metrics.readDB == nil {
		return nil, errors.New("流量库不可用")
	}
	args := []any{localMidnight(now, now.Location()).Unix(), now.Truncate(time.Minute).Unix()}
	for _, mac := range macs {
		key := normMAC(mac)
		if key == "" {
			return nil, errors.New("无效的设备标识")
		}
		args = append(args, key)
		result[key] = 0
	}
	rows, err := s.metrics.readDB.QueryContext(ctx, `
 SELECT client_key, SUM(proxy_down+proxy_up+direct_down+direct_up)
 FROM client_traffic_series WHERE granularity=60 AND ts>=? AND ts<?
 AND client_key IN (?`+strings.Repeat(",?", len(macs)-1)+`) GROUP BY client_key`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		result[key] = n
	}
	return result, rows.Err()
}

// ClientDayDownUp sums today's sealed minutes per canonical client key, split by
// direction. Wired clients have no AP counter, so this is where their cumulative
// figure comes from.
func (s *Store) ClientDayDownUp(ctx context.Context, now time.Time) (map[string][2]uint64, error) {
	out := make(map[string][2]uint64)
	if s == nil || s.metrics == nil || s.metrics.readDB == nil {
		return out, errors.New("流量库不可用")
	}
	rows, err := s.metrics.readDB.QueryContext(ctx, `
 SELECT client_key, SUM(proxy_down+direct_down), SUM(proxy_up+direct_up)
 FROM client_traffic_series WHERE granularity=60 AND ts>=? AND ts<?
 GROUP BY client_key`, localMidnight(now, now.Location()).Unix(), now.Truncate(time.Minute).Unix())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var down, up int64
		if err := rows.Scan(&key, &down, &up); err != nil {
			return out, err
		}
		if key == "" {
			continue
		}
		out[key] = [2]uint64{clampNonNeg(down), clampNonNeg(up)}
	}
	return out, rows.Err()
}

func clampNonNeg(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}
