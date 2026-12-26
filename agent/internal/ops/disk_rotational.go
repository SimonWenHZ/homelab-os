package ops

import (
	"os"
	"path/filepath"
	"strings"
)

// Sysfs and mount table locations are variables so tests can point them at a
// fixture tree instead of the host's real block devices.
var (
	procMountsPath = "/proc/mounts"
	sysBlockPath   = "/sys/class/block"
)

// RotationalBehind reports whether the block device backing path is a spinning
// disk. known is false when the backing device cannot be resolved — tmpfs,
// overlay, a bind mount, a network filesystem or a device node that sysfs does
// not expose — in which case the caller keeps its own heuristic.
//
// The queue/rotational attribute is what the kernel itself reports: 0 for
// SSD/NVMe/virtio, 1 for a real HDD. Deciding by directory label instead marks
// a SATA SSD as spinning and silently disables every feature that refuses to
// write to a platter.
func RotationalBehind(path string) (rotational, known bool) {
	dev := backingDevice(path, procMountsPath)
	if dev == "" {
		return false, false
	}
	return deviceRotational(dev)
}

// backingDevice returns the /dev node of the longest mount point containing
// path, or "" when path is not on a real block device.
func backingDevice(path, mountsPath string) string {
	b, err := os.ReadFile(mountsPath)
	if err != nil {
		return ""
	}
	best, bestDev := "", ""
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !strings.HasPrefix(f[0], "/dev/") {
			continue
		}
		mp := unescapeMountField(f[1])
		if mp == "" {
			continue
		}
		if path == mp || strings.HasPrefix(path, strings.TrimSuffix(mp, "/")+"/") {
			// Longest match wins; "/mnt/sata2-4" beats "/".
			if len(mp) >= len(best) {
				best, bestDev = mp, f[0]
			}
		}
	}
	return bestDev
}

// unescapeMountField decodes the octal escapes the kernel writes in
// /proc/mounts for space, tab, newline and backslash.
func unescapeMountField(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

// deviceRotational reads queue/rotational for a device node. Partitions and
// device-mapper nodes carry no queue of their own, so the sysfs path is walked
// up until a queue directory is found.
func deviceRotational(dev string) (bool, bool) {
	names := []string{filepath.Base(dev)}
	if resolved, err := filepath.EvalSymlinks(dev); err == nil {
		if n := filepath.Base(resolved); n != names[0] {
			names = append(names, n)
		}
	}
	for _, name := range names {
		dir, err := filepath.EvalSymlinks(filepath.Join(sysBlockPath, name))
		if err != nil {
			continue
		}
		for cur := dir; cur != "" && cur != "."; {
			if b, err := os.ReadFile(filepath.Join(cur, "queue", "rotational")); err == nil {
				switch strings.TrimSpace(string(b)) {
				case "1":
					return true, true
				case "0":
					return false, true
				}
			}
			parent := filepath.Dir(cur)
			if parent == cur || parent == "/" {
				break
			}
			cur = parent
		}
	}
	return false, false
}
