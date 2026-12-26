package main

import (
	"testing"

	"homelab-agent/internal/config"
	"homelab-agent/internal/tplinkap"
)

func tplinkTestSite() *config.SiteConfig {
	site := &config.SiteConfig{
		APNodes: []config.APNode{
			{ID: "ap-main", Name: "Main", MAC: "02:00:00:00:0A:01", IP: "192.0.2.10", Provider: "tplink", HTTPPassword: "Test1234!"},
			{ID: "ap-mesh", Name: "Sat", MAC: "02:00:00:00:0A:02", IsMesh: true},
		},
	}
	site.Normalize()
	return site
}

func TestTPLinkHostToClientMapsMeshParentToAPNode(t *testing.T) {
	site := tplinkTestSite()
	primary, ok := site.PrimaryAP()
	if !ok || primary.ID != "ap-main" {
		t.Fatalf("primary AP = %+v, %v", primary, ok)
	}

	host := tplinkap.Host{
		MAC:       "02:00:00:00:00:01",
		ParentMAC: "02:00:00:00:0A:02",
		Hostname:  "Tablet",
		SSID:      "lab-5g",
		RSSIDbm:   -52,
		Wireless:  true,
		Band:      "5g",
		UptimeSec: 600,
	}
	mac, info, ok := tplinkHostToClient(site, primary, host)
	if !ok || mac != "02:00:00:00:00:01" {
		t.Fatalf("mapping failed: %q %v %v", mac, info, ok)
	}
	if info.UplinkNode != "ap-mesh" {
		t.Errorf("UplinkNode = %q, want the mesh node id", info.UplinkNode)
	}
	if info.Band != "5g" || info.SSID != "lab-5g" || info.SignalDbm != -52 {
		t.Errorf("wireless fields = %+v", info)
	}
	if info.SNR != 0 || info.LinkSpeedMbps != 0 || info.RxMbps != 0 || info.TxMbps != 0 {
		t.Errorf("unmeasured fields must stay zero: %+v", info)
	}
	if !info.Online || info.UptimeSec != 600 || info.Hostname != "Tablet" {
		t.Errorf("identity fields = %+v", info)
	}
}

func TestTPLinkHostToClientWiredAndUnknownParent(t *testing.T) {
	site := tplinkTestSite()
	primary, _ := site.PrimaryAP()

	wired := tplinkap.Host{MAC: "02:00:00:00:00:02", RSSIDbm: 0, Wireless: false}
	_, info, ok := tplinkHostToClient(site, primary, wired)
	if !ok {
		t.Fatal("wired mapping failed")
	}
	if info.Band != "wired" || info.SSID != "LAN" || info.SignalDbm != 0 || info.UplinkNode != "router" {
		t.Errorf("wired mapping = %+v", info)
	}

	// A station on the primary AP itself is labelled with that node.
	onPrimary := tplinkap.Host{MAC: "02:00:00:00:00:03", ParentMAC: "02:00:00:00:0A:01", Wireless: true, Band: "2.4g"}
	_, info, _ = tplinkHostToClient(site, primary, onPrimary)
	if info.UplinkNode != "ap-main" {
		t.Errorf("UplinkNode on primary = %q", info.UplinkNode)
	}

	// An unresolvable parent must not invent a node id.
	unknown := tplinkap.Host{MAC: "02:00:00:00:00:04", ParentMAC: "02:00:00:00:0A:09", Wireless: true, Band: "5g"}
	_, info, _ = tplinkHostToClient(site, primary, unknown)
	if info.UplinkNode != "ap-main" {
		t.Errorf("UplinkNode with unknown parent = %q, want the primary node", info.UplinkNode)
	}
}

func TestTPLinkHostToClientRejectsEmptyMAC(t *testing.T) {
	site := tplinkTestSite()
	primary, _ := site.PrimaryAP()
	if _, _, ok := tplinkHostToClient(site, primary, tplinkap.Host{}); ok {
		t.Fatal("empty MAC must not produce a client row")
	}
}

