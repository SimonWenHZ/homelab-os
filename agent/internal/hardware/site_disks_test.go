package hardware

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"homelab-agent/internal/config"
)

func siteWithDisks(primary, secondary string) *config.SiteConfig {
	return &config.SiteConfig{StorageMounts: config.StorageMountsConfig{PrimaryBlock: primary, SecondaryBlock: secondary}}
}

func TestSmartDevicesFollowSite(t *testing.T) {
	for _, c := range []struct {
		site *config.SiteConfig
		want map[string]string
	}{
		// Real kernel names are the keys and nvme/sata stay as aliases for older links;
		// an NVMe namespace is read through its controller, which is what smartctl wants.
		{siteWithDisks("/dev/nvme0n1p4", "/dev/sda2"), map[string]string{"nvme0n1": "/dev/nvme0", "nvme0": "/dev/nvme0", "nvme": "/dev/nvme0", "sda": "/dev/sda", "sata": "/dev/sda"}},
		{siteWithDisks("/dev/nvme1n1p1", "/dev/sdb1"), map[string]string{"nvme1n1": "/dev/nvme1", "nvme1": "/dev/nvme1", "nvme": "/dev/nvme1", "sdb": "/dev/sdb", "sata": "/dev/sdb"}},
		{siteWithDisks("/dev/nvme0n1p1", ""), map[string]string{"nvme0n1": "/dev/nvme0", "nvme0": "/dev/nvme0", "nvme": "/dev/nvme0"}},
		{nil, map[string]string{}},
	} {
		if got := SmartDevices(c.site); !maps.Equal(got, c.want) {
			t.Errorf("SmartDevices = %v, want %v", got, c.want)
		}
	}
}

func TestDriveTempMatchesConfiguredDisk(t *testing.T) {
	root := t.TempDir()
	for hwmon, d := range map[string][2]string{"hwmon0": {"sda", "61000"}, "hwmon1": {"sdb", "34000"}} {
		dir := filepath.Join(root, hwmon)
		if err := os.MkdirAll(filepath.Join(dir, "device/block", d[0]), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]string{"name": "drivetemp\n", "temp1_input": d[1] + "\n"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for base, want := range map[string]float64{"sda": 61, "sdb": 34, "sdc": 0, "": 0} {
		if got := readDriveTempC(root, base); got != want {
			t.Errorf("temperature of %q = %v, want %v", base, got, want)
		}
	}
}

// A rate is only shown while it is backed by a valid interval.
func TestDiskRatesExpire(t *testing.T) {
	site := siteWithDisks("/dev/nvme0n1p1", "/dev/sda1")
	prev, rates := map[string]DiskIOSample{}, map[string]DiskIORate{}
	now := time.Now()
	step := func(d time.Duration, sectors uint64) bool {
		now = now.Add(d)
		UpdateDiskIORates(site, now, map[string][2]uint64{"sda": {sectors, sectors}}, prev, rates)
		_, ok := rates["sda"]
		return ok
	}
	if step(0, 1000) {
		t.Fatal("first sample must not have a rate")
	}
	if !step(time.Second, 3000) {
		t.Fatal("second sample must have a rate")
	}
	if !step(50*time.Millisecond, 3000) || rates["sda"].ReadMBs == 0 {
		t.Fatal("a too short interval must keep the previous rate")
	}
	if step(time.Minute, 9000) {
		t.Fatal("a long pause must drop the rate")
	}
	step(time.Second, 9500)
	if step(time.Second, 10) {
		t.Fatal("a counter reset must drop the rate")
	}
	step(time.Second, 20)
	UpdateDiskIORates(site, now.Add(time.Second), map[string][2]uint64{}, prev, rates)
	if len(rates) != 0 || len(prev) != 0 {
		t.Fatalf("removed disk is still reported: %v", rates)
	}
}
