package hardware

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"homelab-agent/internal/model"
)

// pciClassEthernet is the PCI base class / sub class pair reported for wired NICs.
const pciClassEthernet = "0x020000"

// pciVendors shortens the PCI vendor id into the name shown in the console.
var pciVendors = map[string]string{
	"0x10ec": "Realtek",
	"0x8086": "Intel",
	"0x14e4": "Broadcom",
	"0x1969": "Qualcomm Atheros",
	"0x168c": "Qualcomm Atheros",
	"0x1d6a": "Aquantia",
	"0x15b3": "Mellanox",
	"0x1186": "D-Link",
	"0x1814": "Ralink",
}

// pciChips spells out the marketing name for the device ids seen on mini routers.
var pciChips = map[string]string{
	"0x10ec:0x8168": "RTL8111/8168/8211/8411",
	// The 8111/8168 family shares one PCI id; the subsystem id names the actual chip.
	"0x10ec:0x8168:0x0123": "RTL8111H",
	"0x10ec:0x8125":        "RTL8125 2.5GbE",
	"0x10ec:0x8126":        "RTL8126 5GbE",
	"0x8086:0x125b":        "I226-V",
	"0x8086:0x125c":        "I226-LM",
	"0x8086:0x15f3":        "I225-V",
	"0x8086:0x1533":        "I210",
	"0x8086:0x1539":        "I211",
	"0x14e4:0x165f":        "BCM5720",
}

func readOptional(root, rel string) string {
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ReadBoardModel returns the board identity the kernel exposes for this machine.
// OpenWrt/iStoreOS write a human readable one to /tmp/sysinfo/model; otherwise the
// DMI product name and vendor are combined so no caller has to guess the hardware.
func ReadBoardModel(root string) string {
	if v := readOptional(root, "tmp/sysinfo/model"); v != "" {
		return v
	}
	product := readOptional(root, "sys/devices/virtual/dmi/id/product_name")
	vendor := readOptional(root, "sys/devices/virtual/dmi/id/sys_vendor")
	switch {
	case product != "" && vendor != "" && !strings.Contains(strings.ToLower(product), strings.ToLower(vendor)):
		return vendor + " " + product
	case product != "":
		return product
	default:
		return vendor
	}
}

// ReadCPUModel returns the CPU marketing name plus its core/thread count.
func ReadCPUModel(root string) string {
	name, cores, threads := parseCPUInfo(readOptional(root, "proc/cpuinfo"))
	if name == "" {
		return ""
	}
	name = strings.Join(strings.Fields(normalizeCPUName(name)), " ")
	if cores > 0 && threads > 0 && !strings.Contains(name, "C/") {
		return fmt.Sprintf("%s (%dC/%dT)", name, cores, threads)
	}
	return name
}

// normalizeCPUName strips the trademark marks and the redundant "CPU" word so the
// full marketing name fits the console row, e.g.
// "Intel(R) Celeron(R) J4125 CPU @ 2.00GHz" -> "Intel Celeron J4125 @ 2.00GHz".
func normalizeCPUName(name string) string {
	r := strings.NewReplacer("(R)", "", "(TM)", "", " CPU @", " @", " CPU ", " ")
	return r.Replace(name)
}

// parseCPUInfo extracts the model name, physical core count and logical thread count.
func parseCPUInfo(text string) (name string, cores, threads int) {
	coreIDs := map[string]bool{}
	physID := "0"
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, val := strings.TrimSpace(k), strings.TrimSpace(v)
		switch key {
		case "processor":
			threads++
		case "model name":
			if name == "" {
				name = val
			}
		case "physical id":
			physID = val
		case "cpu cores":
			if n, err := strconv.Atoi(val); err == nil && n > cores {
				cores = n
			}
		case "core id":
			coreIDs[physID+"/"+val] = true
		}
	}
	if cores == 0 && len(coreIDs) > 0 {
		cores = len(coreIDs)
	}
	if cores > threads && threads > 0 {
		cores = threads
	}
	return name, cores, threads
}

// ReadNetControllers enumerates wired Ethernet controllers on the PCI bus and groups
// them by chip, so the console reports the NIC array this board actually has.
func ReadNetControllers(root string) []model.NetControllerTelemetry {
	paths, _ := filepath.Glob(filepath.Join(root, "sys/bus/pci/devices", "*"))
	counts := map[string]int{}
	names := map[string]model.NetControllerTelemetry{}
	for _, p := range paths {
		if readOptional(p, "class") != pciClassEthernet {
			continue
		}
		vendor := readOptional(p, "vendor")
		device := readOptional(p, "device")
		if vendor == "" || device == "" {
			continue
		}
		// Several Realtek gigabit chips share one PCI id, so the subsystem id is part
		// of the key: it is what tells an 8111H from the rest of the family.
		key := vendor + ":" + device
		if subsys := readOptional(p, "subsystem_device"); subsys != "" {
			key += ":" + subsys
		}
		counts[key]++
		names[key] = model.NetControllerTelemetry{Vendor: pciVendorName(vendor), Chip: pciChipName(key)}
	}
	out := make([]model.NetControllerTelemetry, 0, len(counts))
	for key, n := range counts {
		item := names[key]
		item.Count = n
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Chip < out[j].Chip
	})
	return out
}

func pciVendorName(id string) string {
	if v, ok := pciVendors[strings.ToLower(id)]; ok {
		return v
	}
	return strings.ToLower(id)
}

func pciChipName(key string) string {
	key = strings.ToLower(key)
	if v, ok := pciChips[key]; ok {
		return v
	}
	base := key
	if i := strings.LastIndex(base, ":"); i > 0 {
		base = base[:i]
		if v, ok := pciChips[base]; ok {
			return v
		}
	}
	_, device, _ := strings.Cut(base, ":")
	return device
}
