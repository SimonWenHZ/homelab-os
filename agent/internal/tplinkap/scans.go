package tplinkap

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Bands the neighbour sweep can ask the web UI about.
const (
	Band24 = "2.4g"
	Band5  = "5g"
)

// scanStartAction maps a band to the "do" action that starts a neighbour sweep.
// The firmware answers error_code 0 for actions it silently ignores, so a sweep
// is only ever confirmed by reading the table afterwards.
var scanStartAction = map[string]string{
	Band24: "scan_start_2g",
	Band5:  "scan_start_5g",
}

// wirelessHostName maps a band to the configured-radio record.
var wirelessHostName = map[string]string{
	Band24: "wlan_host_2g",
	Band5:  "wlan_host_5g",
}

// scanTableName maps a band to the sweep result table.
var scanTableName = map[string]string{
	Band24: "wlan_scan_2g",
	Band5:  "wlan_scan_5g",
}

// WirelessHost is one configured radio, as reported by wlan_host_2g / wlan_host_5g.
type WirelessHost struct {
	Band    string
	SSID    string
	Channel int  // configured channel; 0 when the UI is set to "auto"
	Auto    bool // the firmware reports no operating channel
}

// Neighbor is one access point seen during a sweep.
//
// Strength is the firmware's own 0..100 relative reading, NOT dBm. The web UI
// exposes no dBm for scanned APs on this platform, and the two candidate
// conversions (signal-quality percentage and offset-from--100) disagree by
// roughly 19 dB, so nothing here is labelled dBm.
type Neighbor struct {
	BSSID      string
	SSID       string
	Channel    int
	Strength   int
	Encryption string
}

// withSession runs one authenticated request, logging in again when the
// firmware reports the session as gone. The client mutex covers only the
// requests themselves so a settling sweep never blocks the station poll for
// longer than one round trip.
func (c *Client) withSession(ctx context.Context, fn func(stok string) (map[string]json.RawMessage, int, error)) (map[string]json.RawMessage, int, error) {
	if c.host == "" || c.password == "" {
		return nil, 0, ErrNotConfigured
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.backoffUntil) {
		return nil, 0, ErrAuthBackoff
	}
	if c.stok == "" {
		if err := c.loginLocked(ctx); err != nil {
			return nil, 0, err
		}
	}
	obj, code, err := fn(c.stok)
	if err != nil {
		c.stok = ""
		return nil, 0, err
	}
	if code != codeInvalidStok && code != codeInvalidMethod {
		return obj, code, nil
	}
	c.stok = ""
	if err := c.loginLocked(ctx); err != nil {
		return nil, 0, err
	}
	return fn(c.stok)
}

func (c *Client) dsRequest(ctx context.Context, stok string, body map[string]any) (map[string]json.RawMessage, int, error) {
	obj, err := c.post(ctx, "/stok="+stok+"/ds", body)
	if err != nil {
		return nil, 0, err
	}
	return obj, errorCodeOf(obj), nil
}

// FetchWirelessHost reads the configured radio record for one band.
func (c *Client) FetchWirelessHost(ctx context.Context, band string) (WirelessHost, error) {
	name, ok := wirelessHostName[band]
	if !ok {
		return WirelessHost{}, fmt.Errorf("tplink ap: unknown band %q", band)
	}
	obj, code, err := c.withSession(ctx, func(stok string) (map[string]json.RawMessage, int, error) {
		return c.dsRequest(ctx, stok, map[string]any{
			"method":   "get",
			"wireless": map[string]any{"name": []string{name}},
		})
	})
	if err != nil {
		return WirelessHost{}, err
	}
	if code != codeOK {
		return WirelessHost{}, fmt.Errorf("tplink ap: %s rejected with error_code %d", name, code)
	}
	host, ok := parseWirelessHost(obj["wireless"], name)
	if !ok {
		return WirelessHost{}, fmt.Errorf("tplink ap: %s payload is missing the radio record", name)
	}
	host.Band = band
	return host, nil
}

// parseWirelessHost pulls one radio record out of a wireless response.
func parseWirelessHost(raw json.RawMessage, name string) (WirelessHost, bool) {
	body, ok := payloadOf(raw, name)
	if !ok {
		return WirelessHost{}, false
	}
	var wire struct {
		SSID    flexValue `json:"ssid"`
		Channel flexValue `json:"channel"`
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return WirelessHost{}, false
	}
	ch := wire.Channel.Int()
	return WirelessHost{
		SSID:    decodeHostname(string(wire.SSID)),
		Channel: ch,
		Auto:    ch == 0,
	}, true
}

