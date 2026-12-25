package gateway

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homelab-agent/internal/drive"
	"homelab-agent/internal/model"
)

func TestWANPrefixAndFreshness(t *testing.T) {
	raw := `{"interface":[
 {"interface":"wan","l3_device":"pppoe-wan","proto":"pppoe","up":true,"ipv4-address":[{"address":"203.0.113.1"}]},
 {"interface":"wan6","l3_device":"pppoe-wan","up":true,
  "ipv6-address":[{"address":"2001:db8:2::1","mask":64}],
  "ipv6-prefix":[{"address":"2001:db8::","mask":60,"preferred":0},{"address":"fd20:1::","mask":64},{"address":"2001:db8:1:2f::","mask":60}]}
 ]}`
	e := ParseWANAssignment([]byte(raw), "boot/20")
	if e.IP != "203.0.113.1" || e.Prefix != "2001:db8:1:20::/60" {
		t.Fatal(e)
	}
	invalid := strings.Replace(raw, "2f::", "2f::", 1)
	invalid = strings.Replace(invalid, `"mask":60}]`, `"valid":0,"mask":60}]`, 1)
	if ParseWANAssignment([]byte(invalid), "x").Prefix != "" || ParseWANAssignment([]byte(raw), "").IP != "" {
		t.Error("invalid delegation")
	}
	now := time.Now()
	s := &model.WANAddressSummary{IP: e.IP, Observed: now}
	if s.Current(e.IP, now) == nil || s.Current("", now) != nil || s.Current("203.0.113.2", now) != nil || s.Current(e.IP, now.Add(66*time.Second)) != nil {
		t.Fatal("stale lease")
	}
	data, _ := json.Marshal(s)
	if strings.Contains(string(data), e.IP) {
		t.Fatal("history leaked into summary")
	}
}

func TestWANJournalChangesRetentionAndRetry(t *testing.T) {
	d := t.TempDir()
	j := WANJournal{Dir: filepath.Join(d, "apps", "hl-home", WANJournalName)}
	now := time.Date(2026, 8, 10, 11, 12, 13, 0, cstZone)
	e := WANAssignment{IP: "203.0.113.1", Session: "a/1"}
	observe := func() *model.WANAddressSummary {
		s, err := j.Observe(now, e)
		if err != nil || s == nil {
			t.Fatalf("record: %v", err)
		}
		now = now.Add(time.Minute)
		return s
	}
	first := observe()
	e.Prefix = "2001:db8::/60"
	observe()
	if len(j.today) != 1 || j.today[0].Prefix != e.Prefix {
		t.Fatal("delayed prefix not coalesced")
	}
	p := filepath.Join(j.Dir, j.day+".json")
	before, err := os.Stat(p)
	if err != nil || before.Mode().Perm() != 0600 {
		t.Fatal("journal permissions")
	}
	root := drive.Root{ID: "nvme"}
	if !drive.PrivateWANHistory(root, d, p) || !drive.PrivateWANHistory(root, d, j.Dir) || drive.PrivateWANHistory(root, d, j.Dir+"-copy") {
		t.Fatal("private journal visibility")
	}
	e.Prefix = ""
	if observe().Prefix != "" {
		t.Error("stale prefix")
	}
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) {
		t.Fatal("unchanged observation wrote to disk")
	}
	j = WANJournal{Dir: j.Dir}
	if observe().Redials != 0 || len(j.today) != 1 {
		t.Fatal("service restart counted as redial")
	}
	e.Session = "a/2"
	if s := observe(); s.Redials != 1 || s.IPv4Changes != 0 || s.PrefixChanges != 0 {
		t.Fatal(s)
	}
	e.Prefix = "2001:db8:2::/60"
	e.IP = "203.0.113.2"
	if s := observe(); s.Redials != 1 || s.IPv4Changes != 1 || s.PrefixChanges != 1 || s.Since != first.Since {
		t.Fatal(s)
	}
	if s, err := j.Observe(now, WANAssignment{}); s != nil || err != nil {
		t.Fatal("offline")
	}
	now = now.AddDate(0, 0, 89)
	if s := observe(); s.Redials != 1 || s.PrefixChanges != 1 {
		t.Fatal(s)
	}
	now = now.AddDate(0, 0, 1)
	if s := observe(); s.Redials != 0 || s.IPv4Changes != 0 || s.PrefixChanges != 0 || len(j.today) != 0 {
		t.Fatal(s)
	}
	if _, err = os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("retention")
	}
	path := j.Dir
	j.Dir = filepath.Join(d, "blocked")
	if err := os.WriteFile(j.Dir, []byte("busy"), 0600); err != nil {
		t.Fatal(err)
	}
	e.Session = "b/1"
	if _, err := j.Observe(now, e); err == nil || j.last.Session == WANKey(e.Session) {
		t.Error("failed write accepted")
	}
	j.Dir = path
	if s := observe(); s.Redials != 1 || len(j.today) != 1 {
		t.Fatal(s)
	}
}

