package common

import (
	"testing"

	"filecodebox/internal/config"
)

func TestBuildPublicConfigBackground(t *testing.T) {
	cfg := *config.DefaultDynamicConfig()
	if got := BuildPublicConfig(cfg)["background"]; got != "" {
		t.Fatalf("empty background = %#v, want empty string", got)
	}

	cfg.Background = " https://example.com/bg.jpg "
	if got := BuildPublicConfig(cfg)["background"]; got != "https://example.com/bg.jpg" {
		t.Fatalf("valid background = %#v, want normalized URL", got)
	}

	cfg.Background = `https://example.com/bg.jpg");background:red`
	if got := BuildPublicConfig(cfg)["background"]; got != "" {
		t.Fatalf("unsafe background = %#v, want sanitized empty string", got)
	}
}
