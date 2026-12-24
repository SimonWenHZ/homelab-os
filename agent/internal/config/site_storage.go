package config

import (
	"bytes"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// DriveRoot describes a mountable storage root exposed by the file browser.
type DriveRoot struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	Subtitle     string `json:"subtitle,omitempty"`
	Path         string `json:"path"`
	Filesystem   string `json:"filesystem,omitempty"`
	RequireMount bool   `json:"requireMount,omitempty"`
}

// StorageMountsConfig holds deployment-specific storage mount points, block devices,
// and router data directory paths. All fields default to empty under neutral config.
type StorageMountsConfig struct {
	PrimaryMount   string `json:"primaryMount,omitempty"`
	SecondaryMount string `json:"secondaryMount,omitempty"`
	OverlayMount   string `json:"overlayMount,omitempty"`
	PrimaryBlock   string `json:"primaryBlockDev,omitempty"`
	SecondaryBlock string `json:"secondaryBlockDev,omitempty"`
	OverlayBlock   string `json:"overlayBlockDev,omitempty"`
	PrimaryFS      string `json:"primaryFs,omitempty"`
	SecondaryFS    string `json:"secondaryFs,omitempty"`
	OverlayFS      string `json:"overlayFs,omitempty"`
	PrimaryLabel   string `json:"primaryLabel,omitempty"`
	SecondaryLabel string `json:"secondaryLabel,omitempty"`
	OverlayLabel   string `json:"overlayLabel,omitempty"`
	// FormFactor is free text the operator writes for the physical bay, e.g. "M.2 2280 SATA".
	// It is shown verbatim instead of guessing the shape from the bus type.
	PrimaryFormFactor   string `json:"primaryFormFactor,omitempty"`
	SecondaryFormFactor string `json:"secondaryFormFactor,omitempty"`
	OverlayFormFactor   string `json:"overlayFormFactor,omitempty"`
	PrimaryRole         string `json:"primaryRole,omitempty"`
	SecondaryRole       string `json:"secondaryRole,omitempty"`
	OverlayRole         string `json:"overlayRole,omitempty"`
	RouterDataDir       string `json:"routerDataDir,omitempty"`
}

// FanSim supplies the fan reading for a machine with no fan controller at all. The
// console then shows this fixed value instead of a row of zeros.
type FanSim struct {
	RPM    int `json:"rpm,omitempty"`
	StartC int `json:"startC,omitempty"`
	FullC  int `json:"fullC,omitempty"`
}

// OnboardUSB is a USB device soldered to the board (card reader, Bluetooth) that
// shares the internal bus but no external port.
type OnboardUSB struct {
	VendorID  string `json:"vendorId"`
	ProductID string `json:"productId,omitempty"`
	Label     string `json:"label"`
}

// IOLayout describes the front-panel connectors sysfs cannot reveal: how many USB
// 2.0 and USB 3.0 ports the chassis has, and which USB devices are onboard.
type IOLayout struct {
	USB2Ports int          `json:"usb2Ports,omitempty"`
	USB3Ports int          `json:"usb3Ports,omitempty"`
	Onboard   []OnboardUSB `json:"onboardUsb,omitempty"`
}

// ProbeTargets configures guardian connectivity, DNS, and primary ICMP/WAN health probes.
// Accepts either a structured JSON object or a shorthand JSON string array of probe hosts.
type ProbeTargets struct {
	LocalURL     string   `json:"localUrl,omitempty"`
	ExternalHost string   `json:"externalHost,omitempty"`
	ExtraTCP     []string `json:"extraTcp,omitempty"`
	LocalDNS     string   `json:"localDns,omitempty"`
	PingHosts    []string `json:"pingHosts,omitempty"`
	// ProxyGroups are tried in order, the first existing one measures GitHub.
	ProxyGroups []string `json:"proxyGroups,omitempty"`
}

// UnmarshalJSON accepts either the full ProbeTargets object or a []string shorthand
// (which populates PingHosts).
func (pt *ProbeTargets) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '[' {
		var hosts []string
		if err := json.Unmarshal(trimmed, &hosts); err != nil {
			return err
		}
		pt.PingHosts = hosts
		return nil
	}
	type probeTargetsAlias ProbeTargets
	var alias probeTargetsAlias
	if err := json.Unmarshal(trimmed, &alias); err != nil {
		return err
	}
	*pt = ProbeTargets(alias)
	return nil
}

