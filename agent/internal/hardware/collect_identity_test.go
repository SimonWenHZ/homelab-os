package hardware

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestReadBoardModelPrefersSysinfo(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tmp/sysinfo/model"), "Vendor Board X1\n")
	writeFile(t, filepath.Join(root, "sys/devices/virtual/dmi/id/product_name"), "dmi-name")
	writeFile(t, filepath.Join(root, "sys/devices/virtual/dmi/id/sys_vendor"), "DmiVendor")
	if got := ReadBoardModel(root); got != "Vendor Board X1" {
		t.Fatalf("ReadBoardModel = %q", got)
	}
}

func TestReadBoardModelFallsBackToDMI(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "sys/devices/virtual/dmi/id/product_name"), "Board X1")
	writeFile(t, filepath.Join(root, "sys/devices/virtual/dmi/id/sys_vendor"), "Vendor")
	if got := ReadBoardModel(root); got != "Vendor Board X1" {
		t.Fatalf("ReadBoardModel = %q", got)
	}
	if got := ReadBoardModel(t.TempDir()); got != "" {
		t.Fatalf("empty root should yield empty model, got %q", got)
	}
}

func TestReadCPUModelComposesCoresAndThreads(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "proc/cpuinfo"), `processor	: 0
model name	: Intel(R) Celeron(R) J4125 CPU @ 2.00GHz
physical id	: 0
core id		: 0
cpu cores	: 2

processor	: 1
model name	: Intel(R) Celeron(R) J4125 CPU @ 2.00GHz
physical id	: 0
core id		: 1
cpu cores	: 2

processor	: 2
physical id	: 0
core id		: 0
cpu cores	: 2

processor	: 3
physical id	: 0
core id		: 1
cpu cores	: 2
`)
	want := "Intel Celeron J4125 @ 2.00GHz (2C/4T)"
	if got := ReadCPUModel(root); got != want {
		t.Fatalf("ReadCPUModel = %q, want %q", got, want)
	}
}

func TestReadNetControllersGroupsByChip(t *testing.T) {
	root := t.TempDir()
	pci := filepath.Join(root, "sys/bus/pci/devices")
	for _, d := range []struct{ name, class, vendor, device, subsys string }{
		{"0000:01:00.0", "0x020000", "0x10ec", "0x8168", "0x0123"},
		{"0000:02:00.0", "0x020000", "0x10ec", "0x8168", "0x0123"},
		{"0000:03:00.0", "0x028000", "0x8086", "0x2526", ""}, // wireless, not a wired NIC
	} {
		writeFile(t, filepath.Join(pci, d.name, "class"), d.class)
		writeFile(t, filepath.Join(pci, d.name, "vendor"), d.vendor)
		writeFile(t, filepath.Join(pci, d.name, "device"), d.device)
		if d.subsys != "" {
			writeFile(t, filepath.Join(pci, d.name, "subsystem_device"), d.subsys)
		}
	}
	got := ReadNetControllers(root)
	if len(got) != 1 {
		t.Fatalf("ReadNetControllers = %+v", got)
	}
	if got[0].Vendor != "Realtek" || got[0].Chip != "RTL8111H" || got[0].Count != 2 {
		t.Fatalf("unexpected controller: %+v", got[0])
	}
}

func TestSmartHealthPctReadsLifeLeft(t *testing.T) {
	life := 86
	if got := SmartHealthPct([]SmartAttr{{ID: 231, Raw: "86"}}); got == nil || *got != life {
		t.Fatalf("ID231 health = %v", got)
	}
	// 233 counts wear, so the remaining life is inverted.
	if got := SmartHealthPct([]SmartAttr{{ID: 233, Raw: "14"}}); got == nil || *got != 86 {
		t.Fatalf("ID233 health = %v", got)
	}
	if got := SmartHealthPct([]SmartAttr{{ID: 5, Raw: "0"}}); got != nil {
		t.Fatalf("no life attribute should stay nil, got %v", *got)
	}
	if got := SmartHealthPct([]SmartAttr{{ID: 231, Raw: "255"}}); got != nil {
		t.Fatalf("out-of-range value should stay nil, got %v", *got)
	}
}

func TestSmartAttrNameReplacesUnknown(t *testing.T) {
	if got := smartAttrName(231, "Unknown SSD Attribute"); got != "厂商专有 SSD 属性 (ID 231)" {
		t.Fatalf("name = %q", got)
	}
	if got := smartAttrName(170, "Unknown Attribute"); got != "厂商专有属性 (ID 170)" {
		t.Fatalf("name = %q", got)
	}
	if got := smartAttrName(194, "Temperature Celsius"); got != "Temperature Celsius" {
		t.Fatalf("known name should pass through, got %q", got)
	}
}
