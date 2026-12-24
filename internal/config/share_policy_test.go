package config

import "testing"

func TestShareAdjustmentRequiresFiniteLimits(t *testing.T) {
	manager := NewConfigManager(DefaultDynamicConfig())
	if manager.Get().ShareAdjustmentEnabled != 0 {
		t.Fatal("default self adjustment enabled")
	}
	for _, patch := range []map[string]interface{}{
		{"share_adjustment_enabled": 2},
		{"share_adjustment_enabled": 1, "share_adjustment_max_seconds": 0},
		{"share_adjustment_enabled": 1, "share_adjustment_max_total": 0},
		{"share_adjustment_max_seconds": 31536001},
		{"share_adjustment_max_total": 1000001},
		{"share_adjustment_max_total": -1},
		{"share_adjustment_max_total": 1.5},
	} {
		if _, err := manager.Update(patch); err == nil {
			t.Fatalf("accepted invalid policy: %v", patch)
		}
		if manager.Get().ShareAdjustmentEnabled != 0 {
			t.Fatal("failed update changed live settings")
		}
	}
	if _, err := manager.Update(map[string]interface{}{"share_adjustment_enabled": 1, "share_adjustment_max_seconds": 60, "share_adjustment_max_total": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Update(map[string]interface{}{"share_adjustment_enabled": 0, "share_adjustment_max_seconds": 0, "share_adjustment_max_total": 0}); err != nil {
		t.Fatal(err)
	}
}
