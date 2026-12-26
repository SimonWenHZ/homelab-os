package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/tplinkap"
)

// tplinkProvider is the apNodes provider value that selects the TL-XDR web UI
// station table instead of the OpenWrt SSH/iwinfo path.
const tplinkProvider = "tplink"

const (
	// tplinkRadioScanTTL is how long one neighbour sweep is reused. A sweep takes
	// the AP's radio off-channel for several seconds, so it runs far less often
	// than the one-minute station poll.
	tplinkRadioScanTTL = 5 * time.Minute
	// tplinkScanSettle is how long a sweep gets before the first table read.
	tplinkScanSettle = 4500 * time.Millisecond
	// tplinkScanRounds and tplinkScanInterval widen the reading window: a single
	// read can cover only part of the channel list, so rounds are merged by BSSID.
	tplinkScanRounds   = 3
	tplinkScanInterval = 1500 * time.Millisecond
	// tplinkRadioBudget bounds one radio refresh across every AP node.
	tplinkRadioBudget = 40 * time.Second
)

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
func (a *Agent) tplinkAPClient(site *config.SiteConfig, ap config.APNode) *tplinkap.Client {
	host := ap.IP
	if host == "" {
		host = ap.SSHHost
	}
	password := site.APHTTPPassword(ap)
	key := strings.ToLower(ap.ID) + "|" + host + "|" + password
	a.wireless.tplinkMu.Lock()
	defer a.wireless.tplinkMu.Unlock()
	if c, ok := a.wireless.tplinkClients[key]; ok {
		return c
	}
	c := tplinkap.New(tplinkap.Options{Host: host, Password: password})
	a.wireless.tplinkClients[key] = c
	return c
}

