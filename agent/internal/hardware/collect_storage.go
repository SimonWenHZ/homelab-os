package hardware

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/model"
	"homelab-agent/internal/sysx"
)

// DiskIOSample stores one /proc/diskstats sector counter snapshot.
type DiskIOSample struct {
	ReadSectors  uint64
	WriteSectors uint64
	At           time.Time
}

// DiskIORate holds computed read/write throughput in MB/s.
type DiskIORate struct {
	ReadMBs  float64
	WriteMBs float64
}

// TrackedBlockDevices returns the kernel block basenames for primary and secondary storage.
func TrackedBlockDevices(site *config.SiteConfig) (primary, secondary string) {
	if site == nil {
		return "", ""
	}
	return config.BlockBaseName(site.PrimaryBlockDevice()), config.BlockBaseName(site.SecondaryBlockDevice())
}

// ReadBlockDiskStats reads /proc/diskstats (pure kernel RAM, never wakes sleeping HDDs).
func ReadBlockDiskStats(site *config.SiteConfig) map[string][2]uint64 {
	res := make(map[string][2]uint64, 4)
	primary, secondary := TrackedBlockDevices(site)
	if primary == "" && secondary == "" {
		return res
	}
	b, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 10 {
			continue
		}
		dev := f[2]
		if (primary == "" || dev != primary) && (secondary == "" || dev != secondary) {
			continue
		}
		rSec, err1 := strconv.ParseUint(f[5], 10, 64)
		wSec, err2 := strconv.ParseUint(f[9], 10, 64)
		if err1 == nil && err2 == nil {
			res[dev] = [2]uint64{rSec, wSec}
		}
	}
	return res
}

// ReadSataDriveTempC reads the kernel drivetemp hwmon temperature of block device base in Celsius.
func ReadSataDriveTempC(base string) float64 { return readDriveTempC("/sys/class/hwmon", base) }

func readDriveTempC(root, base string) float64 {
	if base == "" {
		return 0
	}
	paths, _ := filepath.Glob(filepath.Join(root, "hwmon*/name"))
	for _, p := range paths {
		if ReadTrim(p) != "drivetemp" {
			continue
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(p), "device/block", base)); err != nil {
			continue // another disk's sensor
		}
		tempPath := filepath.Join(filepath.Dir(p), "temp1_input")
		if v, err := strconv.ParseFloat(ReadTrim(tempPath), 64); err == nil && v > 0 {
			return sysx.Round1(v / 1000.0)
		}
	}
	return 0
}

// BlockKeyForDevice returns the normalized block device basename for dev.
func BlockKeyForDevice(dev string) string {
	return config.BlockBaseName(dev)
}

// UpdateDiskIORates folds current /proc/diskstats sector counts into prev/rates maps.
// A device without a valid interval (first sample, long pause, counter reset, removed)
// loses its rate instead of keeping an old one. It reports whether secondary SATA storage had non-zero I/O in this interval.
func UpdateDiskIORates(site *config.SiteConfig, now time.Time, cur map[string][2]uint64, prev map[string]DiskIOSample, rates map[string]DiskIORate) bool {
	_, secondary := TrackedBlockDevices(site)
	sataActive := false
	for dev := range prev {
		if _, ok := cur[dev]; !ok {
			delete(prev, dev)
			delete(rates, dev)
		}
	}
	for dev, sec := range cur {
		p, ok := prev[dev]
		dt := now.Sub(p.At).Seconds()
		if ok && dt <= 0.1 {
			continue // too short to measure; the previous sample is still the baseline
		}
		prev[dev] = DiskIOSample{ReadSectors: sec[0], WriteSectors: sec[1], At: now}
		if !ok || dt > 30 || sec[0] < p.ReadSectors || sec[1] < p.WriteSectors {
			delete(rates, dev)
			continue
		}
		dRead, dWrite := sec[0]-p.ReadSectors, sec[1]-p.WriteSectors
		rMBs := math.Round(float64(dRead)*512.0/(1024.0*1024.0)/dt*10000) / 10000
		wMBs := math.Round(float64(dWrite)*512.0/(1024.0*1024.0)/dt*10000) / 10000
		rates[dev] = DiskIORate{ReadMBs: rMBs, WriteMBs: wMBs}
		if secondary != "" && dev == secondary && (dRead > 0 || dWrite > 0) {
			sataActive = true
		}
	}
	return sataActive
}

