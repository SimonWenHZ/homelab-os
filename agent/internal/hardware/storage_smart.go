package hardware

import (
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"homelab-agent/internal/config"
	"homelab-agent/internal/httpx"
)

// SmartAttr is a single ATA or NVMe S.M.A.R.T. attribute row.
type SmartAttr struct {
	ID     int    `json:"id,omitempty"`
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"` // normalized, ATA only
	Worst  string `json:"worst,omitempty"`
	Thresh string `json:"thresh,omitempty"`
	Raw    string `json:"raw"`
	Failed bool   `json:"failed,omitempty"`
}

// SmartReport is the JSON response served for a drive's S.M.A.R.T. query.
type SmartReport struct {
	Disk      string      `json:"disk"`
	State     string      `json:"state"` // active | standby | unknown
	Attrs     []SmartAttr `json:"attrs"`
	HealthPct *int        `json:"healthPct,omitempty"`
	ReadAt    int64       `json:"readAt,omitempty"`
}

// SmartCache stores the most recent S.M.A.R.T. reading per disk.
type SmartCache struct {
	mu   sync.Mutex
	last map[string]SmartReport
}

// smartNode turns a tracked block device into the node smartctl should receive: an NVMe
// namespace is read through its controller ("nvme0n1" -> "nvme0"), anything else as-is.
func smartNode(dev string) string {
	if ctrl := nvmeControllerName(dev); ctrl != "" {
		return ctrl
	}
	return dev
}

// SmartDevices maps each configured block device to its /dev node.
// Keys are the real kernel names ("sda", "nvme0") so the console can offer exactly the disks
// this machine has. The legacy "nvme"/"sata" keys stay as aliases for old links.
func SmartDevices(site *config.SiteConfig) map[string]string {
	out := map[string]string{}
	primary, secondary := TrackedBlockDevices(site)
	for _, dev := range []string{primary, secondary} {
		if dev == "" {
			continue
		}
		node := smartNode(dev)
		out[dev] = "/dev/" + node
		out[node] = "/dev/" + node
	}
	if primary != "" {
		out["nvme"] = "/dev/" + smartNode(primary)
	}
	if secondary != "" {
		out["sata"] = "/dev/" + smartNode(secondary)
	}
	return out
}

// SmartSpinKey returns the block device that spins down and must not be woken for a read.
func SmartSpinKey(site *config.SiteConfig) string {
	_, secondary := TrackedBlockDevices(site)
	if secondary == "" {
		return ""
	}
	return smartNode(secondary)
}

// ParseSmartAttrs parses ATA table lines or NVMe health lines from smartctl output.
func ParseSmartAttrs(out string) []SmartAttr {
	attrs := []SmartAttr{}
	table, health := false, false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "ID#"):
			table = true
			continue
		case strings.HasPrefix(line, "SMART/Health Information"):
			health = true
			continue
		case line == "":
			table = false
			continue
		}
		if len(attrs) >= 96 {
			break
		}
		if table {
			f := strings.Fields(line)
			id, err := strconv.Atoi(f[0])
			if err != nil || len(f) < 10 {
				continue
			}
			attrs = append(attrs, SmartAttr{
				ID:     id,
				Name:   smartAttrName(id, strings.ReplaceAll(f[1], "_", " ")),
				Value:  f[3],
				Worst:  f[4],
				Thresh: f[5],
				Raw:    ClipText(strings.Join(f[9:], " "), 64),
				Failed: f[8] != "-",
			})
		} else if health {
			if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(v) != "" {
				attrs = append(attrs, SmartAttr{Name: ClipText(k, 48), Raw: ClipText(v, 64)})
			}
		}
	}
	return attrs
}

// smartAttrName replaces smartctl's "Unknown Attribute" placeholder with the ID so the
// row is still readable when the vendor uses a private attribute.
func smartAttrName(id int, name string) string {
	lower := strings.ToLower(name)
	if !strings.HasPrefix(lower, "unknown") {
		return name
	}
	kind := "厂商专有属性"
	if strings.Contains(lower, "ssd") {
		kind = "厂商专有 SSD 属性"
	}
	return kind + " (ID " + strconv.Itoa(id) + ")"
}

// SmartHealthPct reads the vendor health/remaining-life attribute as a percentage.
// ID 231 (SSD life left) and 233 (media wearout, inverted) are the common encodings.
func SmartHealthPct(attrs []SmartAttr) *int {
	for _, a := range attrs {
		if a.ID != 231 && a.ID != 233 {
			continue
		}
		fields := strings.Fields(a.Raw)
		if len(fields) == 0 {
			continue
		}
		n, err := strconv.Atoi(fields[0])
		if err != nil || n < 0 || n > 100 {
			continue
		}
		if a.ID == 233 {
			n = 100 - n
		}
		return &n
	}
	return nil
}

