package gateway

import (
	"testing"

	"homelab-agent/internal/config"
)

func TestWANDownloadSourcesDefaultsAndOverrides(t *testing.T) {
	builtin := wanDownloadSources(config.SpeedTestConfig{})
	if len(builtin) < 2 {
		t.Fatalf("builtin sources = %+v", builtin)
	}
	for i, src := range builtin {
		if src.URL == "" || src.Name == "" || src.UserAgent == "" {
			t.Fatalf("builtin source %d incomplete: %+v", i, src)
		}
	}
	custom := wanDownloadSources(config.SpeedTestConfig{DownloadSources: []config.SpeedTestSource{
		{URL: "https://mirror.example/ubuntu.iso"},
		{Name: "空地址", URL: "   "},
	}})
	if len(custom) != 1 {
		t.Fatalf("custom sources = %+v", custom)
	}
	if custom[0].Name != "mirror.example" || custom[0].UserAgent != wanDownloadUA {
		t.Fatalf("custom source not filled in: %+v", custom[0])
	}
}
