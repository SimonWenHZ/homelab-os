package config

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultNeutralConfig(t *testing.T) {
	cfg := Load("")
	if cfg.GatewayIP != "" || cfg.LANSubnet != "" || cfg.ModemIP != "" {
		t.Fatalf("default config must have empty IPs, got %+v", cfg)
	}
	if len(cfg.AllowedHosts) != 0 || len(cfg.SpeedHosts) != 0 || len(cfg.PrivateDomains) != 0 {
		t.Fatalf("default config must have empty hosts/domains, got %+v", cfg)
	}
	if len(cfg.APNodes) != 0 || len(cfg.InfraMACs) != 0 || len(cfg.RoomPresence) != 0 || len(cfg.DriveRoots) != 0 {
		t.Fatalf("default config must have empty hardware/room/drive entries")
	}
	if cfg.SpeedNodeDisplayLabel() != DefaultSpeedNodeLabel {
		t.Fatalf("speed label = %q, want %q", cfg.SpeedNodeDisplayLabel(), DefaultSpeedNodeLabel)
	}
	if cfg.RescueAddr() != "127.0.0.1:4443" {
		t.Fatalf("default rescue addr = %q", cfg.RescueAddr())
	}
	if cfg.IsCorrupt() {
		t.Fatal("default config must not be marked corrupt")
	}
	if cfg.PrimaryStorageMount() != "" || cfg.SecondaryStorageMount() != "" ||
		cfg.PrimaryBlockDevice() != "" || cfg.SecondaryBlockDevice() != "" ||
		cfg.HARecorderDBPath() != "" || cfg.HAStorageDir() != "" ||
		cfg.PrimaryProbeTarget() != "" {
		t.Fatalf("default config must have empty storage/HA/probe helpers")
	}
	// Empty AllowedHosts allows ONLY loopback (with or without port) and rejects all other hosts.
	for _, okHost := range []string{"localhost", "localhost:4180", "127.0.0.1", "127.0.0.1:4180", "::1", "[::1]", "[::1]:4180"} {
		if !cfg.IsAllowedHost(okHost) {
			t.Fatalf("loopback host %q should be allowed when AllowedHosts is empty", okHost)
		}
	}
	for _, badHost := range []string{"", "anything.example", "evil.example:8080", "192.168.1.5", "10.0.0.5"} {
		if cfg.IsAllowedHost(badHost) {
			t.Fatalf("non-loopback host %q must be rejected when AllowedHosts is empty", badHost)
		}
	}
	if cfg.IsPrivateDomain("example.invalid") {
		t.Fatal("unconfigured private domains should not match")
	}
	// Missing/neutral site.json trusts ONLY loopback and Tailscale CGNAT (100.64.0.0/10), NOT RFC1918.
	for _, okIP := range []string{"127.0.0.1", "127.255.0.1", "::1", "100.64.0.1", "100.100.100.100", "100.127.255.254"} {
		if !cfg.ContainsLANIP(net.ParseIP(okIP)) {
			t.Fatalf("loopback/Tailscale IP %s should be allowed on neutral config", okIP)
		}
	}
	for _, badIP := range []string{"192.168.1.5", "192.168.10.5", "10.0.0.5", "172.16.0.5", "100.63.255.255", "100.128.0.1", "203.0.113.1"} {
		if cfg.ContainsLANIP(net.ParseIP(badIP)) {
			t.Fatalf("IP %s must NOT match neutral LAN fallback", badIP)
		}
	}
	if cfg.IsLANHostIP(net.ParseIP("192.168.1.5")) || cfg.IsLANHostIP(net.ParseIP("10.0.0.5")) {
		t.Fatal("neutral config must fail closed on IsLANHostIP for RFC1918")
	}
}

