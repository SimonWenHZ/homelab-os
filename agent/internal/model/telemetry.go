// Package model defines shared telemetry data-transfer structures.
package model

import (
	"encoding/json"
	"time"

	"homelab-agent/internal/config"
)

type FanTelemetry struct {
	Available    bool    `json:"available"`
	Chip         string  `json:"chip"`
	HwmonName    string  `json:"hwmonName"`
	RPM          int     `json:"rpm"`
	Mode         string  `json:"mode"` // "auto" | "manual" | "full"
	DutyPct      int     `json:"dutyPct"`
	PWM          int     `json:"pwm"`
	CPUPeciC     float64 `json:"cpuPeciC"`
	BoardTempC   float64 `json:"boardTempC"`
	VrmTempC     float64 `json:"vrmTempC"`
	AutoStartC   int     `json:"autoStartC"`
	AutoStopC    int     `json:"autoStopC"`
	AutoRampC    int     `json:"autoRampC"`
	AutoFullC    int     `json:"autoFullC"`
	AutoStartPct int     `json:"autoStartPct"`
	ThermalGuard bool    `json:"thermalGuard,omitempty"`
}

type USBDevice struct {
	Bus       int    `json:"bus"`
	DevPath   string `json:"devPath"`
	PortLabel string `json:"portLabel,omitempty"`
	// Onboard marks a device soldered to the board (card reader, Bluetooth): it is
	// listed under Label instead of occupying an external port.
	Onboard     bool     `json:"onboard,omitempty"`
	Label       string   `json:"label,omitempty"`
	Name        string   `json:"name"`
	VendorID    string   `json:"vendorId"`
	ProductID   string   `json:"productId"`
	SpeedMbps   float64  `json:"speedMbps,omitempty"`
	MaxPowerMa  *int     `json:"maxPowerMa,omitempty"`
	DeviceClass string   `json:"deviceClass"`
	BlockDevice string   `json:"blockDevice,omitempty"`
	ReadMBs     *float64 `json:"readMBs,omitempty"`
	WriteMBs    *float64 `json:"writeMBs,omitempty"`
}

type USBSlot struct {
	PortLabel string `json:"portLabel"`
	State     string `json:"state"`
}

// TFCardTelemetry is the built-in card reader: Inserted is false while the slot is
// empty, so the panel can say "no card" instead of assuming the reader is in use.
type TFCardTelemetry struct {
	Inserted bool    `json:"inserted"`
	SizeGB   float64 `json:"sizeGb,omitempty"`
	Block    string  `json:"block,omitempty"`
}

type HardwareIOTelemetry struct {
	USB2Slots     []USBSlot         `json:"usb2Slots"`
	USB3Slots     []USBSlot         `json:"usb3Slots"`
	USBDevices    []USBDevice       `json:"usbDevices"`
	HDMI          string            `json:"hdmi"`
	DP            string            `json:"dp"`
	Console       string            `json:"console"`
	ConsoleActive *bool             `json:"consoleActive,omitempty"`
	TFCard        *TFCardTelemetry  `json:"tfCard,omitempty"`
	DiskActiveMBs *float64          `json:"diskActiveMBs,omitempty"`
	LANPorts      map[string]string `json:"lanPorts,omitempty"`
}

// Only the current prefix and counts leave the router. Keep earlier assignments
// and the PPP session key on the local data volume.
type WANAddressSummary struct {
	Prefix        string    `json:"ipv6Prefix,omitempty"`
	Since         int64     `json:"since"`
	Redials       int       `json:"redials"`
	IPv4Changes   int       `json:"ipv4Changes"`
	PrefixChanges int       `json:"prefixChanges"`
	IP            string    `json:"-"`
	Observed      time.Time `json:"-"`
}

func (s *WANAddressSummary) Current(ip string, now time.Time) *WANAddressSummary {
	if s == nil || ip == "" || ip != s.IP || now.Sub(s.Observed) > 65*time.Second {
		return nil
	}
	return s
}

