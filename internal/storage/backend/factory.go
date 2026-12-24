package backend

import (
	"encoding/json"
	"filecodebox/internal/storage/opendal"
	"fmt"
	"path/filepath"
	"strings"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"
	"filecodebox/internal/storage/onedrive"
	"filecodebox/internal/storage/s3"
	"filecodebox/internal/storage/webdav"
)

// Snapshot 不保存口令、JWT 或站点配置；每份快照仅包含该存储后端的定位与认证信息。
type Snapshot struct {
	Kind         string                     `json:"kind"`
	Settings     map[string]json.RawMessage `json:"settings"`
	LocalRoot    string                     `json:"local_root,omitempty"`
	TempRoot     string                     `json:"temp_root,omitempty"`
	PythonChunks bool                       `json:"python_chunks,omitempty"`
}

func capture(cfg *config.DynamicConfig, static *config.StaticConfig) (Snapshot, error) {
	kind := strings.ToLower(strings.TrimSpace(cfg.FileStorage))
	var prefix string
	switch kind {
	case "local":
	case "s3":
		prefix = "s3_"
	case "webdav":
		prefix = "webdav_"
	case "onedrive":
		prefix = "onedrive_"
	case "opendal":
		prefix = "opendal_"
	default:
		return Snapshot{}, fmt.Errorf("不支持的存储类型 %q", kind)
	}
	// storage_path 始终是对象前缀，前导 / 按旧前端约定去除，不改变本地根目录。
	cfg.StoragePath = strings.Trim(cfg.StoragePath, "/")
	if cfg.StoragePath != "" {
		if err := storage.ValidatePath(cfg.StoragePath); err != nil {
			return Snapshot{}, fmt.Errorf("storage_path: %w", err)
		}
	}
	cfg.FileStorage = kind
	result := Snapshot{Kind: kind, Settings: make(map[string]json.RawMessage)}
	data, err := json.Marshal(cfg)
	if err != nil {
		return result, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return result, err
	}
	for key, value := range all {
		if (prefix != "" && strings.HasPrefix(key, prefix)) || (kind == "s3" && key == "aws_session_token") {
			result.Settings[key] = value
		}
	}
	if kind == "local" || kind == "onedrive" {
		root, temp := static.Storage.Local.RootPath, static.Storage.Local.TempPath
		if root == "" {
			root = "./data/uploads"
		}
		if temp == "" {
			temp = "./data/temp"
		}
		if kind == "local" {
			result.LocalRoot, err = filepath.Abs(root)
			if err != nil {
				return result, err
			}
		}
		result.TempRoot, err = filepath.Abs(temp)
	}
	return result, err
}

func (s Snapshot) driver() (storage.Driver, error) {
	cfg := config.DefaultDynamicConfig()
	data, err := json.Marshal(s.Settings)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	cfg.FileStorage = s.Kind
	switch s.Kind {
	case "local":
		if s.PythonChunks {
			return local.NewLegacyDriver(s.LocalRoot, s.TempRoot)
		}
		return local.NewDriver(s.LocalRoot, s.TempRoot)
	case "s3":
		return s3.NewDriver(cfg)
	case "webdav":
		return webdav.NewDriver(cfg)
	case "onedrive":
		return onedrive.NewDriver(cfg, s.TempRoot)
	case "opendal":
		driver, err := opendal.NewDriver(s.Settings)
		if err != nil {
			return nil, err
		}
		return driver, nil
	default:
		return nil, fmt.Errorf("不支持的存储类型 %q", s.Kind)
	}
}

// NewDriver 创建独立驱动；应用装配使用 NewManager，保留历史后端快照。
func NewDriver(cfg *config.DynamicConfig, static *config.StaticConfig) (storage.Driver, error) {
	copy := cfg.Clone()
	snapshot, err := capture(&copy, static)
	if err != nil {
		return nil, err
	}
	return snapshot.driver()
}
