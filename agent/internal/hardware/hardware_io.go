package hardware

import (
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/model"
)

type diskSample struct {
	at          time.Time
	read, write uint64
}

// IOCollector gathers USB, display, serial console, bridge FDB, and disk I/O
// telemetry from Linux sysfs. Callers must serialize calls and never mutate
// a previously published snapshot.
type IOCollector struct {
	root    string
	disks   map[string]diskSample
	devices map[string]model.USBDevice
	slots   map[string]string
}

// usbID returns the "vid:pid" of the USB device a block device belongs to, or ""
// when the device is not on the USB bus.
func (c *IOCollector) usbID(name string) string {
	link, err := os.Readlink(c.root + "/block/" + name)
	if err != nil {
		return ""
	}
	dir := filepath.Clean(filepath.Join(c.root, "block", link))
	for strings.HasPrefix(dir, c.root) && dir != c.root {
		if vid := ReadAttr(dir + "/idVendor"); vid != "" {
			return strings.ToLower(vid) + ":" + strings.ToLower(ReadAttr(dir+"/idProduct"))
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// tfCard reports the built-in card reader. An empty slot keeps the reader on the
// USB bus but carries no media, so only a removable block device with a non-zero
// size — and, when site.json names the reader, the reader's own USB id — counts
// as an inserted card.
func (c *IOCollector) tfCard(site *config.SiteConfig) *model.TFCardTelemetry {
	out := &model.TFCardTelemetry{}
	entries, err := os.ReadDir(c.root + "/block")
	if err != nil {
		return out
	}
	want := ""
	if site != nil {
		for _, o := range site.IOLayout.Onboard {
			if strings.Contains(strings.ToUpper(o.Label), "TF") && o.VendorID != "" {
				want = strings.ToLower(o.VendorID) + ":" + strings.ToLower(o.ProductID)
				break
			}
		}
	}
	for _, e := range entries {
		name := e.Name()
		if ReadAttr(c.root+"/block/"+name+"/removable") != "1" {
			continue
		}
		if want != "" && c.usbID(name) != want {
			continue
		}
		sectors, ok := ReadSysfsInt(c.root + "/block/" + name + "/size")
		if !ok || sectors <= 0 {
			continue
		}
		out.Inserted = true
		out.Block = name
		out.SizeGB = math.Round(float64(sectors)*512/1e9*10) / 10
		return out
	}
	return out
}

func (c *IOCollector) diskRates(name, key string, now time.Time, next map[string]diskSample) (*float64, *float64) {
	fields := strings.Fields(ReadAttr(c.root + "/block/" + name + "/stat"))
	if len(fields) < 7 {
		return nil, nil
	}
	r, e := strconv.ParseUint(fields[2], 10, 64)
	w, f := strconv.ParseUint(fields[6], 10, 64)
	if e != nil || f != nil {
		return nil, nil
	}
	prev, ok := c.disks[key]
	next[key] = diskSample{now, r, w}
	dt := now.Sub(prev.at).Seconds()
	if !ok || dt > 6 || r < prev.read || w < prev.write {
		return nil, nil
	}
	if dt < 0.2 {
		next[key] = prev
		return nil, nil
	}
	scale := 512.0 / 1e6 / dt
	rd, wr := float64(r-prev.read)*scale, float64(w-prev.write)*scale
	return &rd, &wr
}

func virtualBus(parent string) bool {
	product := strings.ToLower(ReadAttr(parent + "/product"))
	driver, _ := os.Readlink(parent + "/driver")
	path, _ := os.Readlink(parent)
	return strings.Contains(product, "virtual") || strings.Contains(product, "vhci") || strings.Contains(driver, "vhci_hcd") || strings.Contains(path, "vhci_hcd")
}

func describeUSB(path string, bus int, devPath string) model.USBDevice {
	get := func(field string) string { return ReadAttr(path + "/" + field) }
	d := model.USBDevice{
		Bus:         bus,
		DevPath:     devPath,
		Name:        strings.TrimSpace(get("manufacturer") + " " + get("product")),
		VendorID:    get("idVendor"),
		ProductID:   get("idProduct"),
		DeviceClass: "other",
	}
	d.SpeedMbps, _ = strconv.ParseFloat(get("speed"), 64)
	if ma, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(get("bMaxPower"), "mA"))); err == nil {
		d.MaxPowerMa = &ma
	}
	classes := " " + get("bDeviceClass") + " "
	var drivers string
	interfaces, _ := filepath.Glob(path + "/*:*")
	for _, iface := range interfaces {
		classes += ReadAttr(iface+"/bInterfaceClass") + " "
		link, _ := os.Readlink(iface + "/driver")
		drivers += " " + filepath.Base(link)
	}
	classes = strings.ToLower(classes)
	blocks, _ := filepath.Glob(path + "/*/host*/target*/*/block/*")
	switch {
	case len(blocks) > 0 || strings.Contains(classes, " 08 "):
		d.DeviceClass = "storage"
		if len(blocks) > 0 {
			d.BlockDevice = filepath.Base(blocks[0])
		}
	case strings.Contains(drivers, "option") || strings.Contains(drivers, "qmi_wwan") || strings.Contains(drivers, "cdc_mbim") || strings.Contains(drivers, "sierra"):
		d.DeviceClass = "modem"
	case strings.Contains(drivers, "cdc_acm") || strings.Contains(drivers, "serial") || strings.Contains(drivers, "ftdi") || strings.Contains(drivers, "cp210") || strings.Contains(drivers, "ch341") || strings.Contains(drivers, "pl2303"):
		d.DeviceClass = "serial"
	case strings.Contains(classes, " 02 ") || strings.Contains(classes, " 0a ") || strings.Contains(classes, " e0 ") || strings.Contains(drivers, "r815") || strings.Contains(drivers, "asix"):
		d.DeviceClass = "network"
	case strings.Contains(classes, " 03 "):
		d.DeviceClass = "hid"
	}
	return d
}

// usbPortCounts returns how many USB 2.0 and USB 3.0 ports the chassis has. sysfs
// cannot tell which connector a port belongs to, so site.json states it; the count
// falls back to the upstream 2 + 2 when the site says nothing.
func usbPortCounts(site *config.SiteConfig) (usb2, usb3 int) {
	if site != nil && (site.IOLayout.USB2Ports > 0 || site.IOLayout.USB3Ports > 0) {
		return site.IOLayout.USB2Ports, site.IOLayout.USB3Ports
	}
	return 2, 2
}

// onboardLabel returns the operator's label when this device is soldered to the board.
func onboardLabel(site *config.SiteConfig, d model.USBDevice) string {
	if site == nil {
		return ""
	}
	for _, o := range site.IOLayout.Onboard {
		if o.VendorID == "" || !strings.EqualFold(o.VendorID, d.VendorID) {
			continue
		}
		if o.ProductID != "" && !strings.EqualFold(o.ProductID, d.ProductID) {
			continue
		}
		if o.Label != "" {
			return o.Label
		}
		return "onboard"
	}
	return ""
}

func (c *IOCollector) usb(out *model.HardwareIOTelemetry, now time.Time, next map[string]diskSample, site *config.SiteConfig) {
	base := c.root + "/bus/usb/devices/"
	entries, err := os.ReadDir(base)
	state := "empty"
	if err != nil {
		state = "unknown"
	}
	n2, n3 := usbPortCounts(site)
	out.USB2Slots = make([]model.USBSlot, n2)
	out.USB3Slots = make([]model.USBSlot, n3)
	for i := range out.USB2Slots {
		out.USB2Slots[i] = model.USBSlot{PortLabel: "USB 2.0 #" + strconv.Itoa(i+1), State: state}
	}
	for i := range out.USB3Slots {
		out.USB3Slots[i] = model.USBSlot{PortLabel: "USB 3.0 #" + strconv.Itoa(i+1), State: state}
	}
	devices := make(map[string]model.USBDevice)
	slots := make(map[string]string)
	// Reuse descriptors only while the kernel's device number is unchanged.
	// A storage interface may appear before its SCSI disk is ready.
	type attached struct {
		device model.USBDevice
		path   string
	}
	var all []attached
	for _, entry := range entries {
		name := entry.Name()
		b, p, ok := strings.Cut(name, "-")
		if !ok || strings.Contains(name, ":") || p == "" {
			continue
		}
		bus, err := strconv.Atoi(b)
		if err != nil || bus < 1 {
			continue
		}
		path := base + name
		key := name + ":" + ReadAttr(path+"/devnum")
		d, known := c.devices[key]
		if !known || d.SpeedMbps <= 0 || d.DeviceClass == "other" || d.DeviceClass == "storage" && d.BlockDevice == "" {
			if virtualBus(base + "usb" + b) {
				continue
			}
			d = describeUSB(path, bus, p)
		}
		if d.VendorID == "" && d.ProductID == "" && d.SpeedMbps == 0 {
			continue
		}
		devices[key] = d
		if d.BlockDevice != "" {
			d.ReadMBs, d.WriteMBs = c.diskRates(d.BlockDevice, key+"/"+d.BlockDevice, now, next)
		}
		// A downstream hub shares one physical connector with all its children.
		root, _, _ := strings.Cut(name, ".")
		if label := c.slots[root]; label != "" && (name != root || strings.HasPrefix(label, "USB 3") == (d.SpeedMbps >= 5000)) {
			slots[root] = label
		}
		all = append(all, attached{d, root})
	}
	for _, item := range all {
		d := item.device
		// A device soldered to the board (card reader, Bluetooth) rides the internal
		// bus but occupies no external connector, so it never claims a port slot.
		if label := onboardLabel(site, d); label != "" {
			d.Onboard = true
			d.Label = label
			d.PortLabel = ""
			out.USBDevices = append(out.USBDevices, d)
			continue
		}
		if slots[item.path] == "" && d.SpeedMbps > 0 {
			group := out.USB2Slots
			if d.SpeedMbps >= 5000 {
				group = out.USB3Slots
			}
			for _, slot := range group {
				taken := false
				for _, label := range slots {
					if slot.PortLabel == label {
						taken = true
						break
					}
				}
				if !taken {
					slots[item.path] = slot.PortLabel
					break
				}
			}
		}
		d.PortLabel = slots[item.path]
		for _, group := range [][]model.USBSlot{out.USB2Slots, out.USB3Slots} {
			for i, s := range group {
				if s.PortLabel == d.PortLabel {
					group[i].State = "connected"
				}
			}
		}
		out.USBDevices = append(out.USBDevices, d)
	}
	c.devices, c.slots = devices, slots
}

// Linux bridge FDB records are 16 bytes. Only learned, non-local MACs
// provide evidence of which physical port a client is behind.
func bridgeClients(root string) map[string]string {
	data, err := os.ReadFile(root + "/class/net/br-lan/brforward")
	if err != nil || len(data) < 16 {
		return nil
	}
	ports := map[int]string{}
	for i := 1; i <= 5; i++ {
		name := "eth" + strconv.Itoa(i)
		if n, err := strconv.ParseInt(ReadAttr(root+"/class/net/"+name+"/brport/port_no"), 0, 32); err == nil {
			ports[int(n)] = strings.ToUpper(name)
		}
	}
	result := map[string]string{}
	for ; len(data) >= 16; data = data[16:] {
		port := ports[int(data[6])|int(data[12])<<8]
		if data[7] == 0 && port != "" {
			result[net.HardwareAddr(data[:6]).String()] = port
		}
	}
	return result
}

// ReadHardwareIO samples sysfs hardware I/O telemetry using the current wall clock.
func (c *IOCollector) ReadHardwareIO(site *config.SiteConfig) *model.HardwareIOTelemetry {
	if c.root == "" {
		c.root = "/sys"
	}
	return c.Sample(site, time.Now())
}

// Sample reads hardware I/O state at the provided timestamp.
func (c *IOCollector) Sample(site *config.SiteConfig, now time.Time) *model.HardwareIOTelemetry {
	status := func(conn string) string {
		v := ReadAttr(c.root + "/class/drm/card0-" + conn + "/status")
		if v == "connected" || v == "disconnected" {
			return v
		}
		return "unknown"
	}
	out := &model.HardwareIOTelemetry{
		HDMI:       status("HDMI-A-1"),
		DP:         status("DP-1"),
		Console:    "unknown",
		USBDevices: []model.USBDevice{},
		LANPorts:   bridgeClients(c.root),
	}
	if n, ok := ReadSysfsInt(c.root + "/class/tty/ttyS0/type"); ok && n > 0 {
		out.Console = "ttyS0"
		if s := ReadAttr(c.root + "/class/tty/ttyS0/console"); s == "Y" || s == "N" {
			active := s == "Y"
			out.ConsoleActive = &active
		}
	}
	next := make(map[string]diskSample)
	c.usb(out, now, next, site)
	out.TFCard = c.tfCard(site)
	// These are the gateway's internal disks. Never count USB as SATA if
	// Linux assigns sda to a removable disk after a reboot.
	var total float64
	valid := true
	primary, secondary := TrackedBlockDevices(site)
	names := slices.DeleteFunc([]string{primary, secondary}, func(name string) bool { return name == "" })
	valid = valid && len(names) > 0
	for _, name := range slices.Compact(names) {
		if path, _ := os.Readlink(c.root + "/block/" + name); strings.Contains(path, "/usb") {
			valid = false
			break
		}
		r, w := c.diskRates(name, name, now, next)
		if r == nil {
			valid = false
			continue
		}
		total += *r + *w
	}
	if valid {
		out.DiskActiveMBs = &total
	}
	c.disks = next
	return out
}