// Rates are bytes/second. Keep the original sampling clock across tabs and
// clients: a telemetry refresh or a missed poll must not invent a sample.
type RateSample struct {
	At   int64 `json:"at"`
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
}

// Only count hours actually observed by this agent. Missing probes stay unknown.
type WANHour struct {
	Hour       int64   `json:"hour"`
	Samples    int     `json:"samples"`
	Online     int     `json:"online"`
	MaxLatency float64 `json:"maxLatency"`
}

type ActiveApp struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Color string `json:"color"`
	Conns int    `json:"conns"`
}

type ActiveAppsSummary struct {
	Ts   int64       `json:"ts"`
	Apps []ActiveApp `json:"apps"`
}

type TrafficTotals struct {
	Total uint64 `json:"total"`
	Proxy uint64 `json:"proxy"`
}

// NetControllerTelemetry groups the wired Ethernet controllers found on the PCI bus.
// It replaces any guess about the board's NIC array with what the kernel enumerates.
type NetControllerTelemetry struct {
	Vendor string `json:"vendor"`
	Chip   string `json:"chip"`
	Count  int    `json:"count"`
}

type SystemTelemetry struct {
	Host           string                   `json:"host"`
	Model          string                   `json:"model,omitempty"`
	CPUModel       string                   `json:"cpuModel,omitempty"`
	NetControllers []NetControllerTelemetry `json:"netControllers,omitempty"`
	OSVersion      string                   `json:"osVersion"`
	KernelVersion  string                   `json:"kernelVersion"`
	CPUPct         *float64                 `json:"cpuPct"`
	CPUCores       [4]*float64              `json:"cpuCores"`
	MemUsedGB      *float64                 `json:"memUsedGb"`
	MemTotalGB     *float64                 `json:"memTotalGb"`
	UptimeSec      int64                    `json:"uptimeSec"`
	TempC          *float64                 `json:"tempC"`
	CPUPowerW      *float64                 `json:"cpuPowerW,omitempty"`
	Load1          *float64                 `json:"load1"`
	LanIP          string                   `json:"lanIp,omitempty"`
	WanIP          string                   `json:"wanIp"`
	WanAddress     *WANAddressSummary       `json:"wanAddress,omitempty"`
	WanISP         string                   `json:"wanIsp,omitempty"`
	WanASN         string                   `json:"wanAsn,omitempty"`
	WanCarrierID   string                   `json:"wanCarrierId,omitempty"`
	WanOnline      bool                     `json:"wanOnline"`
	WanLatencyMs   *float64                 `json:"wanLatencyMs"`       // to a public host
	WanHopMs       *float64                 `json:"wanHopMs,omitempty"` // to the carrier gateway
	ConntrackCount *int                     `json:"conntrackCount"`
	FanRPM         *int                     `json:"fanRpm"`
	Fan            *FanTelemetry            `json:"fan,omitempty"`
	HardwareIO     *HardwareIOTelemetry     `json:"hardwareIo,omitempty"`
	// Chassis is the enclosure the drawing must show, straight from site.json.
	Chassis *ChassisSpec `json:"chassis,omitempty"`
}

// ChassisSpec is the enclosure geometry and panel layout handed to the drawing.
// Every length is millimetres measured on the real case.
type ChassisSpec struct {
	Model    string        `json:"model,omitempty"`
	Plate    string        `json:"plate,omitempty"`
	WidthMm  float64       `json:"widthMm"`
	DepthMm  float64       `json:"depthMm"`
	HeightMm float64       `json:"heightMm"`
	CornerMm float64       `json:"cornerMm"`
	Louvres  int           `json:"louvres,omitempty"`
	Cooling  string        `json:"cooling,omitempty"`
	Front    []ChassisPort `json:"front"`
	Rear     []ChassisPort `json:"rear"`
	Sides    []ChassisSide `json:"sides,omitempty"`
}

// ChassisPort is one connector or lamp on an end panel.
type ChassisPort struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Label  string  `json:"label,omitempty"`
	Rotate bool    `json:"rotate,omitempty"`
}

// ChassisSide lists the openings carved into a long side, front to back.
type ChassisSide struct {
	Side     string             `json:"side"`
	Features []ChassisSideEntry `json:"features,omitempty"`
}

