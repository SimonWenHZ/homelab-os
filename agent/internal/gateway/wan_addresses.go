package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"homelab-agent/internal/model"
	"homelab-agent/internal/sysx"
)

const WANJournalName = "wan-addresses"

type WANAssignment struct {
	At        int64  `json:"at"`
	IP        string `json:"ipv4"`
	Prefix    string `json:"ipv6Prefix,omitempty"`
	Session   string `json:"session"`
	Redial    bool   `json:"redial,omitempty"`
	NewIP     bool   `json:"newIPv4,omitempty"`
	NewPrefix bool   `json:"newPrefix,omitempty"`
}

// ParseWANAssignment extracts PPPoE IPv4 and delegated IPv6 prefix from a netifd dump.
// An interface address (including the WAN's own global IPv6 address) is not a delegated prefix.
func ParseWANAssignment(raw []byte, session string) WANAssignment {
	var status struct {
		Interfaces []struct {
			Name      string `json:"interface"`
			Device    string `json:"l3_device"`
			Up        bool   `json:"up"`
			Proto     string `json:"proto"`
			Addresses []struct {
				Address string `json:"address"`
			} `json:"ipv4-address"`
			Prefixes []struct {
				Address   string `json:"address"`
				Mask      int    `json:"mask"`
				Valid     *int64 `json:"valid"`
				Preferred *int64 `json:"preferred"`
			} `json:"ipv6-prefix"`
		} `json:"interface"`
	}
	if json.Unmarshal(raw, &status) != nil || session == "" {
		return WANAssignment{}
	}
	out := WANAssignment{Session: session}
	for _, nic := range status.Interfaces {
		if !nic.Up || nic.Device != "pppoe-wan" {
			continue
		}
		switch nic.Name {
		case "wan":
			if nic.Proto != "pppoe" {
				continue
			}
			for _, item := range nic.Addresses {
				ip, err := netip.ParseAddr(item.Address)
				if err == nil && ip.Is4() && ip.IsGlobalUnicast() {
					out.IP = ip.String()
					break
				}
			}
		case "wan6", "wan_6":
			for _, pd := range nic.Prefixes {
				if pd.Mask < 1 || pd.Mask > 128 || (pd.Valid != nil && *pd.Valid == 0) || (pd.Preferred != nil && *pd.Preferred == 0) {
					continue
				}
				ip, err := netip.ParseAddr(pd.Address)
				if err != nil || !ip.Is6() || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
					continue
				}
				prefix := netip.PrefixFrom(ip, pd.Mask).Masked().String()
				// A stable choice while netifd reports two usable prefixes.
				if out.Prefix == "" || prefix < out.Prefix {
					out.Prefix = prefix
				}
			}
		}
	}
	return out
}

func readWANAssignment(ctx context.Context, boot string) WANAssignment {
	nic, err := net.InterfaceByName("pppoe-wan")
	if err != nil || nic.Flags&net.FlagUp == 0 || boot == "" {
		return WANAssignment{}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := sysx.Command(ctx, "ubus", "call", "network.interface", "dump")
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return WANAssignment{}
	}
	raw, err := io.ReadAll(io.LimitReader(pipe, 256<<10))
	_ = pipe.Close()
	if cmd.Wait() != nil || err != nil {
		return WANAssignment{}
	}
	// A service restart keeps the existing kernel link. A new PPP link gets
	// another index, even if the ISP leases the very same IPv4 address.
	live, err := net.InterfaceByName("pppoe-wan")
	if err != nil || live.Index != nic.Index {
		return WANAssignment{}
	}
	return ParseWANAssignment(raw, fmt.Sprintf("%s/%d", boot, nic.Index))
}

// Only the latest comparison keys survive expiry of the daily events.
// Never retain a plaintext address or a PPP identifier in this checkpoint.
type wanBaseline struct {
	Since   int64  `json:"since"`
	At      int64  `json:"at"`
	Session string `json:"sessionHash"`
	IP      string `json:"ipv4Hash"`
	Prefix  string `json:"prefixHash,omitempty"`
}