// ParseDrivePower interprets hdparm -C output into active, standby, or unknown.
func ParseDrivePower(out string) string {
	low := strings.ToLower(out)
	switch {
	case strings.Contains(low, "active/idle"):
		return "active"
	case strings.Contains(low, "standby"), strings.Contains(low, "sleeping"):
		return "standby"
	}
	return "unknown"
}

// SmartDeps supplies runtime dependencies for HandleSmart.
type SmartDeps struct {
	Cache   *SmartCache
	Devices map[string]string // see SmartDevices
	// SpinKey is the block device that must not be woken just to read attributes.
	SpinKey         string
	ProbeSlot       chan struct{}
	Run             ToolExecFunc
	ObserveSATAHeat func(temp float64)
}

// HandleSmart serves on-demand S.M.A.R.T. attributes without waking a sleeping SATA disk.
// Full attributes for a spinning disk are read only while it is already spinning.
func HandleSmart(w http.ResponseWriter, r *http.Request, deps SmartDeps) {
	if r.Method != http.MethodGet {
		httpx.WriteAPIError(w, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, "method not allowed")
		return
	}
	disk := r.URL.Query().Get("disk")
	dev, ok := deps.Devices[disk]
	if !ok {
		httpx.WriteAPIError(w, http.StatusBadRequest, httpx.CodeBadRequest, "invalid disk")
		return
	}
	// The console may ask by alias ("sata") or by real name ("sda"); the cache and the
	// sleep guard must both see the kernel name, or an alias would bypass the guard.
	key := path.Base(dev)
	deps.Cache.mu.Lock()
	cached, hit := deps.Cache.last[key]
	deps.Cache.mu.Unlock()
	spin := deps.SpinKey != "" && key == deps.SpinKey
	fresh := hit && time.Since(time.UnixMilli(cached.ReadAt)) < 5*time.Minute
	if fresh && !spin {
		httpx.WriteJSON(w, cached)
		return
	}
	if !TrySlot(deps.ProbeSlot) {
		WriteBusy(w, "已有检测在进行")
		return
	}
	defer func() { <-deps.ProbeSlot }()
	rep := SmartReport{Disk: key, State: "active", Attrs: []SmartAttr{}}
	if spin {
		out, err := deps.Run(r.Context(), ToolCmd{Class: "probe", Name: "hdparm", Args: []string{"-C", dev}, Timeout: 3 * time.Second, MaxOut: 4096})
		rep.State = "unknown"
		if err == nil {
			rep.State = ParseDrivePower(string(out))
		}
		if rep.State != "active" {
			if hit {
				cached.State = rep.State
				httpx.WriteJSON(w, cached) // the last reading taken while it was spinning
				return
			}
			httpx.WriteJSON(w, rep)
			return
		}
		if fresh {
			cached.State = rep.State
			httpx.WriteJSON(w, cached)
			return
		}
	}
	args := []string{"-A", dev}
	if spin {
		args = []string{"-n", "standby", "-A", dev}
	}
	out, err := deps.Run(r.Context(), ToolCmd{Class: "probe", Name: "smartctl", Args: args, Timeout: 10 * time.Second, MaxOut: 64 << 10})
	if r.Context().Err() != nil {
		return
	}
	// smartctl's exit status is a bit mask: the table can be valid on a non-zero exit.
	rep.Attrs = ParseSmartAttrs(string(out))
	if len(rep.Attrs) == 0 {
		if errors.Is(err, ErrToolBusy) {
			WriteBusy(w, "已有检测在进行")
			return
		}
		httpx.WriteAPIError(w, http.StatusBadGateway, httpx.CodeBadGateway, "未读到 S.M.A.R.T. 属性")
		return
	}
	if spin && deps.ObserveSATAHeat != nil {
		// Use only an already requested reading from an awake disk.
		for _, attr := range rep.Attrs {
			if attr.ID == 194 {
				fields := strings.Fields(attr.Raw)
				if len(fields) > 0 {
					if temp, e := strconv.ParseFloat(fields[0], 64); e == nil {
						deps.ObserveSATAHeat(temp)
					}
				}
				break
			}
		}
	}
	rep.HealthPct = SmartHealthPct(rep.Attrs)
	rep.ReadAt = time.Now().UnixMilli()
	deps.Cache.mu.Lock()
	if deps.Cache.last == nil {
		deps.Cache.last = map[string]SmartReport{}
	}
	deps.Cache.last[key] = rep
	deps.Cache.mu.Unlock()
	httpx.WriteJSON(w, rep)
}
