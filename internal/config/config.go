package config

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"filecodebox/internal/passkey"

	"gopkg.in/yaml.v3"
)

// StaticConfig 启动静态配置文件 (config.yaml)
type StaticConfig struct {
	Server struct {
		Host     string `yaml:"host"`
		Port     int    `yaml:"port"`
		Mode     string `yaml:"mode"` // debug | release
		BasePath string `yaml:"base_path"`
	} `yaml:"server"`

	Database struct {
		Driver string `yaml:"driver"` // sqlite | mysql
		DSN    string `yaml:"dsn"`
	} `yaml:"database"`

	Storage struct {
		Driver string `yaml:"driver"` // local | s3 | webdav | onedrive
		Local  struct {
			RootPath string `yaml:"root_path"`
			TempPath string `yaml:"temp_path"`
			DataRoot string `yaml:"data_root"`
		} `yaml:"local"`
	} `yaml:"storage"`

	Security struct {
		JWTSecret        string `yaml:"jwt_secret"`
		TokenExpireHours int    `yaml:"token_expire_hours"`
	} `yaml:"security"`

	Logging struct {
		Level    string `yaml:"level"`
		FilePath string `yaml:"file_path"`
	} `yaml:"logging"`
}

// GetLocalRoot 获取 NAS 本地分享根目录 (data/local)
func (s *StaticConfig) GetLocalRoot() string {
	if s.Storage.Local.DataRoot != "" {
		return filepath.Join(s.Storage.Local.DataRoot, "local")
	}
	return "./data/local"
}

// DefaultStaticConfig 默认静态启动配置
func DefaultStaticConfig() *StaticConfig {
	cfg := &StaticConfig{}
	cfg.Server.Host = "0.0.0.0"
	cfg.Server.Port = 12345
	cfg.Server.Mode = "debug"
	cfg.Server.BasePath = "/"

	cfg.Database.Driver = "sqlite"
	cfg.Database.DSN = "./data/filecodebox.db"

	cfg.Storage.Driver = "local"
	cfg.Storage.Local.RootPath = "./data/uploads"
	cfg.Storage.Local.TempPath = "./data/temp"
	cfg.Storage.Local.DataRoot = "./data"

	// 留空时由启动流程生成并持久化随机密钥。
	cfg.Security.JWTSecret = ""
	cfg.Security.TokenExpireHours = 72

	cfg.Logging.Level = "info"
	cfg.Logging.FilePath = "./data/logs/app.log"
	return cfg
}