func TestWANStableBeyondRetentionSurvivesRestart(t *testing.T) {
	start := time.Date(2026, 3, 9, 23, 59, 0, 0, cstZone)
	e := WANAssignment{Session: "session-201", IP: "203.0.113.14", Prefix: "2001:db8:42::/60"}
	for _, redial := range []bool{false, true} {
		dir := t.TempDir()
		j := WANJournal{Dir: dir}
		if _, err := j.Observe(start, e); err != nil {
			t.Fatal(err)
		}
		day := j.day
		now := start.AddDate(0, 0, 91)
		old, err := j.Observe(now, e)
		if err != nil || old.Since != time.Date(2026, 3, 11, 0, 0, 0, 0, cstZone).Unix() {
			t.Fatal(old, err)
		}
		if _, err := os.Stat(filepath.Join(dir, day+".json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expired day still present")
		}
		j = WANJournal{Dir: dir}
		cur := e
		events := 0
		if redial {
			cur.Session = "session-208"
			events = 1
		}
		s, err := j.Observe(now.Add(30*time.Second), cur)
		if err != nil || s.Since != old.Since || s.Redials != events || len(j.today) != events || s.IPv4Changes != 0 || s.PrefixChanges != 0 {
			t.Fatalf("redial %v: %+v %v, events %d", redial, s, err, len(j.today))
		}
		if redial {
			continue
		}
		if s, err = j.Observe(now.Add(time.Minute), cur); err != nil || s.Since != old.Since+86400 || len(j.today) != 0 {
			t.Fatal("crossing midnight must shift the window without adding an event", s, err)
		}
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != 1 {
			t.Fatalf("expected one comparison record: %v %v", files, err)
		}
		p := filepath.Join(dir, files[0].Name())
		raw, err := os.ReadFile(p)
		info, statErr := os.Stat(p)
		if err != nil || statErr != nil || info.Mode().Perm() != 0600 || len(raw) > 1024 || strings.Contains(string(raw), e.IP) || strings.Contains(string(raw), e.Prefix) || strings.Contains(string(raw), e.Session) {
			t.Fatal("comparison record must not retain raw leases")
		}
		cur.IP = "203.0.113.15"
		cur.Prefix = "2001:db8:90::/60"
		s, err = j.Observe(now.Add(2*time.Minute), cur)
		if err != nil || s.IPv4Changes != 1 || s.PrefixChanges != 1 || s.Redials != 0 {
			t.Fatal(s, err)
		}
	}
}

func TestWANJournalBrokenDayIsolatedRetry(t *testing.T) {
	j := WANJournal{Dir: t.TempDir()}
	start := time.Date(2026, 7, 10, 0, 0, 0, 0, cstZone)
	e := WANAssignment{IP: "203.0.113.1", Session: "s1"}
	if _, err := j.Observe(start, e); err != nil {
		t.Fatal(err)
	}
	earlier := filepath.Join(j.Dir, j.day+".json")
	e.Session = "s2"
	if _, err := j.Observe(start.AddDate(0, 0, 1), e); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(j.Dir, j.day+".json")
	good, err := os.ReadFile(broken)
	if err != nil {
		t.Fatal(err)
	}
	damage := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("[{}]"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	damage(broken)
	j = WANJournal{Dir: j.Dir}
	now := start.AddDate(0, 0, 2)
	e.Session = "s3"
	// A damaged earlier day must not suppress new events or publish partial counts.
	if s, err := j.Observe(now, e); err == nil || (s != nil && s.Since != 0) || len(j.today) != 1 {
		t.Fatal("past damage", s, err, len(j.today))
	}
	if err := os.WriteFile(broken, good, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Observe(now.Add(30*time.Second), e); err == nil {
		t.Fatal("no backoff after a bad file")
	}
	damage(earlier) // The valid day already loaded must not be reopened on retry.
	if s, err := j.Observe(now.Add(20*time.Minute), e); err != nil || s.Redials != 2 || s.Since != start.Unix() || len(j.today) != 1 {
		t.Fatal("recovered history", s, err)
	}
	path := filepath.Join(j.Dir, j.day+".json")
	damage(path)
	j = WANJournal{Dir: j.Dir}
	e.Session = "s4"
	if _, err := j.Observe(now.Add(21*time.Minute), e); err == nil {
		t.Fatal("accepted a damaged current file")
	}
	if raw, _ := os.ReadFile(path); string(raw) != "[{}]" {
		t.Fatal("damaged current file overwritten")
	}
}

func TestWANCheckpointRecoversPartialCommit(t *testing.T) {
	j := WANJournal{Dir: t.TempDir()}
	when := time.Date(2026, 6, 1, 11, 1, 1, 0, cstZone)
	e := WANAssignment{Session: "a", IP: "203.0.113.9"}
	if _, err := j.Observe(when, e); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(j.Dir, wanStateFile)
	before, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	e.Session = "b"
	if _, err := j.Observe(when.Add(time.Minute), e); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{before, []byte("{"), []byte("null")} {
		if err := os.WriteFile(p, raw, 0600); err != nil {
			t.Fatal(err)
		}
		j = WANJournal{Dir: j.Dir}
		s, err := j.Observe(when.Add(2*time.Minute), e)
		if err != nil || s.Redials != 1 || len(j.today) != 2 || s.Since != when.Unix() {
			t.Fatal("failed to recover from daily file", s, err)
		}
		stat, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.Observe(when.Add(3*time.Minute), e); err != nil {
			t.Fatal(err)
		}
		stat2, err := os.Stat(p)
		if err != nil || !os.SameFile(stat, stat2) {
			t.Fatal("unchanged observations rewrote checkpoint")
		}
	}
}

func TestLiveWANSummaryKeepsPrefixWithoutJournal(t *testing.T) {
	if got := liveWANSummary(WANAssignment{}, time.Unix(0, 0)); got != nil {
		t.Fatalf("empty assignment must not publish a summary, got %+v", got)
	}
	now := time.Unix(1766_600_000, 0)
	got := liveWANSummary(WANAssignment{IP: "100.64.7.9", Prefix: "2001:db8:6500::/56"}, now)
	if got == nil || got.IP != "100.64.7.9" || got.Prefix != "2001:db8:6500::/56" || !got.Observed.Equal(now) {
		t.Fatalf("live summary mismatch: %+v", got)
	}
}
