package tplinkap

import (
	"encoding/json"
	"testing"
)

// Payload shapes below mirror what a TL-XDR5410 answers on the LAN, with the
// site's own SSIDs and BSSIDs replaced by neutral values.

const wirelessHostAutoJSON = `{
  "wireless": {
    "wlan_host_2g": {
      "channel": "0",
      "mode": "9",
      "ssid": "TestNet",
      "key": "secret"
    }
  },
  "error_code": 0
}`

const wirelessHostFixedJSON = `{
  "wireless": {
    "wlan_host_2g": {
      "channel": "6",
      "mode": "9",
      "ssid": "TestNet"
    }
  },
  "error_code": 0
}`

const wirelessHostNestedJSON = `{
  "wireless": {
    "wlan_host_2g": {
      "wlan_host_2g": {
        "channel": 3,
        "ssid": "Nested"
      }
    }
  },
  "error_code": 0
}`

func wirelessModule(t *testing.T, raw string) json.RawMessage {
	t.Helper()
	var root struct {
		Wireless json.RawMessage `json:"wireless"`
	}
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	return root.Wireless
}

func TestParseWirelessHostAutoChannelIsZero(t *testing.T) {
	host, ok := parseWirelessHost(wirelessModule(t, wirelessHostAutoJSON), "wlan_host_2g")
	if !ok {
		t.Fatal("expected the radio record to parse")
	}
	if !host.Auto || host.Channel != 0 {
		t.Fatalf("channel 0 must mean auto, got auto=%v channel=%d", host.Auto, host.Channel)
	}
	if host.SSID != "TestNet" {
		t.Fatalf("ssid = %q, want TestNet", host.SSID)
	}
}

func TestParseWirelessHostFixedChannel(t *testing.T) {
	host, ok := parseWirelessHost(wirelessModule(t, wirelessHostFixedJSON), "wlan_host_2g")
	if !ok {
		t.Fatal("expected the radio record to parse")
	}
	if host.Auto {
		t.Fatal("a non-zero channel must not be reported as auto")
	}
	if host.Channel != 6 {
		t.Fatalf("channel = %d, want 6", host.Channel)
	}
}

func TestParseWirelessHostAcceptsNestedRecord(t *testing.T) {
	host, ok := parseWirelessHost(wirelessModule(t, wirelessHostNestedJSON), "wlan_host_2g")
	if !ok {
		t.Fatal("expected the nested radio record to parse")
	}
	if host.Channel != 3 || host.SSID != "Nested" {
		t.Fatalf("got channel=%d ssid=%q, want 3/Nested", host.Channel, host.SSID)
	}
}

const scanTableJSON = `{
  "wireless": {
    "wlan_scan_2g": [
      {"ap_1": {"bssid": "02-00-00-0c-00-01", "ssid": "Neighbor%5FA", "rssi": "39", "channel": "6", "encryption": "1"}},
      {"ap_2": {"bssid": "02-00-00-0c-00-02", "ssid": "Neighbor-B", "rssi": "14", "channel": "11", "encryption": "0"}},
      {"ap_3": {"bssid": "02-00-00-0c-00-03", "ssid": "", "rssi": 7, "channel": 1, "encryption": "1"}}
    ]
  },
  "error_code": 0
}`

const scanTableEmptyJSON = `{"wireless": {"wlan_scan_2g": []}, "error_code": 0}`

func TestParseScanTableReadsRows(t *testing.T) {
	rows, err := parseScanTable(wirelessModule(t, scanTableJSON), "wlan_scan_2g")
	if err != nil {
		t.Fatalf("parseScanTable: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if rows[0].BSSID != "02:00:00:0C:00:01" {
		t.Fatalf("bssid = %q, want the normalized form", rows[0].BSSID)
	}
	if rows[0].SSID != "Neighbor_A" {
		t.Fatalf("ssid = %q, want the percent-decoded name", rows[0].SSID)
	}
	if rows[0].Strength != 39 || rows[0].Channel != 6 {
		t.Fatalf("got strength=%d channel=%d, want 39/6", rows[0].Strength, rows[0].Channel)
	}
	if rows[1].Encryption != "0" {
		t.Fatalf("encryption = %q, want \"0\"", rows[1].Encryption)
	}
	// A bare JSON number and an empty SSID must both survive the parse.
	if rows[2].Strength != 7 || rows[2].Channel != 1 {
		t.Fatalf("numeric scalars were not accepted: strength=%d channel=%d", rows[2].Strength, rows[2].Channel)
	}
	if rows[2].SSID != "隐藏网络" {
		t.Fatalf("empty ssid = %q, want the hidden-network label", rows[2].SSID)
	}
}

func TestParseScanTableEmptyListIsNotAnError(t *testing.T) {
	rows, err := parseScanTable(wirelessModule(t, scanTableEmptyJSON), "wlan_scan_2g")
	if err != nil {
		t.Fatalf("an empty sweep is a valid result, got error %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(rows))
	}
}

func TestParseScanTableMissingTableIsNotAnError(t *testing.T) {
	rows, err := parseScanTable(wirelessModule(t, `{"wireless": {"something_else": {}}}`), "wlan_scan_2g")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rows != nil {
		t.Fatalf("rows = %v, want nil", rows)
	}
}

func TestMergeNeighborsKeepsStrongestPerBSSID(t *testing.T) {
	merged := map[string]Neighbor{
		"02:00:00:0C:00:01": {BSSID: "02:00:00:0C:00:01", Channel: 6, Strength: 12},
		"02:00:00:0C:00:02": {BSSID: "02:00:00:0C:00:02", Channel: 1, Strength: 30},
	}
	// A later, stronger reading of the same BSSID replaces the earlier one.
	merged["02:00:00:0C:00:01"] = Neighbor{BSSID: "02:00:00:0C:00:01", Channel: 6, Strength: 22}

	out := mergeNeighbors(merged)
	if len(out) != 2 {
		t.Fatalf("len = %d, want 2", len(out))
	}
	if out[0].BSSID != "02:00:00:0C:00:02" {
		t.Fatalf("strongest neighbour must come first, got %q", out[0].BSSID)
	}
	if out[1].Strength != 22 {
		t.Fatalf("strength = %d, want the merged 22", out[1].Strength)
	}
}

func TestParseScanTableClampsOutOfRangeStrength(t *testing.T) {
	raw := wirelessModule(t, `{"wireless": {"wlan_scan_2g": [{"ap_1": {"bssid": "02-00-00-0c-00-09", "ssid": "X", "rssi": "173", "channel": "0"}}]}}`)
	rows, err := parseScanTable(raw, "wlan_scan_2g")
	if err != nil {
		t.Fatalf("parseScanTable: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].Strength != 100 {
		t.Fatalf("strength = %d, want it clamped to 100", rows[0].Strength)
	}
	if rows[0].Channel != 0 {
		t.Fatalf("channel = %d, want 0 for an unknown channel", rows[0].Channel)
	}
}