// LoadStaticConfig 从指定路径加载 yaml 配置，若文件不存在则自动生成默认配置文件
func LoadStaticConfig(path string) (*StaticConfig, error) {
	cfg := DefaultStaticConfig()
	if path == "" {
		path = "configs/config.yaml"
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return nil, err
			}
			out, err := yaml.Marshal(cfg)
			if err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, out, 0600); err != nil {
				return nil, err
			}
			return cfg, nil
		}
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("failed to parse yaml config: %w", err)
	}
	cfg.Server.BasePath, err = NormalizeBasePath(cfg.Server.BasePath)
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// DynamicConfig 动态业务配置结构体，完全对齐 Python 原版 core/settings.py
type DynamicConfig struct {
	// Published accounts are immutable. Only auth handlers may replace a copy.
	Passkeys *passkey.Account `json:"passkeys,omitempty"`

	StorageID          string   `json:"storage_id,omitempty"`
	FileStorage        string   `json:"file_storage"`
	StoragePath        string   `json:"storage_path"`
	StorageLimit       int64    `json:"storage_limit"`
	Name               string   `json:"name"`
	SiteURL            string   `json:"site_url"`
	Description        string   `json:"description"`
	NotifyTitle        string   `json:"notify_title"`
	NotifyContent      string   `json:"notify_content"`
	PageExplain        string   `json:"page_explain"`
	Keywords           string   `json:"keywords"`
	S3AccessKeyID      string   `json:"s3_access_key_id"`
	S3SecretAccessKey  string   `json:"s3_secret_access_key"`
	S3BucketName       string   `json:"s3_bucket_name"`
	S3EndpointURL      string   `json:"s3_endpoint_url"`
	S3RegionName       string   `json:"s3_region_name"`
	S3SignatureVersion string   `json:"s3_signature_version"`
	S3Hostname         string   `json:"s3_hostname"`
	S3AddressingStyle  string   `json:"s3_addressing_style"`
	S3Proxy            int      `json:"s3_proxy"`
	MaxSaveSeconds     int      `json:"max_save_seconds"`
	AwsSessionToken    string   `json:"aws_session_token"`
	OneDriveDomain     string   `json:"onedrive_domain"`
	OneDriveClientID   string   `json:"onedrive_client_id"`
	OneDriveUsername   string   `json:"onedrive_username"`
	OneDrivePassword   string   `json:"onedrive_password"`
	OneDriveRootPath   string   `json:"onedrive_root_path"`
	OneDriveProxy      int      `json:"onedrive_proxy"`
	WebDAVRootPath     string   `json:"webdav_root_path"`
	WebDAVProxy        int      `json:"webdav_proxy"`
	WebDAVURL          string   `json:"webdav_url"`
	WebDAVUsername     string   `json:"webdav_username"`
	WebDAVPassword     string   `json:"webdav_password"`
	AdminToken         string   `json:"admin_token"`
	JWTSecret          string   `json:"jwt_secret"`
	AdminSessionExpire int      `json:"admin_session_expire"`
	OpenUpload         int      `json:"open_upload"`
	UploadSize         int64    `json:"upload_size"`
	AllowedFileTypes   []string `json:"allowed_file_types"`
	ExpireStyle        []string `json:"expire_style"`
	CodeGenerateType   string   `json:"code_generate_type"`
	UploadMinute       int      `json:"upload_minute"`
	UploadCount        int      `json:"upload_count"`
	EnableChunk        int      `json:"enable_chunk"`
	ChunkExpireHours   int      `json:"chunk_expire_hours"`
	ChunkParallelism   int      `json:"chunk_parallelism"`
	ChunkTempLimit     int64    `json:"chunk_temp_limit"`

	ShareAdjustmentEnabled    int `json:"share_adjustment_enabled"`
	ShareAdjustmentMaxSeconds int `json:"share_adjustment_max_seconds"`
	ShareAdjustmentMaxTotal   int `json:"share_adjustment_max_total"`

	DownloadTimeoutSeconds   int   `json:"download_timeout_seconds"`
	DownloadIdleSeconds      int   `json:"download_idle_seconds"`
	DownloadRateBytes        int64 `json:"download_rate_bytes"`
	CollectionZipConcurrency int   `json:"collection_zip_concurrency"`
	CollectionMaxBytes       int64 `json:"collection_max_bytes"`

	ThemesSelect    string   `json:"themes_select"`
	MCPRequireToken int      `json:"mcp_require_token"`
	Opacity         float64  `json:"opacity"`
	Background      string   `json:"background"`
	ErrorMinute     int      `json:"error_minute"`
	ErrorCount      int      `json:"error_count"`
	LoginCount      int      `json:"login_count"`
	LoginMinute     int      `json:"login_minute"`
	ServerWorkers   int      `json:"server_workers"`
	ServerHost      string   `json:"server_host"`
	ServerPort      int      `json:"server_port"`
	ShowAdminAddr   int      `json:"show_admin_addr"`
	RobotsText      string   `json:"robots_text"`
	TrustedProxies  []string `json:"trusted_proxies"`
	// LegacyStorageOptions 保存各 OpenDAL 服务的动态配置。
	LegacyStorageOptions map[string]json.RawMessage `json:"-"`
}