func WANKey(value string) string {
	if value == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

const wanStateFile = "current.json"

// WANJournal owns the daily WAN address files and comparison keys.
type WANJournal struct {
	Audit              func(WANTimelineEvent)
	Dir, day           string
	today              []WANAssignment
	last, saved        wanBaseline
	totals             model.WANAddressSummary
	damaged            map[string]bool
	retryAt, retryLoad time.Time
	OnChange           func()
}

func (j *WANJournal) count(e WANAssignment, live bool) {
	if j.totals.Since == 0 || e.At < j.totals.Since {
		j.totals.Since = e.At
	}
	if e.Redial {
		j.totals.Redials++
	}
	if e.NewIP {
		j.totals.IPv4Changes++
	}
	if e.NewPrefix {
		j.totals.PrefixChanges++
	}
	if live || e.At >= j.last.At {
		j.last.At = e.At
		j.last.IP = WANKey(e.IP)
		j.last.Session = WANKey(e.Session)
		// Missing PD is common during dial-up. Compare the next actual
		// delegation without ever publishing the previous lease.
		if e.Prefix != "" {
			j.last.Prefix = WANKey(e.Prefix)
		}
	}
}

func readWANFile(path string, limit int64, target any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("invalid WAN journal size")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func (j *WANJournal) mergeDay(key string) error {
	var events []WANAssignment
	if err := readWANFile(filepath.Join(j.Dir, key+".json"), 2<<20, &events); err != nil {
		return err
	}
	if len(events) == 0 {
		return errors.New("empty WAN journal")
	}
	// Validate before counting so a retry cannot double-count a valid prefix.
	for _, ev := range events {
		if ev.IP == "" || ev.Session == "" || time.Unix(ev.At, 0).In(cstZone).Format(time.DateOnly) != key {
			return errors.New("invalid WAN observation")
		}
	}
	for _, ev := range events {
		j.count(ev, false)
	}
	if key == j.day {
		j.today = events
	}
	return nil
}

func (j *WANJournal) load(now time.Time) error {
	today := now.In(cstZone)
	day := today.Format(time.DateOnly)
	if j.day == day {
		if len(j.damaged) == 0 || now.Before(j.retryAt) {
			return nil
		}
		// Keep the good days. Retry only the failed files, at most four
		// times an hour, even while telemetry is being viewed.
		for key := range j.damaged {
			if j.mergeDay(key) == nil {
				delete(j.damaged, key)
			}
		}
		j.retryAt = now.Add(15 * time.Minute)
		return nil
	}
	if now.Before(j.retryLoad) {
		return errors.New("WAN journal load deferred")
	}
	j.retryLoad = now.Add(15 * time.Minute)
	files, err := os.ReadDir(j.Dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	next := WANJournal{Audit: j.Audit, OnChange: j.OnChange, Dir: j.Dir, day: day, damaged: make(map[string]bool)}
	// This file is only a checkpoint. Use the authoritative daily files if
	// a crash left a missing, invalid or outdated checkpoint.
	var state wanBaseline
	if err := readWANFile(filepath.Join(j.Dir, wanStateFile), 1024, &state); err == nil &&
		state.Since > 0 && state.Since <= state.At && state.At <= now.Unix() &&
		len(state.IP) == 64 && len(state.Session) == 64 && (state.Prefix == "" || len(state.Prefix) == 64) {
		next.last, next.saved = state, state
		next.totals.Since = state.Since
	}
	first := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, cstZone).AddDate(0, 0, -89)
	cutoff := first.Format(time.DateOnly)
	for _, f := range files {
		key := strings.TrimSuffix(f.Name(), ".json")
		if f.Name() != key+".json" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, key); err != nil || key > day {
			continue
		}
		if key < cutoff {
			if !f.Type().IsRegular() {
				continue
			}
			if err := os.Remove(filepath.Join(j.Dir, f.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		if next.mergeDay(key) != nil {
			next.damaged[key] = true
		}
	}
	if next.totals.Since > 0 {
		next.totals.Since = max(next.totals.Since, first.Unix())
	}
	if len(next.damaged) > 0 {
		next.retryAt = now.Add(15 * time.Minute)
	}
	*j = next
	return nil
}

func (j *WANJournal) saveBaseline() error {
	if j.last == j.saved || j.last.Session == "" {
		return nil
	}
	// Daily file commits first. If the process exits between the two renames,
	// mergeDay recovers the newest assignment on the next launch.
	j.last.Since = j.totals.Since
	raw, err := json.Marshal(j.last)
	if err != nil {
		return err
	}
	if err = sysx.Replace(filepath.Join(j.Dir, wanStateFile), raw, 0600, false); err != nil {
		return err
	}
	j.saved = j.last
	return nil
}

func (j *WANJournal) Observe(now time.Time, e WANAssignment) (*model.WANAddressSummary, error) {
	if err := j.load(now); err != nil {
		return nil, err
	}
	if j.damaged[j.day] {
		return nil, errors.New("current WAN journal unreadable")
	}
	if e.IP == "" || e.Session == "" {
		return nil, nil
	}
	e.At = now.Unix()
	prev := j.last
	if prev.Session != "" {
		e.Redial = WANKey(e.Session) != prev.Session
		e.NewIP = WANKey(e.IP) != prev.IP
		e.NewPrefix = e.Prefix != "" && prev.Prefix != "" && WANKey(e.Prefix) != prev.Prefix
	}
	// A delayed first delegation completes the baseline, it is not a change.
	learnedPrefix := e.Prefix != "" && prev.Prefix == ""
	if prev.Session == "" || e.Redial || e.NewIP || e.NewPrefix || learnedPrefix {
		events := append(j.today, e)
		complete := learnedPrefix && !e.Redial && !e.NewIP && len(j.today) != 0
		if complete {
			events = append([]WANAssignment(nil), j.today...)
			events[len(events)-1].Prefix = e.Prefix
		}
		raw, err := json.Marshal(events)
		if err != nil {
			return nil, err
		}
		if err := sysx.Replace(filepath.Join(j.Dir, j.day+".json"), raw, 0600, false); err != nil {
			return nil, err
		}
		j.today = events
		if complete {
			j.last.Prefix = WANKey(e.Prefix)
		} else {
			j.count(e, true)
			if j.Audit != nil {
				for _, ev := range assignmentEvents(e) {
					j.Audit(ev)
				}
			}
			if (e.NewIP || e.NewPrefix) && j.OnChange != nil {
				j.OnChange()
			}
		}
	}
	if err := j.saveBaseline(); err != nil {
		return nil, err
	}
	if len(j.damaged) > 0 {
		return nil, errors.New("WAN history incomplete")
	}
	summary := j.totals
	summary.IP, summary.Prefix, summary.Observed = e.IP, e.Prefix, now
	return &summary, nil
}

// WatchWANDeps supplies runtime hooks for WatchWANAddresses.
type WatchWANDeps struct {
	Dir             string
	BootID          string
	VolumeReady     func() bool
	Audit           func(WANTimelineEvent)
	OnAddressChange func()
	Health          *HealthHistory
	StoreSummary    func(*model.WANAddressSummary)
}

func WatchWANAddresses(ctx context.Context, deps WatchWANDeps) {
	if deps.BootID == "" {
		return
	}
	j := WANJournal{Dir: deps.Dir, Audit: deps.Audit, OnChange: deps.OnAddressChange}
	var failed bool
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		state := readWANAssignment(ctx, deps.BootID)
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		if now.Year() >= 2025 {
			var summary *model.WANAddressSummary
			var err error
			switch {
			case deps.Dir == "":
				// The data directory sits on a volume the site marks as spinning (or is
				// unset), so DataFile() deliberately disables journaling there. The live
				// reading is still published so the overview can show the carrier prefix;
				// only the counters (uptime, redials, prefix changes) stay empty.
				summary = liveWANSummary(state, now)
			case deps.VolumeReady != nil && !deps.VolumeReady():
				err = errors.New("WAN journal volume offline")
			default:
				summary, err = j.Observe(now, state)
			}
			if err != nil {
				if !failed {
					log.Print("WAN address journal unavailable, retrying")
				}
				summary = liveWANSummary(state, now)
			}
			failed = err != nil
			if deps.Health != nil {
				deps.Health.NoteAssignment(now.Unix(), !failed && state.Session != "" && state.IP != "")
			}
			if deps.StoreSummary != nil {
				deps.StoreSummary(summary)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// liveWANSummary is the journal-free view of a WAN assignment: enough for the
// overview panel to show the address and carrier prefix, with no history.
func liveWANSummary(state WANAssignment, now time.Time) *model.WANAddressSummary {
	if state.IP == "" && state.Prefix == "" {
		return nil
	}
	return &model.WANAddressSummary{IP: state.IP, Prefix: state.Prefix, Observed: now}
}