func (s *SiteConfig) normalizeStorage() {
	sm := &s.StorageMounts
	sm.PrimaryMount = strings.TrimSpace(sm.PrimaryMount)
	sm.SecondaryMount = strings.TrimSpace(sm.SecondaryMount)
	sm.OverlayMount = strings.TrimSpace(sm.OverlayMount)
	sm.PrimaryBlock = strings.TrimSpace(sm.PrimaryBlock)
	sm.SecondaryBlock = strings.TrimSpace(sm.SecondaryBlock)
	sm.OverlayBlock = strings.TrimSpace(sm.OverlayBlock)
	sm.PrimaryFS = strings.TrimSpace(sm.PrimaryFS)
	sm.SecondaryFS = strings.TrimSpace(sm.SecondaryFS)
	sm.OverlayFS = strings.TrimSpace(sm.OverlayFS)
	sm.PrimaryLabel = strings.TrimSpace(sm.PrimaryLabel)
	sm.SecondaryLabel = strings.TrimSpace(sm.SecondaryLabel)
	sm.OverlayLabel = strings.TrimSpace(sm.OverlayLabel)
	sm.PrimaryFormFactor = strings.TrimSpace(sm.PrimaryFormFactor)
	sm.SecondaryFormFactor = strings.TrimSpace(sm.SecondaryFormFactor)
	sm.OverlayFormFactor = strings.TrimSpace(sm.OverlayFormFactor)
	sm.PrimaryRole = strings.TrimSpace(sm.PrimaryRole)
	sm.SecondaryRole = strings.TrimSpace(sm.SecondaryRole)
	sm.OverlayRole = strings.TrimSpace(sm.OverlayRole)
	sm.RouterDataDir = strings.TrimSpace(sm.RouterDataDir)
	s.HARecorderDB = strings.TrimSpace(s.HARecorderDB)
	s.HAStorage = strings.TrimSpace(s.HAStorage)
	if len(s.ProbeTargets.PingHosts) > 0 {
		cleaned := make([]string, 0, len(s.ProbeTargets.PingHosts))
		for _, h := range s.ProbeTargets.PingHosts {
			if t := strings.TrimSpace(h); t != "" {
				cleaned = append(cleaned, t)
			}
		}
		s.ProbeTargets.PingHosts = cleaned
	}
}

// PrimaryStorageMount returns the configured primary storage mount path, or "" if unset.
func (s *SiteConfig) PrimaryStorageMount() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.PrimaryMount
}

// SecondaryStorageMount returns the configured secondary storage mount path, or "" if unset.
func (s *SiteConfig) SecondaryStorageMount() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.SecondaryMount
}

// OverlayStorageMount returns the configured system overlay mount path, or "" if unset.
func (s *SiteConfig) OverlayStorageMount() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.OverlayMount
}

// PrimaryBlockDevice returns the configured primary block device path, or "" if unset.
func (s *SiteConfig) PrimaryBlockDevice() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.PrimaryBlock
}

// SecondaryBlockDevice returns the configured secondary block device path, or "" if unset.
func (s *SiteConfig) SecondaryBlockDevice() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.SecondaryBlock
}

// OverlayBlockDevice returns the configured overlay block device path, or "" if unset.
func (s *SiteConfig) OverlayBlockDevice() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.OverlayBlock
}

// RouterDataDirPath returns the configured router data directory path, or "" if unset.
func (s *SiteConfig) RouterDataDirPath() string {
	if s == nil {
		return ""
	}
	return s.StorageMounts.RouterDataDir
}

// HARecorderDBPath returns the configured Home Assistant recorder SQLite DB path, or "" if unset.
func (s *SiteConfig) HARecorderDBPath() string {
	if s == nil {
		return ""
	}
	return s.HARecorderDB
}

// HAStorageDir returns the configured Home Assistant .storage directory path, or "" if unset.
func (s *SiteConfig) HAStorageDir() string {
	if s == nil {
		return ""
	}
	return s.HAStorage
}

// PrimaryProbeTarget returns the first configured probe target host/IP, or "" when unconfigured.
func (s *SiteConfig) PrimaryProbeTarget() string {
	if s == nil {
		return ""
	}
	for _, h := range s.ProbeTargets.PingHosts {
		if t := strings.TrimSpace(h); t != "" {
			return t
		}
	}
	return ""
}

