package main

import (
	"os"
	"strconv"
	"strings"
)

// wanCounterDevices lists the interfaces whose counters represent the internet
// line. site.json may name them explicitly (multi-WAN); otherwise the PPPoE
// session and any wan* device are used. The counters are dual-stack, so an
// interface reading already carries IPv4 and IPv6 bytes together.
func (a *Agent) wanCounterDevices() []string {
	if cfg := a.siteConfig(); cfg != nil && len(cfg.WANInterfaces) > 0 {
		return cfg.WANInterfaces
	}
	return nil
}

// readWANCounters returns the cumulative RX/TX byte counters of the WAN side.
func (a *Agent) readWANCounters() (uint64, uint64, bool) {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0, false
	}
	return sumWANCounters(string(raw), a.wanCounterDevices())
}

func sumWANCounters(procNetDev string, want []string) (uint64, uint64, bool) {
	wanted := make(map[string]struct{}, len(want))
	for _, w := range want {
		if w = strings.TrimSpace(w); w != "" {
			wanted[w] = struct{}{}
		}
	}
	var down, up uint64
	found := false
	for _, line := range strings.Split(procNetDev, "\n") {
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "" {
			continue
		}
		if len(wanted) > 0 {
			if _, ok := wanted[name]; !ok {
				continue
			}
		} else if !isWANInterfaceName(name) {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 9 {
			continue
		}
		rx, errRx := strconv.ParseUint(fields[0], 10, 64)
		tx, errTx := strconv.ParseUint(fields[8], 10, 64)
		if errRx != nil || errTx != nil {
			continue
		}
		down += rx
		up += tx
		found = true
	}
	return down, up, found
}

func isWANInterfaceName(name string) bool {
	switch {
	case name == "wan", name == "wan6":
		return true
	case strings.HasPrefix(name, "pppoe-"), strings.HasPrefix(name, "ppp"),
		strings.HasPrefix(name, "wan"), strings.HasPrefix(name, "wwan"):
		return true
	}
	return false
}