func TestLoadMissingAndCorruptFailClosed(t *testing.T) {
	dir := t.TempDir()
	cfg := Load(dir)
	if cfg.IsCorrupt() {
		t.Fatalf("missing site.json should not be marked corrupt: %+v", cfg)
	}
	if cfg.SpeedNodeLabel != DefaultSpeedNodeLabel {
		t.Fatalf("missing file did not return default label: %+v", cfg)
	}
	if !cfg.ContainsLANIP(net.ParseIP("127.0.0.1")) || !cfg.ContainsLANIP(net.ParseIP("100.64.1.2")) {
		t.Fatal("missing site.json should trust loopback and Tailscale CGNAT")
	}
	if cfg.ContainsLANIP(net.ParseIP("192.168.1.5")) || cfg.ContainsLANIP(net.ParseIP("10.0.0.5")) {
		t.Fatal("missing site.json must NOT trust RFC1918")
	}

	// Corrupt JSON must set Corrupt=true and fail closed.
	sitePath := filepath.Join(dir, "site.json")
	if err := os.WriteFile(sitePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg = Load(dir)
	if !cfg.IsCorrupt() || cfg.CorruptReason == "" {
		t.Fatalf("corrupt site.json must set IsCorrupt()=true and CorruptReason, got corrupt=%v reason=%q", cfg.IsCorrupt(), cfg.CorruptReason)
	}
	if cfg.ContainsLANIP(net.ParseIP("192.168.1.5")) || cfg.ContainsLANIP(net.ParseIP("100.64.0.1")) {
		t.Fatal("corrupt site.json must fail closed on ContainsLANIP")
	}
	if cfg.IsAllowedHost("console.example.invalid") {
		t.Fatal("corrupt site.json must reject non-loopback hosts")
	}

	// Unreadable path (directory at site.json) must also set Corrupt=true.
	dir2 := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir2, "site.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg2 := Load(dir2)
	if !cfg2.IsCorrupt() || cfg2.CorruptReason == "" {
		t.Fatalf("unreadable site.json must set IsCorrupt()=true, got corrupt=%v reason=%q", cfg2.IsCorrupt(), cfg2.CorruptReason)
	}
}

const fullSiteConfigFixtureJSON = `{
	"hostName": "Test-Gateway",
	"routerLabel": "Test Router",
	"gatewayIp": "192.0.2.1",
	"lanSubnet": "192.0.2.0/24",
	"modemIp": "198.51.100.2",
	"rescuePort": 5443,
	"allowedHosts": ["console.example.invalid", "192.0.2.1"],
	"speedHosts": ["speed.example.invalid"],
	"privateDomains": ["example.invalid"],
	"protectedDomains": ["console.example.invalid", "ha.example.invalid"],
	"apNodes": [
		{
			"id": "ap-main",
			"name": "Main AP",
			"model": "AP-X1",
			"ip": "192.0.2.2",
			"mac": "02:00:00:00:00:02",
			"sshHost": "192.0.2.2",
			"sshUser": "admin",
			"isMesh": false,
			"location": "Hall",
			"radioMacPrefix": ":00:aa:bb:cc:",
			"uplinkNode": "router",
			"uplinkBand": "wired",
			"uplinkSsid": "ETH1",
			"radios": [
				{"ifname": "wl0", "uplinkNode": "ap-main", "band": "5g", "ssid": "Test5G"},
				{"ifnamePrefix": "wl5", "uplinkNode": "ap-mesh", "band": "5g", "ssid": "MeshBackhaul"}
			]
		},
		{
			"id": "ap-mesh",
			"name": "Mesh AP",
			"model": "AP-M1",
			"mac": "02:00:00:00:00:03",
			"isMesh": true,
			"location": "Studio",
			"radioMacPrefix": ":00:dd:ee:ff:",
			"uplinkNode": "ap-main",
			"uplinkBand": "5g",
			"uplinkSsid": "5G Mesh"
		}
	],
	"infraMacs": ["02:00:00:00:00:04"],
	"infraMacMasks": [["00:ff:ff:ff:ff:00", "00:00:aa:bb:cc:00"]],
	"roomPresence": {
		"Studio": {"roomId": "studio", "roomName": "Studio Room", "order": 2},
		"Studio Bath": {"roomId": "studio-bath", "roomName": "Studio Bath", "order": 1}
	},
	"driveRoots": [
		{"key": "app", "label": "App Volume", "path": "/mnt/app", "filesystem": "ext4", "requireMount": true}
	],
	"storageMounts": {
		"primaryMount": "/mnt/app",
		"secondaryMount": "/mnt/data",
		"overlayMount": "/overlay",
		"primaryBlockDev": "/dev/nvme0n1p4",
		"secondaryBlockDev": "/dev/sda2",
		"overlayBlockDev": "/dev/nvme0n1p3",
		"routerDataDir": "/mnt/app/agent"
	},
	"haRecorderDb": "/mnt/app/ha/home-assistant_v2.db",
	"haStorageDir": "/mnt/app/ha/.storage",
	"probeTargets": {
		"localUrl": "https://192.0.2.1:443",
		"externalHost": "console.example.invalid",
		"extraTcp": ["192.0.2.2:80", "127.0.0.1:9090"],
		"localDns": "127.0.0.1:53",
		"pingHosts": ["198.51.100.53", "203.0.113.53"]
	},
	"speedNodeLabel": "Test Speed Node"
}`

func TestLoadFullSiteConfigAndHelpers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "site.json"), []byte(fullSiteConfigFixtureJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := Load(dir)
	if cfg.HostDisplayName() != "Test-Gateway" || cfg.RouterDisplayName() != "Test Router" {
		t.Fatalf("unexpected names: %q / %q", cfg.HostDisplayName(), cfg.RouterDisplayName())
	}
	if cfg.RescueAddr() != "192.0.2.1:5443" {
		t.Fatalf("rescue addr = %q", cfg.RescueAddr())
	}
	if cfg.LANBroadcastIPv4() != "192.0.2.255" {
		t.Fatalf("broadcast = %q", cfg.LANBroadcastIPv4())
	}
	if !cfg.IsLANHostIP(net.ParseIP("192.0.2.10")) {
		t.Fatal("192.0.2.10 should be usable LAN host")
	}
	for _, bad := range []string{"192.0.2.0", "192.0.2.1", "192.0.2.255", "198.51.100.10"} {
		if cfg.IsLANHostIP(net.ParseIP(bad)) {
			t.Fatalf("%s must not be usable LAN host", bad)
		}
	}
	if !cfg.IsAllowedHost("console.example.invalid") || !cfg.IsAllowedHost("speed.example.invalid") || !cfg.IsAllowedHost("127.0.0.1") {
		t.Fatal("allowed hosts check failed")
	}
	if cfg.IsAllowedHost("evil.example") {
		t.Fatal("unknown host must be rejected when allowedHosts is set")
	}
	if !cfg.IsSpeedHost("speed.example.invalid") || cfg.IsSpeedHost("console.example.invalid") {
		t.Fatal("speed host check failed")
	}
	if !cfg.IsPrivateDomain("sub.example.invalid") || cfg.IsPrivateDomain("other.invalid") {
		t.Fatal("private domain check failed")
	}
	if cfg.PrimaryAPSSHTarget() != "admin@192.0.2.2" {
		t.Fatalf("primary AP SSH target = %q", cfg.PrimaryAPSSHTarget())
	}
	if cfg.PrimaryAPSourceLabel() != "AP-X1 (192.0.2.2) / iwinfo" {
		t.Fatalf("primary AP source label = %q", cfg.PrimaryAPSourceLabel())
	}
	if !cfg.IsInfraMAC("02:00:00:00:00:02") || !cfg.IsInfraMAC("02:00:00:00:00:04") || !cfg.IsInfraMAC("fa:00:aa:bb:cc:99") {
		t.Fatal("infra MAC check failed")
	}
	if cfg.IsInfraMAC("02:11:22:33:44:55") {
		t.Fatal("non-infra MAC matched")
	}
	if !cfg.IsOwnRadioBSSID("aa:00:dd:ee:ff:11(eth)") {
		t.Fatal("own mesh BSSID check failed")
	}
	if ap, ok := cfg.ResolveMeshBackhaulAP("AA:00:DD:EE:FF:11"); !ok || ap.MAC != "02:00:00:00:00:03" {
		t.Fatalf("mesh backhaul resolution failed: %+v %v", ap, ok)
	}
	if u, b, s, ok := cfg.ClassifyRadioIface("wl0"); !ok || u != "ap-main" || b != "5g" || s != "Test5G" {
		t.Fatalf("radio exact match failed: %q %q %q %v", u, b, s, ok)
	}
	if u, b, s, ok := cfg.ClassifyRadioIface("wl51"); !ok || u != "ap-mesh" || b != "5g" || s != "MeshBackhaul" {
		t.Fatalf("radio prefix match failed: %q %q %q %v", u, b, s, ok)
	}
	// Longest key ("Studio Bath") must win over shorter substring ("Studio").
	if id, name, ok := cfg.MatchRoom("Studio Bath Sensor"); !ok || id != "studio-bath" || name != "Studio Bath" {
		t.Fatalf("longest room match failed: %q %q %v", id, name, ok)
	}
	if cfg.RoomOrder("studio-bath") != 1 || cfg.RoomOrder("studio") != 2 || cfg.RoomOrder("unknown") != 99 {
		t.Fatal("room order mismatch")
	}
	targets := cfg.ProbeTargets.TCPTargets()
	if len(targets) != 3 || targets[0] != "192.0.2.1:443" || targets[1] != "192.0.2.2:80" || targets[2] != "127.0.0.1:9090" {
		t.Fatalf("probe targets = %v", targets)
	}
	if cfg.IsCorrupt() {
		t.Fatal("valid site.json must not be marked corrupt")
	}
	if cfg.PrimaryStorageMount() != "/mnt/app" || cfg.SecondaryStorageMount() != "/mnt/data" || cfg.OverlayStorageMount() != "/overlay" {
		t.Fatalf("storage mounts mismatch: %q %q %q", cfg.PrimaryStorageMount(), cfg.SecondaryStorageMount(), cfg.OverlayStorageMount())
	}
	if cfg.PrimaryBlockDevice() != "/dev/nvme0n1p4" || cfg.SecondaryBlockDevice() != "/dev/sda2" || cfg.OverlayBlockDevice() != "/dev/nvme0n1p3" {
		t.Fatalf("block devices mismatch: %q %q %q", cfg.PrimaryBlockDevice(), cfg.SecondaryBlockDevice(), cfg.OverlayBlockDevice())
	}
	if cfg.RouterDataDirPath() != "/mnt/app/agent" {
		t.Fatalf("router data dir = %q", cfg.RouterDataDirPath())
	}
	if cfg.HARecorderDBPath() != "/mnt/app/ha/home-assistant_v2.db" || cfg.HAStorageDir() != "/mnt/app/ha/.storage" {
		t.Fatalf("HA paths mismatch: db=%q storage=%q", cfg.HARecorderDBPath(), cfg.HAStorageDir())
	}
	if cfg.PrimaryProbeTarget() != "198.51.100.53" {
		t.Fatalf("primary probe target = %q, want 198.51.100.53", cfg.PrimaryProbeTarget())
	}
}

