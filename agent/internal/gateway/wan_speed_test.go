package gateway

import (
	"net"
	"testing"
	"time"

	"github.com/showwin/speedtest-go/speedtest"
)

func TestDialLatencyMeasuresLocalListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	rtt, err := dialLatency(listener.Addr().String())
	if err != nil {
		t.Fatalf("dialLatency: %v", err)
	}
	if rtt <= 0 || rtt > 2*time.Second {
		t.Fatalf("unexpected rtt: %v", rtt)
	}
	if _, err := dialLatency(""); err == nil {
		t.Fatal("empty host must fail")
	}
}

func TestDomesticServersKeepsOnlyChineseNodes(t *testing.T) {
	servers := speedtest.Servers{
		{ID: "1", Country: "China", Name: "Shanghai"},
		{ID: "2", Country: "Taiwan", Name: "Taoyuan"},
		{ID: "3", Country: "China", Name: "Kunshan"},
		nil,
	}
	got := domesticServers(servers)
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "3" {
		t.Fatalf("unexpected domestic set: %#v", got)
	}
}
