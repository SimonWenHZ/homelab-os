package hardware

import (
	"os"
	"path/filepath"
	"testing"

	"homelab-agent/internal/config"
)

// The card reader stays on the USB bus with an empty slot, so the panel must tell
// "no media" apart from "card inserted"; a USB stick plugged into a front port is
// not the card reader and must not flip the TF chip.
func TestTFCard(t *testing.T) {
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
	link := func(path, target string) {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	// block fakes /sys/block/<name> pointing at a USB-backed disk node.
	block := func(name, vid, pid, size, removable string) {
		t.Helper()
		base := "devices/usb2/2-" + name
		dev := base + "/2-" + name + ":1.0/host0/target0:0:0/0:0:0:0/block/" + name
		write(base+"/idVendor", vid)
		write(base+"/idProduct", pid)
		write(dev+"/size", size)
		write(dev+"/removable", removable)
		link("block/"+name, "../"+dev)
	}
	site := &config.SiteConfig{IOLayout: config.IOLayout{Onboard: []config.OnboardUSB{
		{VendorID: "0bda", ProductID: "0129", Label: "TF 卡槽"},
	}}}
	c := &IOCollector{root: root}

	// Empty slot: the reader is present, the media is not.
	block("a", "0bda\n", "0129\n", "0\n", "1")
	if got := c.tfCard(site); got.Inserted || got.Block != "" {
		t.Fatalf("empty reader reported a card: %+v", got)
	}

	// Card inserted: a 32 GB card in the same slot.
	write("devices/usb2/2-a/2-a:1.0/host0/target0:0:0/0:0:0:0/block/a/size", "62521344\n")
	got := c.tfCard(site)
	if !got.Inserted || got.Block != "a" || got.SizeGB != 32 {
		t.Fatalf("inserted card not reported: %+v", got)
	}

	// A USB stick on a front port is removable but not the reader.
	block("b", "0781\n", "5581\n", "15000000\n", "1")
	if got := c.tfCard(site); got.Block != "a" {
		t.Fatalf("USB stick taken for the card reader: %+v", got)
	}

	// The internal disk is never the card reader.
	block("c", "1e0f\n", "0001\n", "500000000\n", "0")
	if got := c.tfCard(site); !got.Inserted || got.Block != "a" {
		t.Fatalf("non-removable disk taken for the card reader: %+v", got)
	}
}