// DefaultDynamicConfig 默认动态业务配置
func DefaultDynamicConfig() *DynamicConfig {
	return &DynamicConfig{
		ThemesSelect:       DefaultTheme,
		FileStorage:        "local",
		StoragePath:        "",
		StorageLimit:       0,
		Name:               "文件快递柜 - FileCodeBox",
		Description:        "开箱即用的文件快传系统",
		NotifyTitle:        "系统通知",
		NotifyContent:      `欢迎使用 FileCodeBox，本程序开源于 <a href="https://github.com/sijinhui/FileCodeBox" target="_blank" rel="noopener noreferrer">GitHub</a>，欢迎 Star 和 Fork。`,
		PageExplain:        "请勿上传或分享违法内容。根据《中华人民共和国网络安全法》、《中华人民共和国刑法》、《中华人民共和国治安管理处罚法》等相关规定。 传播或存储违法、违规内容，会受到相关处罚，严重者将承担刑事责任。本站坚决配合相关部门，确保网络内容的安全，和谐，打造绿色网络环境。",
		Keywords:           "FileCodeBox, 文件快递柜, 口令传送箱, 匿名口令分享文本, 文件",
		S3AccessKeyID:      "",
		S3SecretAccessKey:  "",
		S3BucketName:       "",
		S3EndpointURL:      "",
		S3RegionName:       "auto",
		S3SignatureVersion: "s3v2",
		S3Hostname:         "",
		S3AddressingStyle:  "auto",
		S3Proxy:            0,
		MaxSaveSeconds:     0,
		AwsSessionToken:    "",
		OneDriveDomain:     "",
		OneDriveClientID:   "",
		OneDriveUsername:   "",
		OneDrivePassword:   "",
		OneDriveRootPath:   "filebox_storage",
		OneDriveProxy:      0,
		WebDAVRootPath:     "filebox_storage",
		WebDAVProxy:        0,
		WebDAVURL:          "",
		WebDAVUsername:     "",
		WebDAVPassword:     "",
		AdminToken:         "",
		JWTSecret:          "",
		AdminSessionExpire: 2592000, // 30天
		OpenUpload:         1,
		UploadSize:         10485760, // 10MB
		AllowedFileTypes:   []string{"*"},
		ExpireStyle:        []string{"day", "hour", "minute", "forever", "count"},
		CodeGenerateType:   "secret",
		UploadMinute:       1,
		UploadCount:        10,
		EnableChunk:        0,
		ChunkExpireHours:   24,
		ChunkParallelism:   4,
		ChunkTempLimit:     1 << 30,

		ShareAdjustmentMaxSeconds: 604800,
		ShareAdjustmentMaxTotal:   100,
		DownloadTimeoutSeconds:    7200,
		DownloadIdleSeconds:       300,
		CollectionZipConcurrency:  2,
		CollectionMaxBytes:        10 << 30,

		Opacity:       0.9,
		Background:    "",
		ErrorMinute:   1,
		ErrorCount:    10,
		LoginCount:    5,
		LoginMinute:   15,
		ServerWorkers: 1,
		ServerHost:    "0.0.0.0",
		ServerPort:    12345,
		ShowAdminAddr: 0,
		RobotsText:    "User-agent: *\nDisallow: /",
	}
}

// ConfigManager 线程安全的动态配置管理器
type ConfigManager struct {
	mu        sync.RWMutex
	cfg       atomic.Pointer[DynamicConfig]
	validator func(*DynamicConfig) error
}

// NewConfigManager 创建配置管理器实例
func NewConfigManager(initial *DynamicConfig) *ConfigManager {
	if initial == nil {
		initial = DefaultDynamicConfig()
	}
	copy := initial.Clone()
	m := &ConfigManager{}
	m.cfg.Store(&copy)
	return m
}

// Clone 复制可修改的配置，通行密钥账户按只读快照共享。
func (c DynamicConfig) Clone() DynamicConfig {
	c.AllowedFileTypes = append([]string(nil), c.AllowedFileTypes...)
	c.ExpireStyle = append([]string(nil), c.ExpireStyle...)
	c.TrustedProxies = append([]string(nil), c.TrustedProxies...)
	if c.LegacyStorageOptions != nil {
		options := make(map[string]json.RawMessage, len(c.LegacyStorageOptions))
		for key, value := range c.LegacyStorageOptions {
			options[key] = append(json.RawMessage(nil), value...)
		}
		c.LegacyStorageOptions = options
	}
	return c
}