// ChassisSideEntry is one opening on a side panel.
type ChassisSideEntry struct {
	Kind  string  `json:"kind"`
	At    float64 `json:"at"`
	Count int     `json:"count,omitempty"`
}

type PortTelemetry struct {
	ID         string   `json:"id"`
	Status     string   `json:"status"`
	SpeedMbps  *int     `json:"speedMbps"`
	Duplex     string   `json:"duplex"`
	RxMbps     *float64 `json:"rxMbps"`
	TxMbps     *float64 `json:"txMbps"`
	CRCErrors  uint64   `json:"crcErrors"`
	RatesValid bool     `json:"ratesValid"`
}

type DiskTelemetry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	Mount      string `json:"mount"`
	Device     string `json:"device"`
	Filesystem string `json:"filesystem"`
	Role       string `json:"role"`
	// FormFactor is the physical shape configured for this bay (site.json), never inferred.
	FormFactor string `json:"formFactor,omitempty"`
	// SmartKey is the block device basename the S.M.A.R.T. endpoint expects.
	SmartKey string   `json:"smartKey,omitempty"`
	UsedGB   float64  `json:"usedGb"`
	TotalGB  float64  `json:"totalGb"`
	TempC    float64  `json:"tempC"`
	ReadMBs  *float64 `json:"readMBs,omitempty"` // nil until measured
	WriteMBs *float64 `json:"writeMBs,omitempty"`
	State    string   `json:"state"`
}

type ClientTelemetry struct {
	MAC           string    `json:"mac"`
	IP            string    `json:"ip"`
	Hostname      string    `json:"hostname"`
	Alias         string    `json:"alias,omitempty"`
	Model         string    `json:"model,omitempty"`
	FixedIP       bool      `json:"fixedIp"`
	Online        bool      `json:"online"`
	Interface     string    `json:"iface"`
	Band          string    `json:"band"`
	SSID          string    `json:"ssid,omitempty"`
	UplinkNode    string    `json:"uplinkNode"`
	SignalDbm     int       `json:"signalDbm,omitempty"`
	SNR           int       `json:"snr,omitempty"`
	LinkSpeedMbps int       `json:"linkSpeedMbps,omitempty"`
	RxMbps        float64   `json:"rxMbps"`
	TxMbps        float64   `json:"txMbps"`
	TotalRxGB     float64   `json:"totalRxGb"`
	TotalTxGB     float64   `json:"totalTxGb"`
	UptimeSec     int64     `json:"uptimeSec"`
	Conns         int       `json:"conns"`
	HistoryRx     []float64 `json:"historyRx,omitempty"`
	HistoryTx     []float64 `json:"historyTx,omitempty"`
}

type DockerTelemetry struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Image      string   `json:"image"`
	Stack      string   `json:"stack"`
	Status     string   `json:"status"`
	Uptime     string   `json:"uptime"`
	Ports      string   `json:"ports"`
	Network    string   `json:"network"`
	Volumes    []string `json:"volumes"`
	CPUPct     float64  `json:"cpuPct"`
	MemMB      float64  `json:"memMb"`
	MemLimitMB float64  `json:"memLimitMb"`
	Role       string   `json:"role,omitempty"`
	WebURL     string   `json:"webUrl,omitempty"`
}

type MihomoFlow struct {
	Source       string  `json:"source,omitempty"`
	Controllable bool    `json:"controllable"`
	ID           string  `json:"id"`
	Time         string  `json:"time"`
	SourceIP     string  `json:"sourceIp"`
	Host         string  `json:"host"`
	Port         int     `json:"port"`
	Network      string  `json:"network"`
	Rule         string  `json:"rule"`
	RulePayload  string  `json:"rulePayload"`
	Egress       string  `json:"egress"`
	IsProxy      bool    `json:"isProxy"`
	DownloadMB   float64 `json:"downloadMb"`
	UploadMB     float64 `json:"uploadMb"`
}

