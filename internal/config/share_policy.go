package config

import "fmt"

func (c DynamicConfig) ValidateShareAdjustment() error {
	if c.ShareAdjustmentEnabled != 0 && c.ShareAdjustmentEnabled != 1 {
		return fmt.Errorf("share_adjustment_enabled 必须为 0 或 1")
	}
	if c.ShareAdjustmentMaxSeconds < 0 || c.ShareAdjustmentMaxSeconds > 31536000 || c.ShareAdjustmentMaxTotal < 0 || c.ShareAdjustmentMaxTotal > 1000000 {
		return fmt.Errorf("自助调整上限须为有限范围内的非负整数")
	}
	if c.ShareAdjustmentEnabled == 1 && (c.ShareAdjustmentMaxSeconds < 60 || c.ShareAdjustmentMaxTotal < 1) {
		return fmt.Errorf("开启自助调整需要 60–31536000 秒和 1–1000000 次的有限上限")
	}
	return nil
}

// WithSnapshot orders policy-dependent commits against configuration changes.
// The callback must not call back into this manager.
func (m *ConfigManager) WithSnapshot(action func(DynamicConfig) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return action(m.cfg.Load().Clone())
}
