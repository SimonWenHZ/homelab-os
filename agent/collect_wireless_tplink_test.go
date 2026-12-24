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