type MihomoDomainStat struct {
	Domain      string  `json:"domain"`
	Rule        string  `json:"rule"`
	Egress      string  `json:"egress"`
	IsProxy     bool    `json:"isProxy"`
	DownGB      float64 `json:"downGb"`
	UpGB        float64 `json:"upGb"`
	Connections int     `json:"connections"`
}

type MihomoRuleProvider struct {
	Name      string `json:"name"`
	Behavior  string `json:"behavior"`
	RuleCount int    `json:"ruleCount"`
	UpdatedAt string `json:"updatedAt"`
}

type MihomoTelemetry struct {
	ProxyRatePending bool                       `json:"proxyRatePending,omitempty"`
	ProxyRates       []RateSample               `json:"proxyRates"`
	Rates            []RateSample               `json:"rates"`
	Selections       map[string]string          `json:"selections,omitempty"`
	MemorySource     string                     `json:"memorySource,omitempty"`
	TunStack         string                     `json:"tunStack,omitempty"`
	Online           bool                       `json:"online"`
	Version          string                     `json:"version"`
	Mode             string                     `json:"mode"`
	MemoryMB         float64                    `json:"memoryMb"`
	Connections      int                        `json:"connections"`
	ProxyTrafficGB   float64                    `json:"proxyTrafficGb"`
	DirectTrafficGB  float64                    `json:"directTrafficGb"`
	ProxyRateMbps    float64                    `json:"proxyRateMbps"`
	DirectRateMbps   float64                    `json:"directRateMbps"`
	Proxies          map[string]json.RawMessage `json:"proxies,omitempty"`
	Flows            []MihomoFlow               `json:"flows,omitempty"`
	DomainStats      []MihomoDomainStat         `json:"domainStats,omitempty"`
	RuleProviders    []MihomoRuleProvider       `json:"ruleProviders,omitempty"`
}

type TailscaleTelemetry struct {
	Online      bool   `json:"online"`
	IP          string `json:"ip"`
	Version     string `json:"version"`
	DirectPeers int    `json:"directPeers"`
	RelayPeers  int    `json:"relayPeers"`
}

type HostServiceTelemetry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Running bool   `json:"running"`
	Enabled bool   `json:"enabled"`
}

type SQMTelemetry struct {
	Enabled  bool   `json:"enabled"`
	Iface    string `json:"iface"`
	DownKbps int    `json:"downKbps"`
	UpKbps   int    `json:"upKbps"`
	Qdisc    string `json:"qdisc"`
}

// ChannelNeighbor is one channel's share of the scanned neighbourhood.
// Strongest is the firmware's 0..100 relative reading, not dBm.
type ChannelNeighbor struct {
	Channel   int `json:"channel"`
	Count     int `json:"count"`
	Strongest int `json:"strongest"`
}

type RadioTelemetry struct {
	Iface             string  `json:"iface"`
	SSID              string  `json:"ssid"`
	Band              string  `json:"band"`
	Channel           int     `json:"channel"`
	FreqGHz           string  `json:"freqGhz"`
	WidthMHz          int     `json:"widthMhz,omitempty"`
	TxPowerDbm        int     `json:"txPowerDbm"`
	NoiseFloorDbm     int     `json:"noiseFloorDbm"`
	MaxRateMbps       float64 `json:"maxRateMbps"`
	CoChannelExternal int     `json:"coChannelExternal"`
	StrongNeighbors   int     `json:"strongNeighbors"`
	StrongestDbm      int     `json:"strongestDbm"`
	ClientsCount      int     `json:"clientsCount"`
	// ChannelAuto marks a radio whose UI channel is set to "auto": the firmware
	// reports no operating channel and Channel stays 0.
	ChannelAuto bool `json:"channelAuto,omitempty"`
	// NeighborsScanned says whether a sweep actually ran. Without it a zero
	// neighbour count means "not measured", never "the air is empty".
	NeighborsScanned bool `json:"neighborsScanned,omitempty"`
	// NeighborTotal is how many distinct neighbouring APs a sweep found.
	NeighborTotal int `json:"neighborTotal,omitempty"`
	// NeighborStrength is the strongest neighbour on the firmware's 0..100
	// relative scale. It is NOT dBm, so StrongestDbm stays 0 on this path.
	NeighborStrength int `json:"neighborStrength,omitempty"`
	// NeighborByChannel groups the neighbours by channel; frequencies outside
	// the band are dropped by the collector.
	NeighborByChannel []ChannelNeighbor `json:"neighborByChannel,omitempty"`
}

