package tplinkap

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Host is one row of the router's online_host table, the only station table the
// TL-XDR / EasyMesh web UI exposes without SSH.
type Host struct {
	MAC       string // normalized, lowercase colon form
	ParentMAC string // mesh node the station is associated with, normalized
	IP        string
	Hostname  string // URL-decoded self-reported name, may be empty
	SSID      string
	RSSIDbm   int    // negative dBm; 0 for wired stations
	Wireless  bool   // type field: 1 wireless, 0 wired
	Band      string // "2.4g" or "5g" for wireless stations, "" when unknown
	Mesh      bool   // is_mesh
	Current   bool   // is_cur_host
	UptimeSec int64  // connect_time, seconds
}

// flexValue accepts the scalar shapes TP-Link uses interchangeably: quoted
// strings, bare numbers, and booleans (encrypted flag "1"/"0").
type flexValue string

func (f *flexValue) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = flexValue(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err == nil {
		*f = flexValue(n.String())
		return nil
	}
	var bo bool
	if err := json.Unmarshal(b, &bo); err == nil {
		if bo {
			*f = "1"
		} else {
			*f = "0"
		}
		return nil
	}
	return fmt.Errorf("tplink ap: unexpected JSON scalar %s", string(b))
}

func (f flexValue) Int() int {
	v, err := strconv.Atoi(strings.TrimSpace(string(f)))
	if err != nil {
		return 0
	}
	return v
}

type hostWire struct {
	MAC         flexValue `json:"mac"`
	ParentMAC   flexValue `json:"parent_mac"`
	IP          flexValue `json:"ip"`
	Hostname    flexValue `json:"hostname"`
	SSID        flexValue `json:"ssid"`
	RSSI        flexValue `json:"rssi"`
	Type        flexValue `json:"type"`
	WifiMode    flexValue `json:"wifi_mode"`
	IsMesh      flexValue `json:"is_mesh"`
	IsCurHost   flexValue `json:"is_cur_host"`
	ConnectTime flexValue `json:"connect_time"`
}

// normalizeMAC returns the canonical colon-separated upper-case form, or "" when
// the input is not a usable unicast station MAC.
func normalizeMAC(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(raw, "-", ":")))
	if len(s) != 17 {
		return ""
	}
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return ""
	}
	if hw[0]&0x01 != 0 { // multicast and broadcast are never stations
		return ""
	}
	if hw[0]|hw[1]|hw[2]|hw[3]|hw[4]|hw[5] == 0 {
		return ""
	}
	return s
}

// decodeHostname undoes the percent-encoding the firmware applies to hostnames
// ("Mac%2Dmini"). Plain names pass through unchanged.
func decodeHostname(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.Contains(s, "%") {
		return s
	}
	if out, err := url.PathUnescape(s); err == nil {
		return out
	}
	if out, err := url.QueryUnescape(s); err == nil {
		return out
	}
	return s
}

func bandFromWirelessMode(mode int) string {
	switch mode {
	case 0:
		return "2.4g"
	case 1:
		return "5g"
	default:
		return ""
	}
}

// hostFromWire converts one table row. parentMAC is the wrapper key, used when
// the row itself carries no mac field.
func hostFromWire(w hostWire, parentKey string) (Host, bool) {
	mac := normalizeMAC(string(w.MAC))
	if mac == "" {
		mac = normalizeMAC(parentKey)
	}
	if mac == "" {
		return Host{}, false
	}
	h := Host{
		MAC:       mac,
		ParentMAC: normalizeMAC(string(w.ParentMAC)),
		IP:        strings.TrimSpace(string(w.IP)),
		Hostname:  decodeHostname(string(w.Hostname)),
		SSID:      strings.TrimSpace(string(w.SSID)),
		RSSIDbm:   w.RSSI.Int(),
		Wireless:  w.Type.Int() == 1,
		Mesh:      w.IsMesh.Int() == 1,
		Current:   w.IsCurHost.Int() == 1,
		UptimeSec: int64(w.ConnectTime.Int()),
	}
	if h.Wireless {
		h.Band = bandFromWirelessMode(w.WifiMode.Int())
	} else {
		h.SSID = ""
		h.RSSIDbm = 0
	}
	return h, true
}

// parseOnlineHosts reads the online_host payload: an array of single-key
// objects keyed by the station MAC, each holding the station record.
func parseOnlineHosts(raw json.RawMessage) ([]Host, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("tplink ap: online_host is not a list: %w", err)
	}
	hosts := make([]Host, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		var wrapper map[string]json.RawMessage
		if err := json.Unmarshal(row, &wrapper); err != nil {
			return nil, fmt.Errorf("tplink ap: online_host row is not an object: %w", err)
		}
		body, key := pickHostBody(wrapper)
		if len(body) == 0 {
			continue
		}
		var w hostWire
		if err := json.Unmarshal(body, &w); err != nil {
			return nil, fmt.Errorf("tplink ap: online_host row fields: %w", err)
		}
		h, ok := hostFromWire(w, key)
		if !ok || seen[h.MAC] {
			continue
		}
		seen[h.MAC] = true
		hosts = append(hosts, h)
	}
	return hosts, nil
}

// pickHostBody returns the record object of a wrapper row and, when the wrapper
// key is a MAC, that key. Rows that are already flat are returned as-is.
func pickHostBody(wrapper map[string]json.RawMessage) (json.RawMessage, string) {
	if _, flat := wrapper["mac"]; flat {
		body, err := json.Marshal(wrapper)
		if err != nil {
			return nil, ""
		}
		return body, ""
	}
	for key, val := range wrapper {
		if len(val) == 0 || val[0] != '{' {
			continue
		}
		return val, key
	}
	return nil, ""
}