func TestProbeTargetsArrayShorthandAndBlockBaseName(t *testing.T) {
	dir := t.TempDir()
	raw := `{"probeTargets": ["198.51.100.9", "203.0.113.9"]}`
	if err := os.WriteFile(filepath.Join(dir, "site.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Load(dir)
	if cfg.IsCorrupt() {
		t.Fatalf("array probeTargets should parse cleanly, got corrupt: %s", cfg.CorruptReason)
	}
	if cfg.PrimaryProbeTarget() != "198.51.100.9" {
		t.Fatalf("primary probe target = %q, want 198.51.100.9", cfg.PrimaryProbeTarget())
	}
	if cfg.ProbeTargets.LocalDNS != "127.0.0.1:53" {
		t.Fatalf("localDns fallback = %q", cfg.ProbeTargets.LocalDNS)
	}

	cases := map[string]string{
		"/dev/nvme0n1p4": "nvme0n1",
		"/dev/nvme0n1":   "nvme0n1",
		"/dev/sda2":      "sda",
		"/dev/sda":       "sda",
		"/dev/mmcblk0p2": "mmcblk0",
		"/dev/vda1":      "vda",
		"":               "",
	}
	for in, want := range cases {
		if got := BlockBaseName(in); got != want {
			t.Fatalf("BlockBaseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNilSiteConfigSafe(t *testing.T) {
	var s *SiteConfig
	if s.IsCorrupt() || s.LANNet() != nil || s.LANBroadcastIPv4() != "" || s.IsPrivateDomain("a.b") || s.IsInfraMAC("02:00:00:00:00:01") {
		t.Fatal("nil receiver returned unexpected non-zero value")
	}
	if s.PrimaryStorageMount() != "" || s.SecondaryStorageMount() != "" || s.PrimaryBlockDevice() != "" ||
		s.SecondaryBlockDevice() != "" || s.HARecorderDBPath() != "" || s.HAStorageDir() != "" || s.PrimaryProbeTarget() != "" {
		t.Fatal("nil receiver storage/HA/probe helpers must return empty string")
	}
	if s.IsAllowedHost("evil.example") || !s.IsAllowedHost("127.0.0.1:4180") {
		t.Fatal("nil receiver IsAllowedHost must allow only loopback")
	}
	if s.RescueAddr() != "127.0.0.1:4443" || s.SpeedNodeDisplayLabel() != DefaultSpeedNodeLabel {
		t.Fatal("nil receiver fallback failed")
	}
}

func TestAPHTTPPasswordBorrowsFromAnotherNode(t *testing.T) {
	site := &SiteConfig{APNodes: []APNode{
		{ID: "ap-living", IP: "192.0.2.10", Provider: "tplink", HTTPPassword: "Shared123"},
		{ID: "ap-bedroom", IP: "192.0.2.11", Provider: "tplink"},
	}}
	if got := site.APHTTPPassword(site.APNodes[0]); got != "Shared123" {
		t.Errorf("primary password = %q", got)
	}
	// A mesh satellite usually shares the primary's password while site.json
	// leaves its own field empty.
	if got := site.APHTTPPassword(site.APNodes[1]); got != "Shared123" {
		t.Errorf("satellite password = %q, want the borrowed one", got)
	}
}

func TestAPHTTPPasswordEmptyWhenNothingConfigured(t *testing.T) {
	site := &SiteConfig{APNodes: []APNode{{ID: "ap", IP: "192.0.2.10"}}}
	if got := site.APHTTPPassword(site.APNodes[0]); got != "" {
		t.Fatalf("password = %q, want empty", got)
	}
	var nilSite *SiteConfig
	if got := nilSite.APHTTPPassword(APNode{}); got != "" {
		t.Fatalf("nil site password = %q, want empty", got)
	}
}

func TestPrimaryAPSourceLabelNamesTheProvider(t *testing.T) {
	ssh := &SiteConfig{APNodes: []APNode{{ID: "ap", Name: "AP1", IP: "192.0.2.10"}}}
	if got := ssh.PrimaryAPSourceLabel(); got != "AP1 (192.0.2.10) / iwinfo" {
		t.Errorf("ssh label = %q", got)
	}
	web := &SiteConfig{APNodes: []APNode{{ID: "ap", Name: "AP1", IP: "192.0.2.10", Provider: "tplink"}}}
	if got := web.PrimaryAPSourceLabel(); got != "AP1 (192.0.2.10) / web UI" {
		t.Errorf("web UI label = %q", got)
	}
}

func TestAPProviderInheritsFromTPLinkPrimary(t *testing.T) {
	site := &SiteConfig{APNodes: []APNode{
		{ID: "ap-main", IP: "192.0.2.10", Provider: "tplink"},
		{ID: "ap-mesh", IP: "192.0.2.11"},
	}}
	if got := site.APProvider(site.APNodes[0]); got != "tplink" {
		t.Errorf("primary provider = %q", got)
	}
	// Mesh satellites are written without a provider; they are the same family.
	if got := site.APProvider(site.APNodes[1]); got != "tplink" {
		t.Errorf("satellite provider = %q, want tplink", got)
	}
	// A non-tplink site must never be silently redirected to the web UI.
	ssh := &SiteConfig{APNodes: []APNode{{ID: "ap", IP: "192.0.2.20"}, {ID: "ap2", IP: "192.0.2.21"}}}
	if got := ssh.APProvider(ssh.APNodes[1]); got != "" {
		t.Errorf("ssh satellite provider = %q, want empty", got)
	}
	var nilSite *SiteConfig
	if got := nilSite.APProvider(APNode{}); got != "" {
		t.Errorf("nil site provider = %q, want empty", got)
	}
}