// BlockBaseName derives the Linux /sys/block and /proc/diskstats base device name
// from a partition or whole-disk path (e.g. "/dev/vda1" -> "vda", "/dev/mmcblk0p2" -> "mmcblk0").
func BlockBaseName(devPath string) string {
	name := strings.TrimSpace(devPath)
	if name == "" {
		return ""
	}
	name = strings.TrimPrefix(name, "/dev/")
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
		name = name[idx+1:]
	}
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, "nvme") || strings.HasPrefix(name, "mmcblk") || strings.HasPrefix(name, "loop") {
		if p := strings.LastIndexByte(name, 'p'); p > 0 && p < len(name)-1 && allDigits(name[p+1:]) {
			return name[:p]
		}
		return name
	}
	i := len(name)
	for i > 0 && name[i-1] >= '0' && name[i-1] <= '9' {
		i--
	}
	if i > 0 {
		return name[:i]
	}
	return name
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// RescuePortNumber returns the configured rescue port, or the default.
func (s *SiteConfig) RescuePortNumber() int {
	if s != nil && s.RescuePort > 0 && s.RescuePort <= 65535 {
		return s.RescuePort
	}
	return DefaultRescuePort
}

// RescueAddr returns "<GatewayIP>:<RescuePort>" when configured, or "127.0.0.1:<RescuePort>".
func (s *SiteConfig) RescueAddr() string {
	gw := "127.0.0.1"
	if s != nil && s.GatewayIP != "" {
		gw = s.GatewayIP
	}
	return net.JoinHostPort(gw, strconv.Itoa(s.RescuePortNumber()))
}

// HostDisplayName returns HostName if configured, otherwise the OS hostname or a neutral fallback.
func (s *SiteConfig) HostDisplayName() string {
	if s != nil && s.HostName != "" {
		return s.HostName
	}
	if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		return strings.TrimSpace(hn)
	}
	return "HomeLab Gateway"
}

// RouterDisplayName returns the display name used for router-owned IPs.
func (s *SiteConfig) RouterDisplayName() string {
	if s != nil && s.RouterLabel != "" {
		return s.RouterLabel
	}
	return DefaultRouterLabel
}

// SpeedNodeDisplayLabel returns the configured speedtest node label or neutral default.
func (s *SiteConfig) SpeedNodeDisplayLabel() string {
	if s != nil && s.SpeedNodeLabel != "" {
		return s.SpeedNodeLabel
	}
	return DefaultSpeedNodeLabel
}

// ProbeTCPTargets builds the list of host:port targets for guardian TCP probes.
func (pt ProbeTargets) TCPTargets() []string {
	var out []string
	seen := make(map[string]bool)
	add := func(raw string) {
		hp := parseHostPortTarget(raw)
		if hp == "" || seen[hp] {
			return
		}
		seen[hp] = true
		out = append(out, hp)
	}
	if pt.LocalURL != "" {
		add(pt.LocalURL)
	}
	for _, t := range pt.ExtraTCP {
		add(t)
	}
	return out
}

func parseHostPortTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		port := u.Port()
		if port == "" {
			if strings.EqualFold(u.Scheme, "https") {
				port = "443"
			} else {
				port = "80"
			}
		}
		return net.JoinHostPort(u.Hostname(), port)
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" || port == "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

// MatchRoom resolves a Home Assistant entity/name/area string using RoomPresence mappings.
func (s *SiteConfig) MatchRoom(text string) (roomID, roomName string, ok bool) {
	if s == nil || len(s.RoomPresence) == 0 {
		return "", "", false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", "", false
	}
	if rm, exact := s.RoomPresence[trimmed]; exact {
		return rm.RoomID, rm.RoomName, true
	}
	for _, k := range s.roomKeysSorted {
		if strings.Contains(trimmed, k) {
			rm := s.RoomPresence[k]
			return rm.RoomID, rm.RoomName, true
		}
	}
	return "", "", false
}

// RoomOrder returns the configured sort order for a roomID, or 99 if unspecified.
func (s *SiteConfig) RoomOrder(roomID string) int {
	if s == nil || roomID == "" {
		return 99
	}
	if o, ok := s.roomOrderByID[roomID]; ok && o > 0 {
		return o
	}
	return 99
}
