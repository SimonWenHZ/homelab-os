package main

import "testing"

const procNetDevSample = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 1000 10 0 0 0 0 0 0 1000 10 0 0 0 0 0 0
br-lan: 5000 50 0 0 0 0 0 0 4000 40 0 0 0 0 0 0
eth0: 900 9 0 0 0 0 0 0 800 8 0 0 0 0 0 0
pppoe-wan: 38519700000 200000 0 0 0 0 0 0 1900000000 900000 0 0 0 0 0 0
`

func TestSumWANCountersDefaultsToWANDevices(t *testing.T) {
	down, up, ok := sumWANCounters(procNetDevSample, nil)
	if !ok {
		t.Fatal("expected a WAN device")
	}
	if down != 38519700000 || up != 1900000000 {
		t.Fatalf("down=%d up=%d", down, up)
	}
}

func TestSumWANCountersHonoursExplicitList(t *testing.T) {
	down, up, ok := sumWANCounters(procNetDevSample, []string{"eth0", "pppoe-wan"})
	if !ok || down != 38519700000+900 || up != 1900000000+800 {
		t.Fatalf("down=%d up=%d ok=%v", down, up, ok)
	}
	if _, _, ok := sumWANCounters(procNetDevSample, []string{"nope0"}); ok {
		t.Fatal("unknown interface must not report a reading")
	}
}
