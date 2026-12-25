package gateway

import (
	"bufio"
	"bytes"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

type candidateFlow struct {
	key         DirectFlowKey
	mac, srcStr string
	ct          parsedConntrackFlow
	owned       bool
}

func conntrackLine(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) > 0 && bytes.IndexByte(data, '\n') < 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return bufio.ScanLines(data, atEOF)
}

// PollDirectFlows performs ONE unified zero-allocation byte scan of /proc/net/nf_conntrack
// that simultaneously produces:
//  1. ConntrackSnapshot (total count + per-LAN-IP original-direction counts, replacing readConntrackStats)
//  2. Per-flow byte deltas for every LAN client, cross-deduplicated against mihomoTuples.
//
// Attribution no longer depends on a Nikki bypass list: on a stock OpenClash/iStoreOS
// box (no /etc/config/nikki) that gate silently produced zero direct bytes, which is why
// the panel only ever saw what mihomo itself reported.
func (t *DirectGatewayTracker) PollDirectFlows(
	ipToMac map[string]string,
	mihomoTuples map[DirectFlowKey]struct{},
	now time.Time,
) []DirectFlowEntry {
	t.mu.Lock()
	defer func() {
		t.pushLocked()
		t.mu.Unlock()
	}()
	t.pullLocked()

	t.refreshRouterNetLocked(now)
	t.refreshBypassedMACsLocked(now)
	t.ingestDnsmasqLogLocked(ipToMac, now)

	ipAddrToStr, lanAddrToMAC := t.buildAddrMapsLocked(ipToMac)
	if len(lanAddrToMAC) == 0 && len(t.lanPrefixes) == 0 {
		t.lastActiveCount = 0
		return nil
	}

	f, err := os.Open(t.ConntrackPath)
	if err != nil {
		t.lastConntrackErr = err.Error()
		return nil
	}
	defer f.Close()

	candidates, totalCount, perIP, err := t.scanConntrackCandidatesLocked(f, ipAddrToStr, lanAddrToMAC, mihomoTuples)
	defer func() {
		clear(candidates)
		if cap(candidates) <= 4096 {
			t.candidates = candidates[:0]
		}
	}()
	if err != nil {
		t.lastConntrackErr = err.Error()
		return nil
	}
	t.lastConntrackErr = ""

	t.ConntrackSnap.Store(&ConntrackSnapshot{
		SampledAt: now,
		Total:     totalCount,
		PerIP:     perIP,
	})

	previousMapping := t.mapped
	t.mapped = lanAddrToMAC

	return t.reconcileDirectFlowsLocked(candidates, previousMapping, now)
}

func (t *DirectGatewayTracker) buildAddrMapsLocked(ipToMac map[string]string) (map[netip.Addr]string, map[netip.Addr]string) {
	ipAddrToStr := make(map[netip.Addr]string, len(ipToMac))
	lanAddrToMAC := make(map[netip.Addr]string, len(ipToMac))
	for ipStr, rawMAC := range ipToMac {
		addr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		ipAddrToStr[addr] = ipStr
		mac := strings.ToUpper(strings.TrimSpace(rawMAC))
		if mac != "" {
			lanAddrToMAC[addr] = mac
		}
	}
	return ipAddrToStr, lanAddrToMAC
}