func nvmeControllerName(base string) string {
	if !strings.HasPrefix(base, "nvme") {
		return ""
	}
	if idx := strings.LastIndexByte(base, 'n'); idx > 4 {
		return base[:idx]
	}
	return base
}

// ReadNVMeTempC reads the primary NVMe controller hwmon temperature in Celsius.
func ReadNVMeTempC(primaryBase string) float64 {
	ctrl := nvmeControllerName(primaryBase)
	if ctrl == "" {
		return 0
	}
	paths, _ := filepath.Glob(filepath.Join("/sys/class/nvme", ctrl, "hwmon*/temp1_input"))
	for _, p := range paths {
		if v, err := strconv.ParseFloat(ReadTrim(p), 64); err == nil && v > 0 {
			return sysx.Round1(v / 1000.0)
		}
	}
	return 0
}

// MountedPaths parses /proc/mounts and returns the set of mounted target paths.
func MountedPaths() map[string]bool {
	res := make(map[string]bool)
	b, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			res[strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\").Replace(f[1])] = true
		}
	}
	return res
}

func readBlockModel(base, fallback string) string {
	if base != "" {
		if m := ReadTrim(filepath.Join("/sys/block", base, "device/model")); m != "" {
			return m
		}
	}
	return fallback
}

func stringOrDefault(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

type diskTargetSpec struct {
	id, name, model, mount, dev, fs, role string
	formFactor, smartKey                  string
	tempC                                 float64
	state                                 string
}

func buildDiskTargets(site *config.SiteConfig, nvmeTemp, sataTemp float64, sataState string) []diskTargetSpec {
	priMount := site.PrimaryStorageMount()
	secMount := site.SecondaryStorageMount()
	ovlMount := site.OverlayStorageMount()
	if priMount == "" && secMount == "" && ovlMount == "" {
		return nil
	}
	priDev := site.PrimaryBlockDevice()
	secDev := site.SecondaryBlockDevice()
	ovlDev := site.OverlayBlockDevice()
	priBase := config.BlockBaseName(priDev)
	secBase := config.BlockBaseName(secDev)
	nvmeModel := readBlockModel(priBase, "NVMe SSD")
	sataModel := readBlockModel(secBase, "SATA Drive")

	var targets []diskTargetSpec
	if priMount != "" {
		targets = append(targets, diskTargetSpec{
			id: "nvme-docker", name: stringOrDefault(site.StorageMounts.PrimaryLabel, "主应用数据盘"), model: nvmeModel,
			mount: priMount, dev: priDev, fs: stringOrDefault(site.StorageMounts.PrimaryFS, "ext4"),
			role: site.StorageMounts.PrimaryRole, formFactor: site.StorageMounts.PrimaryFormFactor,
			smartKey: priBase, tempC: nvmeTemp, state: "active",
		})
	}
	if secMount != "" {
		targets = append(targets, diskTargetSpec{
			id: "sata-data", name: stringOrDefault(site.StorageMounts.SecondaryLabel, "辅助数据盘"), model: sataModel,
			mount: secMount, dev: secDev, fs: stringOrDefault(site.StorageMounts.SecondaryFS, "exFAT"),
			role: site.StorageMounts.SecondaryRole, formFactor: site.StorageMounts.SecondaryFormFactor,
			smartKey: secBase, tempC: sataTemp, state: sataState,
		})
	}
	if ovlMount != "" {
		targets = append(targets, diskTargetSpec{
			id: "nvme-overlay", name: stringOrDefault(site.StorageMounts.OverlayLabel, "系统 Overlay"), model: nvmeModel,
			mount: ovlMount, dev: ovlDev, fs: stringOrDefault(site.StorageMounts.OverlayFS, "ext4"),
			role: site.StorageMounts.OverlayRole, formFactor: site.StorageMounts.OverlayFormFactor,
			smartKey: config.BlockBaseName(ovlDev), tempC: nvmeTemp, state: "active",
		})
	}
	return targets
}

// SampleDiskIO reads /proc/diskstats and folds it into prev and rates, which the caller
// keeps under its lock. It returns whether SATA is currently active/awake.
func SampleDiskIO(site *config.SiteConfig, now time.Time, prev map[string]DiskIOSample, rates map[string]DiskIORate, sataState *string, sataLastIO *time.Time) bool {
	if UpdateDiskIORates(site, now, ReadBlockDiskStats(site), prev, rates) {
		*sataLastIO, *sataState = now, "active"
	}
	return *sataState == "active" || (!sataLastIO.IsZero() && now.Sub(*sataLastIO) < 45*time.Second)
}

// ReadDisks collects capacity, temperature, and I/O telemetry for configured disks.
func ReadDisks(site *config.SiteConfig, sataState string, sataLastIO time.Time, rates map[string]DiskIORate, onNVMeTemp func(float64)) []model.DiskTelemetry {
	priBase := config.BlockBaseName(site.PrimaryBlockDevice())
	nvmeTemp := ReadNVMeTempC(priBase)
	if nvmeTemp == 0 {
		// An M.2 SATA SSD reports through drivetemp, not through the NVMe controller hwmon.
		nvmeTemp = ReadSataDriveTempC(priBase)
	}
	if nvmeTemp > 0 && onNVMeTemp != nil {
		onNVMeTemp(nvmeTemp)
	}
	if !sataLastIO.IsZero() && time.Since(sataLastIO) < 45*time.Second {
		sataState = "active"
	}
	if sataState == "" {
		sataState = "standby"
	}
	sataTemp := 0.0
	if sataState == "active" && site.SecondaryStorageMount() != "" {
		sataTemp = ReadSataDriveTempC(config.BlockBaseName(site.SecondaryBlockDevice()))
	}
	targets := buildDiskTargets(site, nvmeTemp, sataTemp, sataState)
	if len(targets) == 0 {
		return nil
	}
	mounts := MountedPaths()

	var disks []model.DiskTelemetry
	for _, t := range targets {
		if len(mounts) > 0 && !mounts[t.mount] {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(t.mount, &st); err != nil || st.Blocks == 0 {
			continue
		}
		totalBytes := float64(st.Blocks) * float64(st.Bsize)
		freeBytes := float64(st.Bfree) * float64(st.Bsize)
		usedBytes := totalBytes - freeBytes
		if usedBytes < 0 {
			usedBytes = 0
		}
		var readMBs, writeMBs *float64
		if r, ok := rates[BlockKeyForDevice(t.dev)]; ok {
			readMBs, writeMBs = &r.ReadMBs, &r.WriteMBs
		}
		disks = append(disks, model.DiskTelemetry{
			ID:         t.id,
			Name:       t.name,
			Model:      t.model,
			Mount:      t.mount,
			Device:     t.dev,
			Filesystem: t.fs,
			Role:       t.role,
			FormFactor: t.formFactor,
			SmartKey:   t.smartKey,
			TotalGB:    sysx.Round1(totalBytes / (1024 * 1024 * 1024)),
			UsedGB:     sysx.Round1(usedBytes / (1024 * 1024 * 1024)),
			TempC:      t.tempC,
			ReadMBs:    readMBs,
			WriteMBs:   writeMBs,
			State:      t.state,
		})
	}
	return disks
}

// ReadSataPowerState queries hdparm -C for the configured secondary block device.
func ReadSataPowerState(site *config.SiteConfig) string {
	secBase := config.BlockBaseName(site.SecondaryBlockDevice())
	if secBase == "" {
		return "unknown"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := sysx.Command(ctx, "hdparm", "-C", "/dev/"+secBase).CombinedOutput()
	if err != nil {
		return "unknown"
	}
	return ParseDrivePower(string(out))
}
