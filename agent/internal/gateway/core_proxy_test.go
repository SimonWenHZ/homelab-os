package gateway

import "testing"

func TestParseCoreProxySettingsReadsAuthAndMixedPort(t *testing.T) {
	cfg := `port: 7890
socks-port: 7891
mixed-port: 7893
allow-lan: true
bind-address: "*"
authentication:
- Clash:sample-pass-9f2c
hosts:
  openwrt.lan: lan
`
	port, user, pass := parseCoreProxySettings(cfg)
	if port != 7893 {
		t.Fatalf("port = %d, want 7893 (mixed-port wins)", port)
	}
	if user != "Clash" || pass != "sample-pass-9f2c" {
		t.Fatalf("auth = %q/%q", user, pass)
	}
}

func TestParseCoreProxySettingsWithoutAuth(t *testing.T) {
	cfg := `port: 7890
mixed-port: 0
rules:
- MATCH,DIRECT
`
	port, user, pass := parseCoreProxySettings(cfg)
	if port != 7890 {
		t.Fatalf("port = %d, want 7890", port)
	}
	if user != "" || pass != "" {
		t.Fatalf("unexpected auth %q/%q", user, pass)
	}
}

func TestParseCoreProxySettingsQuotedAuth(t *testing.T) {
	cfg := `mixed-port: 7893
authentication:
  - "user:pa:ss"
`
	port, user, pass := parseCoreProxySettings(cfg)
	if port != 7893 || user != "user" || pass != "pa:ss" {
		t.Fatalf("got port=%d user=%q pass=%q", port, user, pass)
	}
}

func TestCoreConfigFromCmdline(t *testing.T) {
	cmdline := []byte("/etc/openclash/clash\x00-d\x00/etc/openclash\x00-f\x00/etc/openclash/SpeedPie.yaml\x00")
	if got := coreConfigFromCmdline(cmdline); got != "/etc/openclash/SpeedPie.yaml" {
		t.Fatalf("config = %q", got)
	}
	if got := coreConfigFromCmdline([]byte("/usr/bin/foo\x00-a\x00")); got != "" {
		t.Fatalf("config = %q, want empty", got)
	}
}
