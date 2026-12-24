package common

import (
	"filecodebox"
	"filecodebox/internal/api/urls"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
)

// AppVersion 是服务端唯一默认版本号，发布构建可通过 -ldflags "-X filecodebox/internal/api/handler/common.AppVersion=..." 覆盖。
var AppVersion = assets.Version

// BuildPublicConfig 构建对前端公开的系统业务配置字典
func BuildPublicConfig(cfg config.DynamicConfig, basePaths ...string) map[string]interface{} {
	background, _ := config.NormalizeBackgroundURL(cfg.Background)
	return map[string]interface{}{
		"name":               cfg.Name,
		"site_url":           cfg.SiteURL,
		"base_path":          setupBasePath(basePaths),
		"description":        cfg.Description,
		"explain":            cfg.PageExplain,
		"upload_size":        cfg.UploadSize,
		"allowed_file_types": cfg.AllowedFileTypes,
		"expire_style":       cfg.ExpireStyle,
		"enable_chunk":       cfg.EnableChunk,
		"open_upload":        cfg.OpenUpload,
		"notify_title":       cfg.NotifyTitle,
		"notify_content":     cfg.NotifyContent,
		"show_admin_address": cfg.ShowAdminAddr,
		"max_save_seconds":   cfg.MaxSaveSeconds,
		"background":         background,
	}
}

// BuildPublicMeta 构建系统元信息字典
func BuildPublicMeta(cfg config.DynamicConfig, basePaths ...string) map[string]interface{} {
	modes := []string{"proxy"}
	if cfg.FileStorage == "s3" {
		modes = append(modes, "direct")
	}
	return map[string]interface{}{
		"version": AppVersion,
		"api": map[string]string{
			"legacy_config": config.AppPath(setupBasePath(basePaths), "/"),
			"public_config": config.AppPath(setupBasePath(basePaths), "/api/v1/config"),
			"health":        "/health",
		},
		"features": map[string]interface{}{
			"share_adjustment":             cfg.ShareAdjustmentEnabled == 1,
			"share_adjustment_max_seconds": cfg.ShareAdjustmentMaxSeconds,
			"share_adjustment_max_total":   cfg.ShareAdjustmentMaxTotal,
			"private_share_events":         true,
			"share_management":             true,
			"pickup_reservations":          cfg.FileStorage == "local",
			"collections":                  cfg.FileStorage == "local",
			"public_note_max_characters":   service.MaxPublicNoteCharacters,
			"trusted_checksum_algorithm":   "SHA-256",
			"collection_max_files":         service.MaxCollectionFiles,
			"collection_max_bytes":         cfg.CollectionMaxBytes,
			"collection_zip_range":         false,
			"delivery_codes":               cfg.FileStorage == "local",
			"delivery_drivers":             []string{"local"},
			"chunk_protocol_version":       service.UploadProtocolVersion,
			"presign_protocol_version":     service.UploadProtocolVersion,
			"presign_upload_modes":         modes,
			"presign_direct_upload":        cfg.FileStorage == "s3",
			"download_claim_protocol":      1,
			"download_proxy_range_drivers": []string{"local"},
			"chunk_resume_requires_token":  true,
			"chunk_parallel_drivers":       []string{"local"},
			"chunk_parallelism_choices":    []int{1, 2, 4},
			"chunk_upload":                 cfg.EnableChunk == 1,
			"guest_upload":                 cfg.OpenUpload == 1,
			"admin_address_visible":        cfg.ShowAdminAddr == 1,
			"expiration_modes":             cfg.ExpireStyle,
		},
		"limits": map[string]interface{}{
			"download_timeout_seconds":   cfg.DownloadTimeoutSeconds,
			"download_idle_seconds":      cfg.DownloadIdleSeconds,
			"collection_zip_concurrency": cfg.CollectionZipConcurrency,
			"upload_size":                cfg.UploadSize,
			"allowed_file_types":         cfg.AllowedFileTypes,
			"max_save_seconds":           cfg.MaxSaveSeconds,
			"upload_window_minutes":      cfg.UploadMinute,
			"upload_window_count":        cfg.UploadCount,
		},
	}
}

// ConfigHandler 公共配置处理器
type ConfigHandler struct {
	cfgMgr *config.ConfigManager
}

// NewConfigHandler 创建配置处理器实例
func NewConfigHandler(cfgMgr *config.ConfigManager) *ConfigHandler {
	return &ConfigHandler{cfgMgr: cfgMgr}
}

// GetPublicConfig 处理 GET /api/v1/config
func (h *ConfigHandler) GetPublicConfig(c *httpx.Context) {
	cfg := h.cfgMgr.Get()
	c.JSON(200, response.Envelope{
		Code:    200,
		Message: "ok",
		Detail: map[string]interface{}{
			"config": BuildPublicConfig(cfg, urls.BasePath(c)),
			"meta":   BuildPublicMeta(cfg, urls.BasePath(c)),
		},
	})
}

// GetLegacyConfig 处理 POST /
func (h *ConfigHandler) GetLegacyConfig(c *httpx.Context) {
	cfg := h.cfgMgr.Get()
	c.JSON(200, response.Envelope{
		Code:    200,
		Message: "ok",
		Detail:  BuildPublicConfig(cfg, urls.BasePath(c)),
	})
}

// GetRobotsTxt 处理 GET /robots.txt
func (h *ConfigHandler) GetRobotsTxt(c *httpx.Context) {
	cfg := h.cfgMgr.Get()
	c.Data(200, "text/plain; charset=utf-8", []byte(cfg.RobotsText))
}
