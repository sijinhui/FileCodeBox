package config

import "fmt"

// ValidateDownloadPolicy also runs while loading persisted settings. Missing
// fields inherit defaults; explicit invalid values are never silently enabled.
func (c DynamicConfig) ValidateDownloadPolicy() error {
	if c.DownloadTimeoutSeconds < 1 || c.DownloadTimeoutSeconds > 86400 {
		return fmt.Errorf("download_timeout_seconds 必须为 1–86400 整秒")
	}
	if c.DownloadIdleSeconds < 1 || c.DownloadIdleSeconds > 3600 {
		return fmt.Errorf("download_idle_seconds 必须为 1–3600 整秒")
	}
	if c.DownloadRateBytes != 0 && (c.DownloadRateBytes < 1024 || c.DownloadRateBytes > 1<<40) {
		return fmt.Errorf("download_rate_bytes 必须为 0（关闭）或 1024–1099511627776 整数字节/秒")
	}
	if c.CollectionZipConcurrency < 1 || c.CollectionZipConcurrency > 16 {
		return fmt.Errorf("collection_zip_concurrency 必须为 1–16")
	}
	if c.CollectionMaxBytes < 1 || c.CollectionMaxBytes > 1<<40 {
		return fmt.Errorf("collection_max_bytes 必须为 1–1099511627776 整数字节")
	}
	return nil
}
