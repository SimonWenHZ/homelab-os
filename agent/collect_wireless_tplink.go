package main

import (
	"context"
	"strings"

	"homelab-agent/internal/config"
	"homelab-agent/internal/tplinkap"
)

// tplinkProvider is the apNodes provider value that selects the TL-XDR web UI
// station table instead of the OpenWrt SSH/iwinfo path.
const tplinkProvider = "tplink"

// fetchAPClients reads the associated station table from whichever provider the
// primary AP node declares.
func (a *Agent) fetchAPClients(ctx context.Context) (map[string]apClientInfo, bool) {
	site := a.siteConfig()
	if ap, ok := site.PrimaryAP(); ok && strings.EqualFold(ap.Provider, tplinkProvider) {
		return a.fetchTPLinkAPHosts(ctx, ap)
	}
	return fetchXiaomiAPTrafficd(ctx)
}

// tplinkAPClient returns the long-lived session for one AP node. The session is
// cached so the AP sees one login instead of one per poll.
func (a *Agent) tplinkAPClient(ap config.APNode) *tplinkap.Client {
	host := ap.IP
	if host == "" {
		host = ap.SSHHost
	}
	key := strings.ToLower(ap.ID) + "|" + host + "|" + ap.HTTPPassword
	a.wireless.tplinkMu.Lock()
	defer a.wireless.tplinkMu.Unlock()
	if c, ok := a.wireless.tplinkClients[key]; ok {
		return c
	}
	c := tplinkap.New(tplinkap.Options{Host: host, Password: ap.HTTPPassword})
	a.wireless.tplinkClients[key] = c
	return c
}

// fetchTPLinkAPHosts maps the AP's online_host table onto the console's client
// enrichment struct.
func (a *Agent) fetchTPLinkAPHosts(ctx context.Context, ap config.APNode) (map[string]apClientInfo, bool) {
	res := make(map[string]apClientInfo)
	if ap.HTTPPassword == "" || (ap.IP == "" && ap.SSHHost == "") {
		return res, false
	}
	hosts, err := a.tplinkAPClient(ap).FetchHosts(ctx)
	if err != nil {
		return res, false
	}
	site := a.siteConfig()
	for _, h := range hosts {
		mac, info, ok := tplinkHostToClient(site, ap, h)
		if !ok {
			continue
		}
		res[mac] = info
	}
	return res, true
}

// tplinkHostToClient converts one AP station row. Rates, SNR, and PHY link speed
// are left at zero on purpose: online_host carries no trustworthy values for
// them, and the console must not invent measurements.
func tplinkHostToClient(site *config.SiteConfig, primary config.APNode, h tplinkap.Host) (string, apClientInfo, bool) {
	if h.MAC == "" {
		return "", apClientInfo{}, false
	}
	info := apClientInfo{
		Hostname:   h.Hostname,
		Online:     true,
		UptimeSec:  h.UptimeSec,
		Band:       h.Band,
		SSID:       h.SSID,
		SignalDbm:  h.RSSIDbm,
		UplinkNode: tplinkUplinkID(site, primary, h.ParentMAC, h.Wireless),
	}
	if !h.Wireless {
		// Wired stations report rssi 0; showing it as a signal would be a fake reading.
		info.Band = "wired"
		info.SSID = "LAN"
		info.SignalDbm = 0
	}
	return h.MAC, info, true
}

// tplinkUplinkID labels the station with the AP node it is associated with,
// taken from the AP's own parent_mac field.
func tplinkUplinkID(site *config.SiteConfig, primary config.APNode, parentMAC string, wireless bool) string {
	if parentMAC != "" {
		if ap, ok := site.APByMAC(parentMAC); ok && ap.ID != "" {
			return ap.ID
		}
	}
	if !wireless {
		return "router"
	}
	if primary.ID != "" {
		return primary.ID
	}
	return "ap-main"
}
