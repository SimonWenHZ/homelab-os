package gateway

import (
	"bytes"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func (t *DirectGatewayTracker) MaintainDNSLog(ipToMac map[string]string, now time.Time) {
	t.mu.Lock()
	defer func() {
		t.pushLocked()
		t.mu.Unlock()
	}()
	t.pullLocked()
	t.ingestDnsmasqLogLocked(ipToMac, now)
}

func TestParseNikkiBypassedMACs(t *testing.T) {
	cfg := `
config lan_access_control 'iot_direct'
	option enabled '1'
	list mac '02:00:00:00:05:01'
	list mac '02:00:00:00:05:02'
	option dns '0'
	option proxy '0'

config lan_access_control 'disabled_rule'
	option enabled '0'
	list mac '02:00:00:00:05:ff'
	option proxy '0'

config lan_access_control
	option enabled '1'
	option dns '1'
	option proxy '1'
`
	got := ParseNikkiBypassedMACs(cfg)
	if len(got) != 2 {
		t.Fatalf("expected 2 bypassed MACs, got %d: %#v", len(got), got)
	}
	if _, ok := got["02:00:00:00:05:01"]; !ok {
		t.Fatalf("missing bypassed MAC 1")
	}
	if _, ok := got["02:00:00:00:05:02"]; !ok {
		t.Fatalf("missing bypassed MAC 2")
	}
	if _, ok := got["02:00:00:00:05:FF"]; ok {
		t.Fatalf("disabled rule should not be included")
	}
}

func TestDirectGatewayTrackerEndToEnd(t *testing.T) {
	dir := t.TempDir()
	nikkiPath := filepath.Join(dir, "nikki")
	dnsPath := filepath.Join(dir, "dnsmasq.log")
	ctPath := filepath.Join(dir, "nf_conntrack")

	nikkiCfg := `
config lan_access_control 'iot_direct'
	option enabled '1'
	list mac '02:00:00:00:05:01'
	list mac '02:00:00:00:05:02'
	option dns '0'
	option proxy '0'
`
	if err := os.WriteFile(nikkiPath, []byte(nikkiCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	dnsLog := `Dec 14 22:41:11 dnsmasq-dhcp[1]: DHCPACK(br-lan) 192.0.2.133 02:00:00:00:05:01 media-box
Dec 14 22:41:13 dnsmasq[1]: 5 192.0.2.133/51234 query[A] api.media.example from 192.0.2.133
Dec 14 22:41:13 dnsmasq[1]: 5 192.0.2.133/51234 reply api.media.example is <CNAME>
Dec 14 22:41:13 dnsmasq[1]: 5 192.0.2.133/51234 reply edge.cdn.example is 198.51.100.160
Dec 14 22:41:14 dnsmasq[1]: 6 192.0.2.132/44411 query[A] mqtt.iot.example from 192.0.2.132
Dec 14 22:41:14 dnsmasq[1]: 6 192.0.2.132/44411 cached mqtt.iot.example is 198.51.100.20
Dec 14 22:41:14 dnsmasq[1]: 7 192.0.2.133/51235 reply tracker.iot.example is NODATA-IPv6
`
	if err := os.WriteFile(dnsPath, []byte(dnsLog), 0o644); err != nil {
		t.Fatal(err)
	}

	ct1 := `ipv4     2 tcp      6 7428 ESTABLISHED src=192.0.2.133 dst=198.51.100.160 sport=41000 dport=443 packets=10 bytes=1000 src=198.51.100.160 dst=203.0.113.197 sport=443 dport=41000 packets=20 bytes=5000 [ASSURED] mark=0 zone=0 use=2
ipv4     2 tcp      6 7428 ESTABLISHED src=192.0.2.133 dst=198.18.6.14 sport=41001 dport=443 packets=5 bytes=500 src=192.0.2.1 dst=192.0.2.133 sport=7891 dport=41001 packets=5 bytes=500 [ASSURED] mark=0 zone=0 use=2
ipv4     2 tcp      6 7428 ESTABLISHED src=192.0.2.119 dst=1.2.3.4 sport=51000 dport=443 packets=10 bytes=1000 src=1.2.3.4 dst=203.0.113.197 sport=443 dport=51000 packets=20 bytes=5000 [ASSURED] mark=0 zone=0 use=2
ipv4     2 udp      17 50 src=192.0.2.133 dst=192.0.2.1 sport=51234 dport=53 packets=1 bytes=64 src=192.0.2.1 dst=192.0.2.133 sport=53 dport=51234 packets=1 bytes=128 mark=0 zone=0 use=2
`
	if err := os.WriteFile(ctPath, []byte(ct1), 0o644); err != nil {
		t.Fatal(err)
	}

	tracker := NewDirectGatewayTracker()
	tracker.NikkiConfigPath = nikkiPath
	tracker.DNSLogPath = dnsPath
	tracker.ConntrackPath = ctPath
	tracker.routerLANAddrs[netip.MustParseAddr("192.0.2.1")] = struct{}{}

	ipToMac := map[string]string{
		"192.0.2.133": "02:00:00:00:05:01",
		"192.0.2.132": "02:00:00:00:05:02",
		"192.0.2.119": "02:00:00:00:05:03", // NOT bypassed
	}

	now := time.Date(2026, 12, 14, 22, 41, 15, 0, cstZone)
	if got := tracker.PollDirectFlows(ipToMac, nil, now); got != nil {
		t.Fatalf("expected nil on baseline poll, got %#v", got)
	}

	ct2 := `ipv4     2 tcp      6 7428 ESTABLISHED src=192.0.2.133 dst=198.51.100.160 sport=41000 dport=443 packets=15 bytes=1800 src=198.51.100.160 dst=203.0.113.197 sport=443 dport=41000 packets=30 bytes=9500 [ASSURED] mark=0 zone=0 use=2
ipv4     2 tcp      6 7428 ESTABLISHED src=192.0.2.132 dst=198.51.100.20 sport=52000 dport=8883 packets=3 bytes=320 src=198.51.100.20 dst=203.0.113.197 sport=8883 dport=52000 packets=4 bytes=640 [ASSURED] mark=0 zone=0 use=2
ipv4     2 udp      17 50 src=192.0.2.132 dst=8.8.8.8 sport=53000 dport=443 packets=3 bytes=320 src=8.8.8.8 dst=203.0.113.197 sport=443 dport=53000 packets=4 bytes=640 mark=129 zone=0 use=2
ipv4     2 tcp      6 7428 ESTABLISHED src=192.0.2.119 dst=1.2.3.4 sport=51000 dport=443 packets=20 bytes=2000 src=1.2.3.4 dst=203.0.113.197 sport=443 dport=51000 packets=40 bytes=10000 [ASSURED] mark=0 zone=0 use=2
`
	if err := os.WriteFile(ctPath, []byte(ct2), 0o644); err != nil {
		t.Fatal(err)
	}

	flows := tracker.PollDirectFlows(ipToMac, nil, now.Add(2*time.Second))
	if len(flows) != 3 {
		t.Fatalf("expected 3 direct flows (a client absent from the Nikki list still counts), got %d: %#v", len(flows), flows)
	}

	byHost := map[string]DirectFlowEntry{}
	for _, f := range flows {
		byHost[f.Host] = f
	}
	xg, ok := byHost["api.media.example"]
	if !ok {
		t.Fatalf("expected CNAME-resolved original domain api.media.example, got %#v", byHost)
	}
	if xg.DeltaDown != 4500 || xg.DeltaUp != 800 || xg.IsNew {
		t.Fatalf("unexpected media delta: %#v", xg)
	}
	rb, ok := byHost["mqtt.iot.example"]
	if !ok {
		t.Fatalf("expected cached domain mqtt.iot.example, got %#v", byHost)
	}
	if rb.DeltaDown != 640 || rb.DeltaUp != 320 || !rb.IsNew {
		t.Fatalf("unexpected iot delta: %#v", rb)
	}
	// The box this runs on has no /etc/config/nikki: every LAN client must be
	// attributed, not just the ones listed as bypassed.
	plain, ok := byHost["1.2.3.4"]
	if !ok {
		t.Fatalf("expected the non-bypassed client 1.2.3.4, got %#v", byHost)
	}
	if plain.ClientMAC != "02:00:00:00:05:03" || plain.DeltaDown != 5000 || plain.DeltaUp != 1000 {
		t.Fatalf("unexpected non-bypassed flow: %#v", plain)
	}
}

const (
	testFixtureMAC = "02:00:00:00:01:01"
	testFixtureIP  = "192.0.2.20"
)

func testFixtureTracker(t testing.TB) (*DirectGatewayTracker, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	g := NewDirectGatewayTracker()
	g.NikkiConfigPath = filepath.Join(dir, "nikki")
	g.DNSLogPath = filepath.Join(dir, "dns")
	g.ConntrackPath = filepath.Join(dir, "ct")
	g.BypassedMACs[testFixtureMAC] = struct{}{}
	g.LastNetRefresh = time.Now()
	g.LastNikkiCheck = time.Now()
	return g, map[string]string{testFixtureIP: testFixtureMAC}
}

func testFixtureLine(state string, up, down int) string {
	return fmt.Sprintf("ipv4 2 tcp 6 100 %s src=%s dst=8.8.8.8 sport=50001 dport=443 packets=2 bytes=%d src=8.8.8.8 dst=192.0.2.1 sport=443 dport=50001 packets=2 bytes=%d zone=4 mark=0 use=1\n", state, testFixtureIP, up, down)
}

func writeTestFixture(t testing.TB, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDNSAppendInodeAndPartial(t *testing.T) {
	g, m := testFixtureTracker(t)
	g.MaxDNSLogBytes = 1
	f, err := os.OpenFile(g.DNSLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	ino := st.Sys().(*syscall.Stat_t).Ino
	writes := make(chan string)
	written := make(chan error, 1)
	defer close(writes)
	go func() {
		for line := range writes {
			_, err := f.WriteString(line)
			written <- err
		}
	}()
	for i := 1; i <= 100; i++ {
		writes <- fmt.Sprintf("dnsmasq[1]: %d %s/99 reply %d.test is 8.8.8.", i, testFixtureIP, i)
		if err := <-written; err != nil {
			t.Fatal(err)
		}
		g.MaintainDNSLog(m, time.Now())
		fi, err := os.Stat(g.DNSLogPath)
		if err != nil || fi.Sys().(*syscall.Stat_t).Ino != ino || fi.Size() != 0 || g.TruncateCount != uint64(i) {
			t.Fatalf("round %d %v %+v", i, err, g.Health())
		}
		writes <- fmt.Sprintf("%d\n", i)
		if err := <-written; err != nil {
			t.Fatal(err)
		}
		g.MaxDNSLogBytes = 0
		g.MaintainDNSLog(m, time.Now())
		g.MaxDNSLogBytes = 1
		if got := g.LookupDomainLocked(testFixtureMAC, netip.MustParseAddr(fmt.Sprintf("8.8.8.%d", i)), time.Now()); got != fmt.Sprintf("%d.test", i) {
			t.Fatalf("lost partial at %d: %s", i, got)
		}
	}
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := f.WriteString("padding\n"); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i < 100; i++ {
		g.MaintainDNSLog(m, time.Now())
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(g.DNSLogPath)
	if err != nil || fi.Sys().(*syscall.Stat_t).Ino != ino {
		t.Fatal("inode changed during append")
	}
}

func TestDNSBoundAndIsolation(t *testing.T) {
	g, m := testFixtureTracker(t)
	now := time.Now()
	m["2001:db8::1"] = testFixtureMAC
	m["192.0.2.21"] = "02:00:00:00:01:02"
	for i := 1; i <= maxPerMACDNSEntries+2000; i++ {
		g.parseDnsmasqLineLocked(fmt.Sprintf("dnsmasq[1]: %d %s/1 query[A] h%d.test from %s", i, testFixtureIP, i, testFixtureIP), m, now, false)
		g.parseDnsmasqLineLocked(fmt.Sprintf("dnsmasq[1]: %d %s/1 reply cdn.test is 9.8.%d.%d", i, testFixtureIP, i/256, i%256), m, now, false)
		if len(g.perMACDNS) > maxPerMACDNSEntries || len(g.recentQueries) > maxRecentDNSQueries || len(g.perMACOrder) > maxPerMACDNSEntries || len(g.recentQueryOrder) > maxRecentDNSQueries {
			t.Fatal(i)
		}
	}
	if len(g.perMACDNS) != maxPerMACDNSEntries || len(g.recentQueries) != maxRecentDNSQueries {
		t.Fatal("flood fixture ineffective")
	}
	addr := netip.MustParseAddr("8.8.8.8")
	g.parseDnsmasqLineLocked("dnsmasq[1]: 1 2001:db8::1/1 reply one.test is ::ffff:8.8.8.8", m, now, false)
	if g.LookupDomainLocked(m["192.0.2.21"], addr, now) != "" {
		t.Fatal("cross-device fallback")
	}
	g.parseDnsmasqLineLocked("dnsmasq[1]: 2 192.0.2.21/1 reply two.test is 8.8.8.8", m, now, false)
	if g.LookupDomainLocked(m[testFixtureIP], addr, now) != "one.test" || g.LookupDomainLocked(m["192.0.2.21"], addr, now) != "two.test" {
		t.Fatal("CDN collision")
	}
	g.parseDnsmasqLineLocked("dnsmasq[1]: 3 192.0.2.20/1 reply third.test is 8.8.8.8", m, now, false)
	if g.LookupDomainLocked(testFixtureMAC, addr, now) != "" {
		t.Fatal("ambiguous domain")
	}
}

func TestBaselineFlapAndIncomplete(t *testing.T) {
	g, m := testFixtureTracker(t)
	now := time.Now()
	writeTestFixture(t, g.ConntrackPath, testFixtureLine("ESTABLISHED", 1000, 2000000))
	if len(g.PollDirectFlows(nil, nil, now)) > 0 || g.initialized {
		t.Fatal("early baseline")
	}
	if len(g.PollDirectFlows(m, nil, now)) > 0 {
		t.Fatal("spike")
	}
	g.PollDirectFlows(nil, nil, now.Add(time.Second))
	old := g.LatestConntrackSnapshot()
	for _, tail := range []string{"incomplete", strings.Repeat("x", 300000)} {
		writeTestFixture(t, g.ConntrackPath, testFixtureLine("ESTABLISHED", 2000, 3000000)+tail)
		if len(g.PollDirectFlows(m, nil, now.Add(2*time.Second))) != 0 || g.LatestConntrackSnapshot() != old || g.lastConntrackErr == "" {
			t.Fatal("partial read committed")
		}
	}
	writeTestFixture(t, g.ConntrackPath, testFixtureLine("ESTABLISHED", 1100, 2000123))
	got := g.PollDirectFlows(m, nil, now.Add(3*time.Second))
	if len(got) != 1 || got[0].IsNew || got[0].DeltaDown != 123 || got[0].DeltaUp != 100 || !got[0].FirstSeen.Equal(now) {
		t.Fatal(got)
	}
}

func TestConntrackCounters(t *testing.T) {
	line := strings.TrimSpace(testFixtureLine("ESTABLISHED", 111, 333))
	parse := func(s string) (parsedConntrackFlow, bool) {
		b := []byte(s)
		ip, i, _ := extractFirstSrcAddr(b)
		return parseConntrackFlowBytes(b, ip, i)
	}
	for _, v := range []string{line, strings.ReplaceAll(line, " ", "\t"), strings.TrimPrefix(line, "ipv4 2 "), strings.Split(line, " zone=")[0]} {
		if ct, ok := parse(v); !ok || ct.origBytes != 111 || ct.replyBytes != 333 || !ct.isTCPActive {
			t.Fatal(ct)
		}
	}
	for _, v := range []string{"", "bytes=bogus", "bytes=18446744073709551616", "bytes=1 bytes=9"} {
		if _, ok := parse(strings.Replace(line, "bytes=111", v, 1)); ok {
			t.Fatal(v)
		}
	}
}

func BenchmarkConntrackScan(b *testing.B) {
	for _, n := range []int{1000, 10000, 50000} {
		b.Run(fmt.Sprintf("%dk", n/1000), func(b *testing.B) {
			g, m := testFixtureTracker(b)
			now := time.Now()
			m["192.0.2.21"] = "02:00:00:00:01:02"
			var data bytes.Buffer
			for i := 0; i < n; i++ {
				line := strings.Replace(testFixtureLine("TIME_WAIT", 100, 800), "50001", fmt.Sprint(i+1), 2)
				if i%100 != 0 {
					line = strings.Replace(line, testFixtureIP, "192.0.2.21", 1)
				}
				data.WriteString(line)
			}
			writeTestFixture(b, g.ConntrackPath, data.String())
			writeTestFixture(b, g.DNSLogPath, "")
			g.PollDirectFlows(m, nil, now)
			if g.LatestConntrackSnapshot().Total != n || len(g.seen) != n/100 {
				b.Fatal("bad fixture")
			}
			b.ReportAllocs()
			b.SetBytes(int64(data.Len()))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				g.PollDirectFlows(m, nil, now)
			}
		})
	}
}

func TestParserAllocationsAndUDPActivity(t *testing.T) {
	line := strings.Replace(testFixtureLine("ESTABLISHED", 30, 40), "tcp 6 100 ESTABLISHED", "udp 17 100", 1)
	raw := []byte(line[:len(line)-1])
	allocs := testing.AllocsPerRun(200, func() {
		src, pos, ok := extractFirstSrcAddr(raw)
		ct, valid := parseConntrackFlowBytes(raw, src, pos)
		if !ok || !valid || ct.proto != 17 || ct.replyBytes != 40 {
			t.Fatal(ct)
		}
	})
	if allocs != 0 {
		t.Fatalf("per-line allocations: %v", allocs)
	}
	g, m := testFixtureTracker(t)
	now := time.Now()
	writeTestFixture(t, g.ConntrackPath, line)
	g.PollDirectFlows(m, nil, now)
	if got := g.PollDirectFlows(m, nil, now.Add(31*time.Second)); len(got) != 0 {
		t.Fatal("idle UDP active", got)
	}
	writeTestFixture(t, g.ConntrackPath, strings.Replace(line, "bytes=40", "bytes=80", 1))
	got := g.PollDirectFlows(m, nil, now.Add(32*time.Second))
	if len(got) != 1 || !got[0].IsActive || got[0].DeltaDown != 40 {
		t.Fatal(got)
	}
}