// ScanNeighbors starts one sweep and merges every table read taken while the
// radio settles. A single read can cover only part of the channel list, so the
// caller gets the union of all rounds keyed by BSSID, keeping the strongest
// reading for each. The last transport error is returned alongside whatever was
// collected, so a broken interface is never reported as an empty air.
func (c *Client) ScanNeighbors(ctx context.Context, band string, rounds int, settle, interval time.Duration) ([]Neighbor, error) {
	action, ok := scanStartAction[band]
	if !ok {
		return nil, fmt.Errorf("tplink ap: unknown band %q", band)
	}
	table, ok := scanTableName[band]
	if !ok {
		return nil, fmt.Errorf("tplink ap: unknown band %q", band)
	}
	if rounds < 1 {
		rounds = 1
	}
	if _, _, err := c.withSession(ctx, func(stok string) (map[string]json.RawMessage, int, error) {
		return c.dsRequest(ctx, stok, map[string]any{
			"method":   "do",
			"wireless": map[string]any{action: map[string]any{}},
		})
	}); err != nil {
		return nil, err
	}

	merged := make(map[string]Neighbor)
	var lastErr error
	for i := 0; i < rounds; i++ {
		wait := interval
		if i == 0 {
			wait = settle
		}
		if err := sleepCtx(ctx, wait); err != nil {
			return mergeNeighbors(merged), err
		}
		obj, code, err := c.withSession(ctx, func(stok string) (map[string]json.RawMessage, int, error) {
			return c.dsRequest(ctx, stok, map[string]any{
				"method":   "get",
				"wireless": map[string]any{"table": table},
			})
		})
		if err != nil {
			lastErr = err
			continue
		}
		if code != codeOK {
			lastErr = fmt.Errorf("tplink ap: %s rejected with error_code %d", table, code)
			continue
		}
		rows, err := parseScanTable(obj["wireless"], table)
		if err != nil {
			lastErr = err
			continue
		}
		for _, n := range rows {
			if cur, ok := merged[n.BSSID]; !ok || n.Strength > cur.Strength {
				merged[n.BSSID] = n
			}
		}
	}
	return mergeNeighbors(merged), lastErr
}

// parseScanTable reads the wlan_scan_* payload: an array of single-key objects,
// each keyed by ap_N and holding one neighbour record.
func parseScanTable(raw json.RawMessage, table string) ([]Neighbor, error) {
	body, ok := payloadOf(raw, table)
	if !ok {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("tplink ap: %s is not a list: %w", table, err)
	}
	out := make([]Neighbor, 0, len(rows))
	for _, row := range rows {
		var wrapper map[string]json.RawMessage
		if err := json.Unmarshal(row, &wrapper); err != nil {
			continue
		}
		body := wrapper
		if _, flat := wrapper["bssid"]; !flat {
			for _, v := range wrapper {
				if len(v) == 0 || v[0] != '{' {
					continue
				}
				var inner map[string]json.RawMessage
				if err := json.Unmarshal(v, &inner); err == nil {
					body = inner
				}
				break
			}
		}
		var wire scanWire
		if err := json.Unmarshal(marshalObject(body), &wire); err != nil {
			continue
		}
		bssid := normalizeMAC(string(wire.BSSID))
		if bssid == "" {
			bssid = string(wire.BSSID)
		}
		if bssid == "" {
			continue
		}
		strength := wire.RSSI.Int()
		if strength < 0 {
			strength = 0
		}
		if strength > 100 {
			strength = 100
		}
		ch := wire.Channel.Int()
		if ch <= 0 || ch > 196 {
			ch = 0
		}
		ssid := decodeHostname(string(wire.SSID))
		if ssid == "" {
			ssid = "隐藏网络"
		}
		out = append(out, Neighbor{
			BSSID:      bssid,
			SSID:       ssid,
			Channel:    ch,
			Strength:   strength,
			Encryption: string(wire.Encryption),
		})
	}
	return out, nil
}

type scanWire struct {
	BSSID      flexValue `json:"bssid"`
	SSID       flexValue `json:"ssid"`
	RSSI       flexValue `json:"rssi"`
	Channel    flexValue `json:"channel"`
	Encryption flexValue `json:"encryption"`
}

// payloadOf digs the value stored under key out of a module payload. It accepts
// both {"<key>":...} and {"<key>":{"<key>":...}} layouts, because the nesting
// differs between firmware builds.
func payloadOf(raw json.RawMessage, key string) (json.RawMessage, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, false
	}
	body, ok := root[key]
	if !ok || len(body) == 0 {
		return nil, false
	}
	if body[0] == '{' {
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(body, &inner); err == nil {
			if deeper, ok := inner[key]; ok && len(deeper) > 0 {
				return deeper, true
			}
		}
	}
	return body, true
}

// mergeNeighbors flattens the BSSID map into a stable, strongest-first slice.
func mergeNeighbors(merged map[string]Neighbor) []Neighbor {
	out := make([]Neighbor, 0, len(merged))
	for _, n := range merged {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Strength != out[j].Strength {
			return out[i].Strength > out[j].Strength
		}
		if out[i].Channel != out[j].Channel {
			return out[i].Channel < out[j].Channel
		}
		return out[i].BSSID < out[j].BSSID
	})
	return out
}

func marshalObject(m map[string]json.RawMessage) []byte {
	if m == nil {
		return []byte("null")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return []byte("null")
	}
	return b
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
