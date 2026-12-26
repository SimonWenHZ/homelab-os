package ops

import (
	"os"
	"path/filepath"
	"testing"
)

// rotFixture builds a fake /proc/mounts plus /sys/class/block tree so the
// rotational decision can be tested without touching real disks.
type rotFixture struct {
	root   string
	mounts string
}

func newRotFixture(t *testing.T) *rotFixture {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"sys/class/block", "sys/devices/block", "proc", "dev/mapper"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldMounts, oldSys := procMountsPath, sysBlockPath
	procMountsPath = filepath.Join(root, "proc", "mounts")
	sysBlockPath = filepath.Join(root, "sys", "class", "block")
	t.Cleanup(func() { procMountsPath, sysBlockPath = oldMounts, oldSys })
	return &rotFixture{root: root, mounts: procMountsPath}
}

// disk registers a block device with the given rotational flag. When part is
// non-empty a partition entry (e.g. sda4) is created under it.
func (f *rotFixture) disk(t *testing.T, name, part, rotational string) {
	t.Helper()
	devDir := filepath.Join(f.root, "sys", "devices", "block", name)
	if err := os.MkdirAll(filepath.Join(devDir, "queue"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(devDir, "queue", "rotational"), []byte(rotational+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if part != "" {
		if err := os.MkdirAll(filepath.Join(devDir, part), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(sysBlockPath, name)
	_ = os.Remove(link)
	if err := os.Symlink(filepath.Join("..", "..", "devices", "block", name), link); err != nil {
		t.Fatal(err)
	}
	if part != "" {
		plink := filepath.Join(sysBlockPath, part)
		_ = os.Remove(plink)
		if err := os.Symlink(filepath.Join("..", "..", "devices", "block", name, part), plink); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *rotFixture) setMounts(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(f.mounts, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRotationalBehindSSDPartitionIsNotSpinning(t *testing.T) {
	f := newRotFixture(t)
	f.disk(t, "sda", "sda4", "0")
	f.setMounts(t, "/dev/sda4 /mnt/sata2-4 ext4 rw,relatime 0 0\n")
	rot, known := RotationalBehind("/mnt/sata2-4/Software/HomeLab-OS")
	if !known || rot {
		t.Fatalf("SSD partition: rotational=%v known=%v, want false/true", rot, known)
	}
}

func TestRotationalBehindHDDPartitionIsSpinning(t *testing.T) {
	f := newRotFixture(t)
	f.disk(t, "sdb", "sdb1", "1")
	f.setMounts(t, "/dev/sdb1 /mnt/hdd ext4 rw 0 0\n")
	rot, known := RotationalBehind("/mnt/hdd/config-snapshots")
	if !known || !rot {
		t.Fatalf("HDD partition: rotational=%v known=%v, want true/true", rot, known)
	}
}

func TestRotationalBehindLongestMountWins(t *testing.T) {
	f := newRotFixture(t)
	f.disk(t, "sda", "sda4", "0")
	f.disk(t, "sdb", "sdb1", "1")
	// Root is an overlay (no block device); the data volume is the SSD.
	f.setMounts(t, `overlay / overlay rw 0 0
/dev/sdb1 / ext4 rw 0 0
/dev/sda4 /mnt/sata2-4 ext4 rw 0 0
`)
	rot, known := RotationalBehind("/mnt/sata2-4/Software/HomeLab-OS")
	if !known || rot {
		t.Fatalf("nested mount: rotational=%v known=%v, want false/true", rot, known)
	}
	// A path only on the root mount still resolves through the HDD.
	if rot, known := RotationalBehind("/etc/config/dhcp"); !known || !rot {
		t.Fatalf("root mount: rotational=%v known=%v, want true/true", rot, known)
	}
}

func TestRotationalBehindUnknownDevice(t *testing.T) {
	f := newRotFixture(t)
	f.setMounts(t, "tmpfs /tmp tmpfs rw 0 0\ndevtmpfs /dev devtmpfs rw 0 0\n")
	if rot, known := RotationalBehind("/tmp"); known || rot {
		t.Fatalf("tmpfs: rotational=%v known=%v, want false/false", rot, known)
	}
}

func TestRotationalBehindDeviceMapper(t *testing.T) {
	f := newRotFixture(t)
	// Device-mapper nodes expose their own queue, and /proc/mounts already
	// carries the resolved /dev/dm-N name on this firmware.
	f.disk(t, "dm-0", "", "1")
	f.setMounts(t, "/dev/dm-0 /srv ext4 rw 0 0\n")
	rot, known := RotationalBehind("/srv/data")
	if !known || !rot {
		t.Fatalf("dm device: rotational=%v known=%v, want true/true", rot, known)
	}
}

func TestRotationalBehindEscapedMountPoint(t *testing.T) {
	f := newRotFixture(t)
	f.disk(t, "sdc", "sdc1", "0")
	f.setMounts(t, `/dev/sdc1 /mnt/my\040disk ext4 rw 0 0
`)
	rot, known := RotationalBehind("/mnt/my disk/sub")
	if !known || rot {
		t.Fatalf("escaped mount point: rotational=%v known=%v, want false/true", rot, known)
	}
}

func TestBackingDeviceEmptyWhenNoMatch(t *testing.T) {
	f := newRotFixture(t)
	f.setMounts(t, "/dev/sda4 /mnt/sata2-4 ext4 rw 0 0\n")
	if dev := backingDevice("/var/lib/other", f.mounts); dev != "" {
		t.Fatalf("want no device, got %q", dev)
	}
}
