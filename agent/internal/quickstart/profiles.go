// Package quickstart reads the device names a user maintains in the
// luci-app-quickstart device profile file, so the console can show the same
// Chinese names the router UI shows. The file is owned by another application:
// this package only ever reads it, never writes it.
package quickstart

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// DefaultProfilesPath is where luci-app-quickstart stores device profiles on
// iStoreOS when site.json does not override it.
const DefaultProfilesPath = "/etc/quickstart/device-profiles.json"

// recheckInterval throttles re-stat of the profile file; every client row asks
// for a name on every telemetry tick.
const recheckInterval = 15 * time.Second

// Source caches MAC to display-name mappings from the quickstart profile file and
// reloads them when the file changes.
type Source struct {
	path string

	mu          sync.Mutex
	names       map[string]string
	fingerprint string
	checked     time.Time
	loaded      bool
}

// New returns a source reading path. An empty path disables lookups.
func New(path string) *Source {
	return &Source{path: strings.TrimSpace(path)}
}

// Alias returns the quickstart display name for mac, or "" when the file has none.
func (s *Source) Alias(mac string) string {
	if s == nil || s.path == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refreshLocked()
	return s.names[normalizeMAC(mac)]
}

func (s *Source) refreshLocked() {
	if s.loaded && time.Since(s.checked) < recheckInterval {
		return
	}
	s.checked = time.Now()
	st, err := os.Stat(s.path)
	if err != nil {
		// Missing file: no names to overlay. Dropping the cache keeps a deleted
		// profile file from lingering in the console.
		s.names = nil
		s.loaded = false
		s.fingerprint = ""
		return
	}
	fingerprint := fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
	if s.loaded && fingerprint == s.fingerprint {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	names, err := Parse(data)
	if err != nil {
		// A half-written file is transient; keep the names already loaded.
		return
	}
	s.names = names
	s.fingerprint = fingerprint
	s.loaded = true
}

// Parse decodes the profile document into MAC to alias pairs, skipping records
// without an alias and aliases that are just the MAC repeated. Records that do
// not decode on their own are skipped so one bad entry cannot hide the rest.
func Parse(data []byte) (map[string]string, error) {
	var doc struct {
		Records map[string]json.RawMessage `json:"records"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("quickstart profiles: %w", err)
	}
	names := make(map[string]string, len(doc.Records))
	for key, raw := range doc.Records {
		var rec struct {
			Alias string `json:"alias"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		alias := strings.TrimSpace(rec.Alias)
		if alias == "" {
			continue
		}
		mac := normalizeProfileKey(key)
		if mac == "" || strings.EqualFold(alias, mac) {
			continue
		}
		names[mac] = alias
	}
	return names, nil
}

// normalizeProfileKey accepts "mac:aa:bb:cc:dd:ee:ff" as written by quickstart,
// plus the bare MAC forms other tools use.
func normalizeProfileKey(key string) string {
	k := strings.TrimSpace(key)
	if len(k) > 4 && strings.EqualFold(k[:4], "mac:") {
		k = k[4:]
	}
	return normalizeMAC(k)
}

func normalizeMAC(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(raw, "-", ":")))
	if len(s) != 17 {
		return ""
	}
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 || hw[0]&0x01 != 0 {
		return ""
	}
	return s
}
