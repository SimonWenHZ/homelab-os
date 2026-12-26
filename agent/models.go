package main

import (
	"homelab-agent/internal/model"
	"sync"
)

type (
	SystemTelemetry      = model.SystemTelemetry
	PortTelemetry        = model.PortTelemetry
	DiskTelemetry        = model.DiskTelemetry
	ClientTelemetry      = model.ClientTelemetry
	DockerTelemetry      = model.DockerTelemetry
	MihomoFlow           = model.MihomoFlow
	MihomoDomainStat     = model.MihomoDomainStat
	MihomoRuleProvider   = model.MihomoRuleProvider
	MihomoTelemetry      = model.MihomoTelemetry
	TailscaleTelemetry   = model.TailscaleTelemetry
	HostServiceTelemetry = model.HostServiceTelemetry
	SQMTelemetry         = model.SQMTelemetry
	FanTelemetry         = model.FanTelemetry
	ChassisSpec          = model.ChassisSpec
	ChassisPort          = model.ChassisPort
	ChassisSide          = model.ChassisSide
	ChassisSideEntry     = model.ChassisSideEntry
	RadioTelemetry       = model.RadioTelemetry
	ChannelNeighbor      = model.ChannelNeighbor
	APNodeTelemetry      = model.APNodeTelemetry
	TelemetrySnapshot    = model.TelemetrySnapshot
	SpeedTestResult      = model.SpeedTestResult
	SpeedSample          = model.SpeedSample
	SpeedSamples         = model.SpeedSamples
)

type cachedTelemetryPayload struct {
	fullOnce, compactOnce       sync.Once
	fullZipOnce, compactZipOnce sync.Once
	history                     *TelemetrySnapshot
	fullJSON                    []byte
	fullGzip                    []byte
	compactJSON                 []byte
	compactGzip                 []byte
}

type SpeedHistoryItem struct {
	DownSamples SpeedSamples `json:"downSamples,omitempty"`
	UpSamples   SpeedSamples `json:"upSamples,omitempty"`
	ID          string       `json:"id"`
	Type        string       `json:"type"` // "lan" | "wan" | "proxy"
	Timestamp   string       `json:"timestamp"`
	TsMs        int64        `json:"tsMs,omitempty"`
	DownMbps    float64      `json:"downMbps"`
	UpMbps      *float64     `json:"upMbps"`
	DownBytes   int64        `json:"downBytes,omitempty"` // data used by the test; 0 on records made before it was counted
	UpBytes     int64        `json:"upBytes,omitempty"`
	LatencyMs   float64      `json:"latencyMs"`
	JitterMs    float64      `json:"jitterMs"`
	Target      string       `json:"target"`
	Room        string       `json:"room,omitempty"`
	PointX      float64      `json:"pointX,omitempty"`
	PointY      float64      `json:"pointY,omitempty"`
	Device      string       `json:"device,omitempty"`
	Note        string       `json:"note,omitempty"`
	Source      string       `json:"source,omitempty"`
}

type FloorplanPoint struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type FloorplanPins struct {
	Living  FloorplanPoint `json:"living"`
	Bedroom FloorplanPoint `json:"bedroom"`
}

type dockerStatSample struct {
	CPUPct     float64
	MemMB      float64
	MemLimitMB float64
	// Phase 3: identity and counters for the 24 hour history.
	Name         string
	Sampled      bool
	HasNet       bool
	NetRx, NetTx uint64
}

type apClientInfo struct {
	Ifname        string
	UplinkNode    string
	Band          string
	SSID          string
	Hostname      string
	Online        bool
	UptimeSec     int64
	SignalDbm     int
	SNR           int
	LinkSpeedMbps int
	RxMbps        float64
	TxMbps        float64
	TotalRxGB     float64
	TotalTxGB     float64
}