func TestGroupNeighborsByChannelFoldsOutOfBandChannels(t *testing.T) {
	neighbors := []tplinkap.Neighbor{
		{BSSID: "02:00:00:0C:00:01", Channel: 1, Strength: 18},
		{BSSID: "02:00:00:0C:00:02", Channel: 6, Strength: 39},
		{BSSID: "02:00:00:0C:00:03", Channel: 6, Strength: 12},
		{BSSID: "02:00:00:0C:00:04", Channel: 0, Strength: 7},
		{BSSID: "02:00:00:0C:00:05", Channel: 149, Strength: 22},
	}
	out := groupNeighborsByChannel(neighbors)
	if len(out) != 2 {
		t.Fatalf("channels = %+v, want only 1 and 6", out)
	}
	if out[0].Channel != 1 || out[0].Count != 1 || out[0].Strongest != 18 {
		t.Errorf("channel 1 = %+v", out[0])
	}
	if out[1].Channel != 6 || out[1].Count != 2 || out[1].Strongest != 39 {
		t.Errorf("channel 6 = %+v", out[1])
	}
}

func TestGroupNeighborsByChannelEmpty(t *testing.T) {
	if out := groupNeighborsByChannel(nil); len(out) != 0 {
		t.Fatalf("out = %+v, want empty", out)
	}
}

func TestTPLinkNodeLabelFallsBackWithoutInventingNames(t *testing.T) {
	cases := []struct {
		node config.APNode
		want string
	}{
		{config.APNode{Name: "Node A", ID: "ap-a", IP: "192.0.2.10"}, "Node A"},
		{config.APNode{ID: "ap-a", IP: "192.0.2.10"}, "ap-a"},
		{config.APNode{IP: "192.0.2.10"}, "192.0.2.10"},
	}
	for _, c := range cases {
		if got := tplinkNodeLabel(c.node); got != c.want {
			t.Errorf("tplinkNodeLabel(%+v) = %q, want %q", c.node, got, c.want)
		}
	}
}

func TestRadiosHaveSnrRequiresMeasuredNoiseFloor(t *testing.T) {
	if radiosHaveSnr([]RadioTelemetry{{Iface: "ap", NoiseFloorDbm: 0}}) {
		t.Fatal("a zero noise floor is not a measurement")
	}
	if !radiosHaveSnr([]RadioTelemetry{{Iface: "ap", NoiseFloorDbm: -95}}) {
		t.Fatal("a negative noise floor is a measurement")
	}
	if radiosHaveSnr(nil) {
		t.Fatal("no radios means no SNR")
	}
}

func TestCountNodeStationsAttributesByParentMAC(t *testing.T) {
	// Both mesh nodes return this same table; the parent field is what splits it.
	hosts := []tplinkap.Host{
		{MAC: "02:00:00:0D:00:01", ParentMAC: "02:00:00:00:0A:01", Wireless: true, Band: tplinkap.Band24},
		{MAC: "02:00:00:0D:00:02", ParentMAC: "02:00:00:00:0A:01", Wireless: true, Band: tplinkap.Band24},
		{MAC: "02:00:00:0D:00:03", ParentMAC: "02:00:00:00:0B:01", Wireless: true, Band: tplinkap.Band24},
		{MAC: "02:00:00:0D:00:04", ParentMAC: "02:00:00:00:0A:01", Wireless: true, Band: tplinkap.Band5},
		{MAC: "02:00:00:0D:00:05", ParentMAC: "02:00:00:00:0A:01", Wireless: false},
	}
	if got := countNodeStations(hosts, "02:00:00:00:0a:01"); got != 2 {
		t.Errorf("node A stations = %d, want 2", got)
	}
	if got := countNodeStations(hosts, "02:00:00:00:0B:01"); got != 1 {
		t.Errorf("node B stations = %d, want 1", got)
	}
	// A node that serves none of them must not inherit the mesh-wide total.
	if got := countNodeStations(hosts, "00:00:00:00:00:00"); got != 0 {
		t.Errorf("stranger node stations = %d, want 0", got)
	}
}

func TestCountNodeStationsFallsBackWithoutParent(t *testing.T) {
	hosts := []tplinkap.Host{
		{MAC: "02:00:00:0D:00:01", Wireless: true, Band: tplinkap.Band24},
		{MAC: "02:00:00:0D:00:02", Wireless: true, Band: tplinkap.Band24},
	}
	// Older firmware ships no parent: the table is all there is.
	if got := countNodeStations(hosts, "02:00:00:00:0a:01"); got != 2 {
		t.Errorf("fallback stations = %d, want 2", got)
	}
	// Unknown node MAC with parents present cannot be attributed either.
	withParent := []tplinkap.Host{
		{MAC: "02:00:00:0D:00:03", ParentMAC: "02:00:00:00:0A:01", Wireless: true, Band: tplinkap.Band24},
	}
	if got := countNodeStations(withParent, ""); got != 1 {
		t.Errorf("unknown node stations = %d, want 1", got)
	}
}