// fetchTPLinkAPHosts maps the AP's online_host table onto the console's client
// enrichment struct.
func (a *Agent) fetchTPLinkAPHosts(ctx context.Context, ap config.APNode) (map[string]apClientInfo, bool) {
	res := make(map[string]apClientInfo)
	site := a.siteConfig()
	if site.APHTTPPassword(ap) == "" || (ap.IP == "" && ap.SSHHost == "") {
		return res, false
	}
	hosts, err := a.tplinkAPClient(site, ap).FetchHosts(ctx)
	if err != nil {
		return res, false
	}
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

// siteUsesTPLink reports whether the site's primary AP is read over the web UI
// rather than over SSH, which decides both the radio source and its cache age.
func siteUsesTPLink(site *config.SiteConfig) bool {
	if site == nil {
		return false
	}
	ap, ok := site.PrimaryAP()
	if !ok {
		return false
	}
	if site.APProvider(ap) != tplinkProvider {
		return false
	}
	return ap.IP != "" || ap.SSHHost != ""
}

// tplinkRadioNodes lists every tplink AP node that can be reached.
func tplinkRadioNodes(site *config.SiteConfig) []config.APNode {
	if site == nil {
		return nil
	}
	var nodes []config.APNode
	for _, ap := range site.APNodes {
		if site.APProvider(ap) != tplinkProvider {
			continue
		}
		if ap.IP == "" && ap.SSHHost == "" {
			continue
		}
		if site.APHTTPPassword(ap) == "" {
			continue
		}
		nodes = append(nodes, ap)
	}
	return nodes
}

// fetchTPLinkAPRadios collects the 2.4 GHz radio of every tplink AP node. Each
// node is swept in parallel; a node that cannot be reached contributes nothing
// rather than a placeholder.
func (a *Agent) fetchTPLinkAPRadios(parent context.Context, site *config.SiteConfig) ([]RadioTelemetry, bool) {
	nodes := tplinkRadioNodes(site)
	if len(nodes) == 0 {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(parent, tplinkRadioBudget)
	defer cancel()

	results := make([][]RadioTelemetry, len(nodes))
	var wg sync.WaitGroup
	for i, node := range nodes {
		wg.Add(1)
		go func(idx int, node config.APNode) {
			defer wg.Done()
			defer recoverTask("async.tplink_radios")
			results[idx] = a.collectTPLinkNodeRadios(ctx, site, node)
		}(i, node)
	}
	wg.Wait()

	var out []RadioTelemetry
	for _, r := range results {
		out = append(out, r...)
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// collectTPLinkNodeRadios reads one AP's 2.4 GHz configuration, station count,
// and one merged neighbour sweep. Only the 2.4 GHz band is collected: this
// firmware returns at most a single 5 GHz neighbour, which cannot support a
// spectrum, so the 5 GHz panel stays an honest placeholder.
func (a *Agent) collectTPLinkNodeRadios(ctx context.Context, site *config.SiteConfig, node config.APNode) []RadioTelemetry {
	client := a.tplinkAPClient(site, node)
	if client == nil {
		return nil
	}
	host, err := client.FetchWirelessHost(ctx, tplinkap.Band24)
	if err != nil {
		return nil
	}

	radio := RadioTelemetry{
		Iface:       tplinkNodeLabel(node),
		SSID:        host.SSID,
		Band:        "2.4 GHz",
		Channel:     host.Channel,
		ChannelAuto: host.Auto,
	}
	if host.Channel > 0 {
		radio.FreqGHz = fmt.Sprintf("%.3f", float64(wifiChannelToFreqMHz(host.Channel))/1000)
	}

	if hosts, hostErr := client.FetchHosts(ctx); hostErr == nil {
		radio.ClientsCount = countNodeStations(hosts, node.MAC)
	}

	neighbors, scanErr := client.ScanNeighbors(ctx, tplinkap.Band24, tplinkScanRounds, tplinkScanSettle, tplinkScanInterval)
	if scanErr != nil && len(neighbors) == 0 {
		// The sweep never completed: report the radio, but claim nothing about
		// the air. NeighborsScanned stays false so the panel says "not measured"
		// instead of "clean".
		return []RadioTelemetry{radio}
	}

	radio.NeighborsScanned = true
	radio.NeighborTotal = len(neighbors)
	radio.NeighborByChannel = groupNeighborsByChannel(neighbors)
	for _, n := range neighbors {
		if n.Strength > radio.NeighborStrength {
			radio.NeighborStrength = n.Strength
		}
	}
	return []RadioTelemetry{radio}
}

// countNodeStations counts the 2.4 GHz stations that one node actually serves.
// Every node of a TP-Link mesh answers with the whole mesh's host table, so the
// table length is a network-wide number and would be reported identically on
// each node; the parent field carries the serving node's MAC, which is what
// makes the count per node. Firmware that leaves the parent empty everywhere
// leaves the table length as the only number available.
func countNodeStations(hosts []tplinkap.Host, nodeMAC string) int {
	node := strings.TrimSpace(nodeMAC)
	served, table, attributed := 0, 0, false
	for _, h := range hosts {
		if !h.Wireless || h.Band != tplinkap.Band24 {
			continue
		}
		table++
		parent := strings.TrimSpace(h.ParentMAC)
		if parent == "" {
			continue
		}
		attributed = true
		if node != "" && strings.EqualFold(parent, node) {
			served++
		}
	}
	if attributed && node != "" {
		return served
	}
	return table
}

// groupNeighborsByChannel folds the 2.4 GHz sweep into per-channel counts.
// Neighbours on a channel outside 1..13 are counted in NeighborTotal only.
func groupNeighborsByChannel(neighbors []tplinkap.Neighbor) []ChannelNeighbor {
	byChannel := make(map[int]*ChannelNeighbor, len(neighbors))
	for _, n := range neighbors {
		if n.Channel < 1 || n.Channel > 13 {
			continue
		}
		entry, ok := byChannel[n.Channel]
		if !ok {
			entry = &ChannelNeighbor{Channel: n.Channel}
			byChannel[n.Channel] = entry
		}
		entry.Count++
		if n.Strength > entry.Strongest {
			entry.Strongest = n.Strength
		}
	}
	out := make([]ChannelNeighbor, 0, len(byChannel))
	for _, entry := range byChannel {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out
}

// tplinkNodeLabel is the per-radio label shown in the radio table.
func tplinkNodeLabel(node config.APNode) string {
	if name := strings.TrimSpace(node.Name); name != "" {
		return name
	}
	if id := strings.TrimSpace(node.ID); id != "" {
		return id
	}
	if node.IP != "" {
		return node.IP
	}
	return node.SSHHost
}