// Get 获取当前最新配置快照
func (m *ConfigManager) Get() DynamicConfig {
	return m.cfg.Load().Clone()
}

// DownloadRateBytes 无锁读取下载带宽预算（0 表示不限速）。
func (m *ConfigManager) DownloadRateBytes() int64 {
	return m.cfg.Load().DownloadRateBytes
}

// StorageID 无锁读取当前生效的存储后端快照 ID。
func (m *ConfigManager) StorageID() string {
	return m.cfg.Load().StorageID
}

// Update 更新配置并合并字段
func (m *ConfigManager) Update(patch map[string]interface{}) (*DynamicConfig, error) {
	return m.UpdatePersisted(patch, nil)
}

// SetValidator 安装候选配置校验器；该回调不得再次访问管理器。
func (m *ConfigManager) SetValidator(validate func(*DynamicConfig) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.validator = validate
}

// UpdatePersisted 串行合并、校验、持久化，再发布内存快照。
// persist 同时获得旧值，以支持安装向导的一次性初始化检查。
func (m *ConfigManager) UpdatePersisted(patch map[string]interface{}, persist func(previous, candidate *DynamicConfig) error) (*DynamicConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Authentication state can only be changed by a trusted mutation callback.
	for field := range patch {
		if strings.EqualFold(field, "passkeys") || (m.cfg.Load().Passkeys != nil && strings.EqualFold(field, "admin_token")) {
			return nil, fmt.Errorf("禁止通过配置修改认证信息")
		}
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return nil, err
	}
	updated := m.cfg.Load().Clone()
	if err := json.Unmarshal(patchBytes, &updated); err != nil {
		return nil, err
	}
	if !ValidTheme(updated.ThemesSelect) {
		return nil, fmt.Errorf("无效的主题")
	}
	if updated.MCPRequireToken != 0 && updated.MCPRequireToken != 1 {
		return nil, fmt.Errorf("mcp_require_token 必须为 0 或 1")
	}
	updated.SiteURL, err = NormalizeSiteURL(updated.SiteURL)
	if err != nil {
		return nil, err
	}
	updated.Background, err = NormalizeBackgroundURL(updated.Background)
	if err != nil {
		return nil, err
	}
	if err := updated.ValidateShareAdjustment(); err != nil {
		return nil, err
	}
	if err := updated.ValidateDownloadPolicy(); err != nil {
		return nil, err
	}
	if updated.StorageLimit < 0 || updated.UploadSize <= 0 || updated.MaxSaveSeconds < 0 {
		return nil, fmt.Errorf("容量和最长保存时间不能小于 0，且单文件大小上限必须大于 0")
	}
	if updated.ChunkExpireHours <= 0 {
		return nil, fmt.Errorf("chunk_expire_hours 必须大于 0")
	}
	if updated.UploadMinute <= 0 || updated.UploadCount <= 0 ||
		updated.ErrorMinute <= 0 || updated.ErrorCount <= 0 ||
		updated.LoginMinute <= 0 || updated.LoginCount <= 0 {
		return nil, fmt.Errorf("限流时间窗口与次数上限必须大于 0")
	}
	for _, proxy := range updated.TrustedProxies {
		if _, err := netip.ParsePrefix(proxy); err != nil {
			if _, err := netip.ParseAddr(proxy); err != nil {
				return nil, fmt.Errorf("trusted_proxies 包含非法 IP 或网段: %s", proxy)
			}
		}
	}
	if m.validator != nil {
		if err := m.validator(&updated); err != nil {
			return nil, err
		}
	}
	if persist != nil {
		previous := m.cfg.Load().Clone()
		if err := persist(&previous, &updated); err != nil {
			return nil, err
		}
	}
	m.cfg.Store(&updated)
	result := updated.Clone()
	return &result, nil
}

// IsInitialized 判断系统是否已经完成初次安装向导初始化
func (c *DynamicConfig) IsInitialized() bool {
	if c.Passkeys != nil {
		return true
	}
	if c.AdminToken == "" {
		return false
	}
	if c.AdminToken == "FileCodeBox2023" {
		return false
	}
	return true
}
