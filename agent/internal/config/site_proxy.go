package config

import "strings"

// SpeedTestSource is one public mirror image used to measure raw downstream rate.
// Domestic mirrors are reached directly, so a full single stream is a fair
// ceiling for the line, unlike a throttled speedtest.net sponsor link.
type SpeedTestSource struct {
	Name      string `json:"name,omitempty"`
	URL       string `json:"url"`
	UserAgent string `json:"userAgent,omitempty"`
}

// SpeedTestConfig tunes the WAN and proxy speed tests for one site.
type SpeedTestConfig struct {
	// ServerID is a preferred speedtest.net server. Empty picks one automatically.
	ServerID string `json:"serverId,omitempty"`
	// PreferredRegions are lowercase city or province words that rank servers of the
	// site's own carrier when the preferred server is unavailable.
	PreferredRegions []string `json:"preferredRegions,omitempty"`
	// ProxyGroup is a mihomo Selector reserved for speed tests. It is switched for the
	// test and restored afterwards. Without it only latency is measured.
	ProxyGroup string `json:"proxyGroup,omitempty"`
	// DownloadSources overrides the built-in mirror list used for the downstream
	// half of a WAN test. The first source that produces a stable sample wins.
	DownloadSources []SpeedTestSource `json:"downloadSources,omitempty"`
	// ExcludeServerIDs drops known-broken speedtest.net nodes from the fallback
	// ranking, so an automatic pick never lands on a dead sponsor again.
	ExcludeServerIDs []string `json:"excludeServerIds,omitempty"`
}

// ProxyViewConfig describes how the console presents this site's proxy groups.
// Group names are compared without a leading emoji and without case.
type ProxyViewConfig struct {
	ExpandedGroups []string          `json:"expandedGroups,omitempty"` // opened by default
	HiddenGroups   []string          `json:"hiddenGroups,omitempty"`   // helper groups, folded away
	NodeProviders  map[string]string `json:"nodeProviders,omitempty"`  // word in a node name -> hosting provider
}

// GatewayDeviceLabel names the gateway in speed-test history.
func (s *SiteConfig) GatewayDeviceLabel() string {
	label := DefaultRouterLabel
	if s != nil && s.RouterLabel != "" {
		label = s.RouterLabel
	}
	return strings.TrimSuffix(label, "本机")
}

// LatencyProxyGroups are the mihomo groups used to measure sites behind the proxy.
func (s *SiteConfig) LatencyProxyGroups() []string {
	if s == nil || len(s.ProbeTargets.ProxyGroups) == 0 {
		return []string{"GLOBAL"}
	}
	return s.ProbeTargets.ProxyGroups
}
