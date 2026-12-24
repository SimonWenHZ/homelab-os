package main

import (
	"sync"

	"homelab-agent/internal/hardware"
	"homelab-agent/internal/model"
)

// hostIdentity is the static part of this machine's identity. It never changes while the
// agent runs, so it is read once instead of on every telemetry tick.
type hostIdentity struct {
	model    string
	cpuModel string
	netCards []model.NetControllerTelemetry
}

var (
	identityOnce sync.Once
	identity     hostIdentity
)

func hostFacts() hostIdentity {
	identityOnce.Do(func() {
		identity = hostIdentity{
			model:    hardware.ReadBoardModel("/"),
			cpuModel: hardware.ReadCPUModel("/"),
			netCards: hardware.ReadNetControllers("/"),
		}
	})
	return identity
}
