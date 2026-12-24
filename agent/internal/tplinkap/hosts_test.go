package tplinkap

import (
	"encoding/json"
	"testing"
)

const onlineHostFixture = `[
  {"02-00-00-00-00-01": {"mac": "02-00-00-00-00-01", "parent_mac": "02-00-00-00-0a-01", "ip": "192.0.2.11",
    "hostname": "Tablet%2DPro", "rssi": "-52", "type": "1", "wifi_mode": "1", "ssid": "lab-5g",
    "is_mesh": "0", "is_cur_host": "0", "connect_time": "3600", "up_speed": "1024", "down_speed": "2048"}},
  {"02-00-00-00-00-02": {"mac": "02-00-00-00-00-02", "parent_mac": "02-00-00-00-0a-01", "ip": "192.0.2.12",
    "hostname": "", "rssi": "0", "type": "0", "wifi_mode": "0", "ssid": "", "is_mesh": "0",
    "is_cur_host": "0", "connect_time": "86400"}},
  {"mac": "02-00-00-00-00-03", "parent_mac": "02-00-00-00-0a-02", "ip": "192.0.2.13",
    "hostname": "flat-row", "rssi": -70, "type": 1, "wifi_mode": 0, "connect_time": 120},
  {"02-00-00-00-00-01": {"mac": "02-00-00-00-00-01", "rssi": "-51", "type": "1", "wifi_mode": "1"}},
  {"ff-ff-ff-ff-ff-ff": {"hostname": "bogus-row"}}
]`

func TestParseOnlineHosts(t *testing.T) {
	hosts, err := parseOnlineHosts(json.RawMessage(onlineHostFixture))
	if err != nil {
		t.Fatalf("parseOnlineHosts: %v", err)
	}
	if len(hosts) != 3 {
		t.Fatalf("got %d hosts, want 3 (duplicate and invalid rows dropped): %+v", len(hosts), hosts)
	}
	first := hosts[0]
	if first.MAC != "02:00:00:00:00:01" {
		t.Errorf("MAC = %q", first.MAC)
	}
	if first.ParentMAC != "02:00:00:00:0A:01" {
		t.Errorf("ParentMAC = %q", first.ParentMAC)
	}
	if first.Hostname != "Tablet-Pro" {
		t.Errorf("Hostname = %q, want percent-decoded name", first.Hostname)
	}
	if !first.Wireless || first.Band != "5g" || first.RSSIDbm != -52 {
		t.Errorf("wireless station decoded as %+v", first)
	}
	if first.UptimeSec != 3600 {
		t.Errorf("UptimeSec = %d, want 3600", first.UptimeSec)
	}

	wired := hosts[1]
	if wired.Wireless || wired.Band != "" || wired.SSID != "" || wired.RSSIDbm != 0 {
		t.Errorf("wired station must carry no band, ssid, or signal: %+v", wired)
	}

	flat := hosts[2]
	if flat.Hostname != "flat-row" || flat.Band != "2.4g" || flat.RSSIDbm != -70 {
		t.Errorf("flat row decoded as %+v", flat)
	}
	if flat.UptimeSec != 120 {
		t.Errorf("flat row UptimeSec = %d, want 120", flat.UptimeSec)
	}
}

func TestParseOnlineHostsRejectsNonList(t *testing.T) {
	if _, err := parseOnlineHosts(json.RawMessage(`{"online_host": {}}`)); err == nil {
		t.Fatal("expected an error for an object payload")
	}
	if hosts, err := parseOnlineHosts(nil); err != nil || hosts != nil {
		t.Fatalf("empty payload = %v, %v; want nil, nil", hosts, err)
	}
}

func TestNormalizeMAC(t *testing.T) {
	cases := map[string]string{
		"02-00-00-00-00-01": "02:00:00:00:00:01",
		"02:00:00:00:00:01": "02:00:00:00:00:01",
		"":                  "",
		"not-a-mac":         "",
		"02:00:00:00:00":    "",
	}
	for in, want := range cases {
		if got := normalizeMAC(in); got != want {
			t.Errorf("normalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFlexValueAcceptsStringNumberAndBool(t *testing.T) {
	var v flexValue
	if err := json.Unmarshal([]byte(`"-52"`), &v); err != nil || v.Int() != -52 {
		t.Fatalf("quoted number: %v %q", err, v)
	}
	if err := json.Unmarshal([]byte(`1`), &v); err != nil || v.Int() != 1 {
		t.Fatalf("bare number: %v %q", err, v)
	}
	if err := json.Unmarshal([]byte(`true`), &v); err != nil || v.Int() != 1 {
		t.Fatalf("bool: %v %q", err, v)
	}
	if err := json.Unmarshal([]byte(`[]`), &v); err == nil {
		t.Fatal("expected an error for an array scalar")
	}
}
