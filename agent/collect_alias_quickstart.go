package main

import (
	"homelab-agent/internal/config"
	"homelab-agent/internal/quickstart"
)

// quickstartProfilesPath resolves the device profile file the console reads for
// display names. site.json wins, otherwise the luci-app-quickstart default.
func quickstartProfilesPath(site *config.SiteConfig) string {
	if site != nil && site.QuickstartProfilesPath != "" {
		return site.QuickstartProfilesPath
	}
	return quickstart.DefaultProfilesPath
}

// quickstartAlias returns the router-side display name for mac, or "" when the
// quickstart profiles file has none. It is a read-only overlay: names are never
// written back to aliases.json or to the quickstart file.
func (a *Agent) quickstartAlias(mac string) string {
	return a.clients.quickstartNames.Alias(mac)
}

// clientAliasLocked resolves the displayed name for mac: a name saved in this
// console wins, then the read-only quickstart name, otherwise none. The caller
// must hold a.clients.mu, which guards the aliases map.
func (a *Agent) clientAliasLocked(mac string) string {
	if alias := a.clients.aliases[mac]; alias != "" {
		return alias
	}
	return a.quickstartAlias(mac)
}
