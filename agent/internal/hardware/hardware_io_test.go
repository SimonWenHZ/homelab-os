package hardware

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/model"
)

var ioTestSite = &config.SiteConfig{StorageMounts: config.StorageMountsConfig{
	PrimaryBlock: "/dev/nvme0n1p4", SecondaryBlock: "/dev/sda2",
}}

func TestHardwareIO(t *testing.T) {
	root := t.TempDir()
	write := func(path, value string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	usb := func(path, value string) { write("bus/usb/devices/"+path, value) }
	usb("usb5/product", "USB/IP Virtual Host Controller")
	usb("5-1/speed", "480")
	usb("usb3/product", "xHCI Host Controller")
	usb("usb4/product", "xHCI Host Controller")
	usb("3-2/speed", "480")
	usb("3-2/product", "Keyboard")
	usb("3-2/3-2:1.0/bInterfaceClass", "03")
	usb("3-2:1.0/speed", "480")
	for k, v := range map[string]string{
		"speed": "5000", "manufacturer": "ACME", "product": "SSD",
		"idVendor": "1234", "idProduct": "ab12", "bMaxPower": "896mA",
		"devnum": "5", "4-1:1.0/host2/target2:0:0/2:0:0:0/block/sdb/dev": "8:16",
	} {
		usb("4-1/"+k, v)
	}
	write("class/drm/card0-HDMI-A-1/status", "connected")
	write("class/drm/card0-DP-1/status", "disconnected")
	write("class/tty/ttyS0/type", "4")
	write("class/tty/ttyS0/console", "N")
	write("class/net/eth3/brport/port_no", "0x7")
	write("class/net/br-lan/brforward", string([]byte{0x02, 0x00, 2, 3, 4, 5, 7, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
	stats := func(s string) {
		for _, id := range []string{"sdb", "nvme0n1", "sda"} {
			write("block/"+id+"/stat", s)
		}
	}
	stats("1 0 10 0 1 0 20 0")
	var c IOCollector
	c.root = root
	now := time.Now()
	h := c.Sample(ioTestSite, now)
	if h.HDMI != "connected" || h.DP != "disconnected" || h.Console != "ttyS0" || h.ConsoleActive == nil || *h.ConsoleActive || h.LANPorts["02:00:02:03:04:05"] != "ETH3" {
		t.Fatal(h)
	}
	for _, slots := range [][]model.USBSlot{h.USB2Slots, h.USB3Slots} {
		if slots[0].State != "connected" || slots[1].State != "empty" {
			t.Fatal(slots)
		}
	}
	if len(h.USBDevices) != 2 || h.USBDevices[0].DeviceClass != "hid" || h.DiskActiveMBs != nil {
		t.Fatal(h)
	}
	d := h.USBDevices[1]
	if d.BlockDevice != "sdb" || d.DeviceClass != "storage" || d.Name != "ACME SSD" || d.Bus != 4 || d.DevPath != "1" || d.SpeedMbps != 5000 || d.PortLabel != "USB 3.0 #1" || d.MaxPowerMa == nil || *d.MaxPowerMa != 896 || d.ReadMBs != nil {
		t.Fatal(d)
	}
	stats("1 0 2010 0 1 0 4020 0")
	h = c.Sample(ioTestSite, now.Add(2*time.Second))
	d = h.USBDevices[1]
	if d.ReadMBs == nil || *d.ReadMBs != 0.512 || *d.WriteMBs != 1.024 || *h.DiskActiveMBs != 3.072 {
		t.Fatal(h)
	}
	stats("1 0 1 0 1 0 1 0")
	h = c.Sample(ioTestSite, now.Add(4*time.Second))
	if h.DiskActiveMBs != nil || h.USBDevices[1].ReadMBs != nil {
		t.Fatal("counter reset")
	}
	if err := os.RemoveAll(filepath.Join(root, "bus/usb/devices/4-1")); err != nil {
		t.Fatal(err)
	}
	h = c.Sample(ioTestSite, now.Add(12*time.Second))
	if h.DiskActiveMBs != nil || h.USB3Slots[0].State != "empty" || len(h.USBDevices) != 1 {
		t.Fatal(h)
	}
}

func BenchmarkHardwareIO(b *testing.B) {
	var c IOCollector
	for b.Loop() {
		c.ReadHardwareIO(ioTestSite)
	}
}

func BenchmarkActiveHardware(b *testing.B) {
	var c IOCollector
	fc := NewFanController("", FanGuardianHooks{})
	for b.Loop() {
		c.ReadHardwareIO(ioTestSite)
		fc.Read()
	}
}

// A machine that states its own port count and marks its card reader as onboard:
// the reader must not claim a port, and only the stated ports may appear.
func TestHardwareIOUSBPortLayout(t *testing.T) {
	root := t.TempDir()
	write := func(path, value string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	usb := func(path, value string) { write("bus/usb/devices/"+path, value) }
	usb("usb1/product", "xHCI Host Controller")
	usb("usb2/product", "xHCI Host Controller")
	usb("1-6/speed", "480")
	usb("1-6/idVendor", "0bda")
	usb("1-6/idProduct", "0129")
	usb("1-6/manufacturer", "Generic")
	usb("1-6/product", "USB2.0-CRW")
	usb("1-6/devnum", "2")
	usb("1-6/1-6:1.0/bInterfaceClass", "08")
	usb("1-6:1.0/host1/target1:0:0/1:0:0:0/block/sdc/dev", "8:32")
	write("class/drm/card0-HDMI-A-1/status", "disconnected")
	write("class/drm/card0-DP-1/status", "disconnected")

	site := &config.SiteConfig{IOLayout: config.IOLayout{
		USB3Ports: 4,
		Onboard:   []config.OnboardUSB{{VendorID: "0bda", ProductID: "0129", Label: "板载 TF 卡槽"}},
	}}
	var c IOCollector
	c.root = root
	h := c.Sample(site, time.Now())
	if len(h.USB2Slots) != 0 || len(h.USB3Slots) != 4 {
		t.Fatalf("ports: 2.0=%d 3.0=%d", len(h.USB2Slots), len(h.USB3Slots))
	}
	for _, s := range h.USB3Slots {
		if s.State != "empty" {
			t.Fatalf("slot %s = %s", s.PortLabel, s.State)
		}
	}
	if len(h.USBDevices) != 1 || !h.USBDevices[0].Onboard || h.USBDevices[0].Label != "板载 TF 卡槽" || h.USBDevices[0].PortLabel != "" {
		t.Fatalf("devices: %+v", h.USBDevices)
	}
}