func (t *DirectGatewayTracker) scanConntrackCandidatesLocked(
	f *os.File,
	ipAddrToStr map[netip.Addr]string,
	lanAddrToMAC map[netip.Addr]string,
	mihomoTuples map[DirectFlowKey]struct{},
) ([]candidateFlow, int, map[string]int, error) {
	if cap(t.scanBuf) < 64*1024 {
		t.scanBuf = make([]byte, 0, 64*1024)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(t.scanBuf[:0], 256*1024)
	sc.Split(conntrackLine)

	totalCount := 0
	perIP := make(map[string]int, 48)
	candidates := t.candidates[:0]

	for sc.Scan() {
		line := sc.Bytes()
		totalCount++

		// FAST PATH: extract ONLY the first `src=` token with zero heap allocation.
		origSrc, afterSrc, ok := extractFirstSrcAddr(line)
		if !ok {
			continue
		}
		if s, known := ipAddrToStr[origSrc]; known {
			perIP[s]++
		} else if origSrc.Is4() && origSrc.IsPrivate() {
			s := origSrc.String()
			ipAddrToStr[origSrc] = s
			perIP[s]++
		}
		mac, knownMAC := lanAddrToMAC[origSrc]
		_, routerSelf := t.routerLANAddrs[origSrc]
		if !knownMAC && !routerSelf && !t.inLANPrefixLocked(origSrc) {
			continue
		}

		// SLOW PATH: full zero-alloc byte parse for every LAN-sourced flow.
		ct, ok := parseConntrackFlowBytes(line, origSrc, afterSrc)
		if !ok || ct.mark == 129 { // Nikki TUN
			continue
		}
		if t.isLocalOrSpecialDestLocked(ct.origDst) {
			continue
		}
		if t.isProxyOrRouterLegLocked(ct) {
			continue
		}

		fk := DirectFlowKey{
			Proto: ct.proto, Zone: ct.zone,
			Src: ct.origSrc, Sport: ct.origSport,
			Dst: ct.origDst, Dport: ct.origDport,
		}
		_, owned := mihomoTuples[fk]
		if !owned && fk.Zone != 0 {
			unzoned := fk
			unzoned.Zone = 0
			_, owned = mihomoTuples[unzoned]
		}
		srcStr := ipAddrToStr[ct.origSrc]
		if srcStr == "" {
			srcStr = ct.origSrc.String()
		}
		candidates = append(candidates, candidateFlow{
			key: fk, owned: owned, mac: mac, srcStr: srcStr, ct: ct,
		})
	}
	return candidates, totalCount, perIP, sc.Err()
}

// inLANPrefixLocked reports whether addr belongs to a LAN subnet. It lets a
// client keep being counted while its IPv6 privacy address has no neighbour
// entry yet; that flow is then keyed by address instead of by MAC.
func (t *DirectGatewayTracker) inLANPrefixLocked(addr netip.Addr) bool {
	for _, p := range t.lanPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// localProxyPorts are the ports the proxy core and its DNS listener own. Traffic
// that terminates here is already accounted by mihomo; counting the conntrack
// copy as well is what produced the double counting seen with fake-ip.
var localProxyPorts = map[uint16]struct{}{
	7890: {}, 7891: {}, 7892: {}, 7893: {}, 7895: {}, 1053: {},
}

// isProxyOrRouterLegLocked drops flows that never leave the box: the request leg
// to a local proxy port, the reply leg coming back from one, DNS, and traffic
// addressed to the router itself.
func (t *DirectGatewayTracker) isProxyOrRouterLegLocked(ct parsedConntrackFlow) bool {
	if _, isRouter := t.selfAddrs[ct.origDst]; isRouter {
		return true
	}
	if _, ok := localProxyPorts[ct.origDport]; ok {
		if _, isRouter := t.routerLANAddrs[ct.origDst]; isRouter {
			return true
		}
	}
	if _, isRouter := t.routerLANAddrs[ct.replySrc]; isRouter {
		if _, ok := localProxyPorts[ct.replySport]; ok {
			return true
		}
	}
	return ct.origDport == 53 || ct.replySport == 53
}

func (t *DirectGatewayTracker) reconcileDirectFlowsLocked(
	candidates []candidateFlow,
	previousMapping map[netip.Addr]string,
	now time.Time,
) []DirectFlowEntry {
	if !t.initialized {
		for _, c := range candidates {
			host := t.LookupDomainLocked(c.mac, c.ct.origDst, now)
			t.seen[c.key] = &directFlowState{
				down: c.ct.replyBytes, up: c.ct.origBytes,
				firstSeen: now, lastSeen: now, lastActive: now,
				mac: c.mac, host: host, owned: c.owned,
			}
		}
		t.initialized = true
		t.lastActiveCount = 0
		return nil
	}

	flows := make([]DirectFlowEntry, 0, min(t.lastActiveCount, len(candidates)))
	activeCount := 0
	for _, c := range candidates {
		prev, dDown, dUp, isNew := t.updateFlowStateLocked(c, previousMapping, now)
		if isNew {
			prev.owned = false
		}
		prev.owned = prev.owned || c.owned
		if prev.owned {
			continue
		}

		isActive := false
		if c.ct.proto == 6 {
			isActive = c.ct.isTCPActive
		} else if c.ct.proto == 17 {
			isActive = !c.ct.unreplied && (isNew || dDown > 0 || dUp > 0 || now.Sub(prev.lastActive) <= udpActiveWindow)
		}
		if isActive {
			activeCount++
		}
		if !isActive && !isNew && dDown == 0 && dUp == 0 {
			continue
		}
		flows = append(flows, buildDirectFlowEntry(c, prev, dDown, dUp, isNew, isActive))
	}

	for k, st := range t.seen {
		if now.Sub(st.lastSeen) > flowGraceTTL {
			delete(t.seen, k)
		}
	}
	t.lastActiveCount = activeCount
	return flows
}

func (t *DirectGatewayTracker) updateFlowStateLocked(
	c candidateFlow,
	previousMapping map[netip.Addr]string,
	now time.Time,
) (*directFlowState, uint64, uint64, bool) {
	prev, existed := t.seen[c.key]
	if existed && prev.mac != c.mac {
		existed = false
	}
	if existed {
		var dDown, dUp uint64
		isNew := false
		if c.ct.replyBytes < prev.down || c.ct.origBytes < prev.up {
			dDown, dUp = c.ct.replyBytes, c.ct.origBytes
			prev.firstSeen = now
			prev.host = t.LookupDomainLocked(c.mac, c.ct.origDst, now)
			isNew = true
		} else {
			dDown = c.ct.replyBytes - prev.down
			dUp = c.ct.origBytes - prev.up
		}
		prev.down, prev.up = c.ct.replyBytes, c.ct.origBytes
		prev.lastSeen = now
		prev.mac = c.mac
		if prev.host == "" {
			if h := t.LookupDomainLocked(c.mac, c.ct.origDst, now); h != "" {
				prev.host = h
			}
		}
		if dDown > 0 || dUp > 0 {
			prev.lastActive = now
		}
		return prev, dDown, dUp, isNew
	}

	baseline := previousMapping[c.key.Src] != c.mac
	st := &directFlowState{
		down: c.ct.replyBytes, up: c.ct.origBytes,
		firstSeen: now, lastSeen: now, lastActive: now,
		mac: c.mac, host: t.LookupDomainLocked(c.mac, c.ct.origDst, now), owned: c.owned,
	}
	t.seen[c.key] = st
	if baseline {
		return st, 0, 0, false
	}
	return st, c.ct.replyBytes, c.ct.origBytes, true
}

func buildDirectFlowEntry(c candidateFlow, prev *directFlowState, dDown, dUp uint64, isNew, isActive bool) DirectFlowEntry {
	if prev.dstStr == "" {
		prev.dstStr = c.ct.origDst.String()
	}
	dstStr := prev.dstStr
	host := prev.host
	if host == "" {
		host = dstStr
	}
	protoName := "TCP"
	if c.ct.proto == 17 {
		protoName = "UDP"
	}
	if prev.keyStr == "" {
		prev.keyStr = strings.ToLower(protoName) + "|" + c.srcStr + "|" + strconv.Itoa(int(c.ct.origSport)) + "|" + dstStr + "|" + strconv.Itoa(int(c.ct.origDport))
		if c.key.Zone != 0 {
			prev.keyStr += "|" + strconv.Itoa(int(c.key.Zone))
		}
	}
	return DirectFlowEntry{
		Key:             prev.keyStr,
		ClientMAC:       c.mac,
		SourceIP:        c.srcStr,
		DestinationIP:   dstStr,
		DestinationPort: int(c.ct.origDport),
		Host:            host,
		Network:         protoName,
		FirstSeen:       prev.firstSeen,
		TotalDown:       c.ct.replyBytes,
		TotalUp:         c.ct.origBytes,
		DeltaDown:       dDown,
		DeltaUp:         dUp,
		IsNew:           isNew,
		IsActive:        isActive,
	}
}

func (t *DirectGatewayTracker) isLocalOrSpecialDestLocked(addr netip.Addr) bool {
	if IsPrivateOrSpecialAddr(addr) {
		return true
	}
	if _, isSelf := t.selfAddrs[addr]; isSelf {
		return true
	}
	for _, pfx := range t.lanPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

type parsedConntrackFlow struct {
	proto       uint8 // 6=tcp, 17=udp
	zone        uint16
	origSrc     netip.Addr
	origDst     netip.Addr
	origSport   uint16
	origDport   uint16
	origBytes   uint64
	replySrc    netip.Addr
	replyDst    netip.Addr
	replySport  uint16
	replyDport  uint16
	replyBytes  uint64
	mark        uint64
	isTCPActive bool
	unreplied   bool
}

var (
	tokSrcEq       = []byte("src=")
	tokUnreplied   = []byte("[UNREPLIED]")
	tokEstablished = []byte("ESTABLISHED")
	tokSynSent     = []byte("SYN_SENT")
	tokSynRecv     = []byte("SYN_RECV")
)

func bytesAsTempString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return unsafe.String(&b[0], len(b))
}

// extractFirstSrcAddr finds the first `src=<ip>` token on a conntrack line without allocations.
func extractFirstSrcAddr(line []byte) (netip.Addr, int, bool) {
	pos := bytes.Index(line, tokSrcEq)
	if pos < 0 {
		return netip.Addr{}, 0, false
	}
	valStart := pos + len(tokSrcEq)
	end := valStart
	for end < len(line) && line[end] != ' ' && line[end] != '\t' {
		end++
	}
	addr, err := netip.ParseAddr(bytesAsTempString(line[valStart:end]))
	if err != nil {
		return netip.Addr{}, 0, false
	}
	return addr.Unmap(), end, true
}

func parseUintBytes(b []byte) (uint64, bool) {
	if len(b) == 0 {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		digit := uint64(c - '0')
		if n > (^uint64(0)-digit)/10 {
			return 0, false
		}
		n = n*10 + digit
	}
	return n, true
}

func parseConntrackFlowBytes(line []byte, origSrc netip.Addr, afterFirstSrc int) (parsedConntrackFlow, bool) {
	var out parsedConntrackFlow
	out.origSrc = origSrc

	hdr := line[:afterFirstSrc]
	for len(hdr) > 0 {
		i := bytes.IndexAny(hdr, " \t")
		if i < 0 {
			break
		}
		switch string(hdr[:i]) {
		case "tcp":
			out.proto = 6
		case "udp":
			out.proto = 17
		}
		if out.proto != 0 {
			break
		}
		hdr = hdr[i+1:]
	}
	if out.proto == 0 {
		return out, false
	}
	out.isTCPActive = out.proto == 6 && (bytes.Contains(hdr, tokEstablished) || bytes.Contains(hdr, tokSynSent) || bytes.Contains(hdr, tokSynRecv))
	out.unreplied = bytes.Contains(line[afterFirstSrc:], tokUnreplied)

	srcCount, dstCount, sportCount, dportCount, bytesCount := 1, 0, 0, 0, 0
	i, n := afterFirstSrc, len(line)
	for i < n {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		for i < n && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		tok := line[start:i]
		eq := bytes.IndexByte(tok, '=')
		if eq <= 0 || eq == len(tok)-1 {
			continue
		}
		k, v := tok[:eq], tok[eq+1:]
		switch {
		case bytes.Equal(k, []byte("src")):
			srcCount++
			if srcCount == 2 {
				if addr, err := netip.ParseAddr(bytesAsTempString(v)); err == nil {
					out.replySrc = addr.Unmap()
				}
			}
		case bytes.Equal(k, []byte("dst")):
			dstCount++
			if addr, err := netip.ParseAddr(bytesAsTempString(v)); err == nil {
				if dstCount == 1 {
					out.origDst = addr.Unmap()
				} else if dstCount == 2 {
					out.replyDst = addr.Unmap()
				}
			}
		case bytes.Equal(k, []byte("sport")):
			sportCount++
			p, ok := parseUintBytes(v)
			if !ok || p > 65535 {
				return out, false
			}
			if sportCount == 1 {
				out.origSport = uint16(p)
			} else if sportCount == 2 {
				out.replySport = uint16(p)
			}
		case bytes.Equal(k, []byte("dport")):
			dportCount++
			p, ok := parseUintBytes(v)
			if !ok || p > 65535 {
				return out, false
			}
			if dportCount == 1 {
				out.origDport = uint16(p)
			} else if dportCount == 2 {
				out.replyDport = uint16(p)
			}
		case bytes.Equal(k, []byte("bytes")):
			b, valid := parseUintBytes(v)
			if !valid || srcCount != bytesCount+1 {
				return out, false
			}
			bytesCount++
			if srcCount == 1 {
				out.origBytes = b
			} else {
				out.replyBytes = b
			}
		case bytes.Equal(k, []byte("mark")):
			if m, ok := parseUintBytes(v); ok {
				out.mark = m
			}
		case bytes.Equal(k, []byte("zone")):
			if z, ok := parseUintBytes(v); ok && z <= 65535 {
				out.zone = uint16(z)
			}
		}
	}

	if !out.origDst.IsValid() || !out.replySrc.IsValid() || !out.replyDst.IsValid() || dstCount != 2 || srcCount != 2 || bytesCount != 2 || sportCount != 2 || dportCount != 2 {
		return out, false
	}
	return out, true
}