type APNodeTelemetry struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Model             string `json:"model,omitempty"`
	Location          string `json:"location,omitempty"`
	IP                string `json:"ip,omitempty"`
	MAC               string `json:"mac,omitempty"`
	Backhaul          string `json:"backhaul,omitempty"`
	BackhaulSpeedMbps int    `json:"backhaulSpeedMbps,omitempty"`
	BackhaulSignalDbm int    `json:"backhaulSignalDbm,omitempty"`
	Channel5g         string `json:"channel5g,omitempty"`
	Channel24g        string `json:"channel24g,omitempty"`
	Clients5g         int    `json:"clients5g"`
	Clients24g        int    `json:"clients24g"`
	ClientsIot        int    `json:"clientsIot"`
	ClientsWired      int    `json:"clientsWired"`
	Online            bool   `json:"online"`
}

type TelemetrySnapshot struct {
	ActiveApps *ActiveAppsSummary `json:"activeApps,omitempty"`
	Traffic24h *TrafficTotals     `json:"traffic24h,omitempty"`
	WANRates   []RateSample       `json:"wanRates"`
	WANHours   []WANHour          `json:"wanHours"`
	APNodes    []APNodeTelemetry  `json:"apNodes,omitempty"`
	Mode       string             `json:"mode"`
	Compact    bool               `json:"compact,omitempty"`
	Timestamp  int64              `json:"timestamp"`
	System     SystemTelemetry    `json:"system"`
	Ports      []PortTelemetry    `json:"ports"`
	Disks      []DiskTelemetry    `json:"disks"`
	Clients    []ClientTelemetry  `json:"clients"`
	Docker     []DockerTelemetry  `json:"docker"`
	// PrivateDomains lets the console label the site's own domains.
	PrivateDomains []string `json:"privateDomains,omitempty"`
	// ProxyView carries the site's display preferences for proxy groups.
	ProxyView *config.ProxyViewConfig `json:"proxyView,omitempty"`
	Mihomo    MihomoTelemetry         `json:"mihomo"`
	Tailscale TailscaleTelemetry      `json:"tailscale"`
	Services  []HostServiceTelemetry  `json:"services"`
	SQM       SQMTelemetry            `json:"sqm"`
}

type SpeedTestResult struct {
	HasResult bool    `json:"hasResult"`
	DownMbps  float64 `json:"downMbps"`
	UpMbps    float64 `json:"upMbps"`
	LatencyMs float64 `json:"latencyMs"`
	JitterMs  float64 `json:"jitterMs"`
	DownBytes int64   `json:"downBytes,omitempty"`
	UpBytes   int64   `json:"upBytes,omitempty"`
	Server    string  `json:"server"`
	ISP       string  `json:"isp"`
	Timestamp string  `json:"timestamp"`
	// DownLowerBound marks a downstream figure measured on one TCP stream against
	// a public mirror. It is a floor: the line may still be faster.
	DownLowerBound bool `json:"downLowerBound,omitempty"`
	// DownSource names the mirror that produced the downstream figure.
	DownSource string `json:"downSource,omitempty"`
}

type SpeedSample struct {
	Ms   int64   `json:"ms"`
	Mbps float64 `json:"mbps"`
}

// Samples use elapsed time so skipped intervals do not compress a run.
type SpeedSamples []SpeedSample

func (samples SpeedSamples) Valid() bool {
	if len(samples) > 180 {
		return false
	}
	for i, p := range samples {
		if p.Ms < 0 || p.Ms > 180000 || p.Mbps < 0 || p.Mbps > 100000 || (i > 0 && p.Ms <= samples[i-1].Ms) {
			return false
		}
	}
	return true
}
