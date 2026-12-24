package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	"net/netip"
	"sort"
	"strconv"
	"strings"

	"filecodebox/internal/config"
	"filecodebox/internal/repository"
	"filecodebox/pkg/hash"
	"filecodebox/pkg/token"

	"gorm.io/gorm"
)

const (
	AdminSessionExpireMin = 24 * 60 * 60
	AdminSessionExpireMax = 365 * 24 * 60 * 60
)

// GetAdminConfig 获取后台展示的系统配置字典（脱敏 admin_token，移除内部 jwt_secret）
func GetAdminConfig(cfgMgr *config.ConfigManager) (map[string]interface{}, error) {
	cfg := cfgMgr.Get()
	cfg.Passkeys = nil
	dataBytes, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}

	var res map[string]interface{}
	if err := json.Unmarshal(dataBytes, &res); err != nil {
		return nil, err
	}

	// 脱敏与内部字段过滤
	res["admin_token"] = ""
	delete(res, "jwt_secret")
	delete(res, "storage_id")
	res["themes_choices"] = config.Themes()
	return res, nil
}

// UpdateAdminConfig 热更新系统配置，并持久化至 key_values 表
func UpdateAdminConfig(db *gorm.DB, cfgMgr *config.ConfigManager, patch map[string]interface{}) error {
	patch = maps.Clone(patch)
	delete(patch, "themes_choices")
	for field, v := range patch {
		if strings.EqualFold(field, "jwt_secret") || strings.EqualFold(field, "storage_id") {
			delete(patch, field)
		}
		if strings.EqualFold(field, "admin_token") && cfgMgr.Get().Passkeys != nil {
			if v != nil && v != "" {
				return fmt.Errorf("无密码模式下禁止设置密码")
			}
			delete(patch, field)
		}
	}

	for _, key := range []string{"enable_chunk", "error_count", "error_minute", "login_count", "login_minute", "max_save_seconds", "onedrive_proxy", "open_upload", "mcp_require_token", "s3_proxy", "server_port", "server_workers", "show_admin_addr", "upload_count", "upload_minute", "upload_size", "webdav_proxy", "chunk_expire_hours"} {
		if v, ok := patch[key]; ok {
			n, err := configInteger(v)
			if err != nil {
				return fmt.Errorf("%s 必须是整数", key)
			}
			patch[key] = n
		}
	}
	if opacity, ok := patch["opacity"].(string); ok {
		n, err := strconv.ParseFloat(opacity, 64)
		if err != nil {
			return fmt.Errorf("opacity 必须为数字")
		}
		patch["opacity"] = n
	}
	if err := validateEndpoints(patch, cfgMgr.Get()); err != nil {
		return err
	}
	adminTokenRaw, hasAdminToken := patch["admin_token"]

	if hasAdminToken {
		adminTokenStr, ok := adminTokenRaw.(string)
		if !ok && adminTokenRaw != nil {
			return fmt.Errorf("admin_token 必须是字符串")
		}
		if hash.VerifyPassword("FileCodeBox2023", adminTokenStr) {
			return fmt.Errorf("请更换默认密码")
		}
		if adminTokenStr == "" {
			delete(patch, "admin_token")
		} else if !hash.IsPasswordHashed(adminTokenStr) {
			hashed, err := hash.HashPassword(adminTokenStr)
			if err != nil {
				return fmt.Errorf("密码哈希计算失败: %w", err)
			}
			patch["admin_token"] = hashed
		}
	}

	if cfgMgr.Get().JWTSecret == "" {
		patch["jwt_secret"] = token.GenerateJWTSecret()
	}

	// 校验 admin_session_expire
	if val, ok := patch["admin_session_expire"]; ok {
		expireInt, err := configInteger(val)
		if err != nil {
			return fmt.Errorf("admin_session_expire 配置值格式错误")
		}
		if expireInt < AdminSessionExpireMin || expireInt > AdminSessionExpireMax || expireInt%AdminSessionExpireMin != 0 {
			return fmt.Errorf("admin_session_expire 必须是 1 到 365 个整天")
		}
		patch["admin_session_expire"] = expireInt
	}

	// 校验 storage_limit
	if val, ok := patch["storage_limit"]; ok {
		limitInt, err := configInteger(val)
		if err != nil {
			return fmt.Errorf("storage_limit 配置值格式错误")
		}
		if limitInt < 0 {
			return fmt.Errorf("storage_limit 不能小于 0")
		}
		patch["storage_limit"] = limitInt
	}

	// 在同一管理器写锁下完成候选校验与持久化；失败不发布内存快照。
	for _, key := range []string{"share_adjustment_enabled", "share_adjustment_max_seconds", "share_adjustment_max_total", "download_timeout_seconds", "download_idle_seconds", "download_rate_bytes", "collection_zip_concurrency", "collection_max_bytes"} {
		if value, ok := patch[key]; ok {
			number, err := configInteger(value)
			if err != nil {
				return fmt.Errorf("%s 必须是整数", key)
			}
			patch[key] = number
		}
	}
	for _, key := range []string{"chunk_parallelism", "chunk_temp_limit"} {
		if value, ok := patch[key]; ok {
			number, err := configInteger(value)
			if err != nil || (key == "chunk_parallelism" && number != 1 && number != 2 && number != 4) ||
				(key == "chunk_temp_limit" && number <= 0) {
				return fmt.Errorf("chunk_parallelism 仅允许 1、2、4，chunk_temp_limit 必须为正整数字节数")
			}
			patch[key] = number
		}
	}
	_, err := cfgMgr.UpdatePersisted(patch, func(_ *config.DynamicConfig, candidate *config.DynamicConfig) error {
		if candidate.StorageLimit < 0 || candidate.UploadSize < 0 || candidate.MaxSaveSeconds < 0 {
			return fmt.Errorf("容量和最长保存时间不能小于 0")
		}
		for _, proxy := range candidate.TrustedProxies {
			if _, err := netip.ParsePrefix(proxy); err != nil {
				if _, err := netip.ParseAddr(proxy); err != nil {
					return fmt.Errorf("trusted_proxies 包含非法 IP 或网段: %s", proxy)
				}
			}
		}
		return repository.SaveDynamicConfig(db, candidate)
	})
	if err != nil {
		return fmt.Errorf("保存系统配置失败: %w", err)
	}

	// 记录审计日志
	var updatedFields []string
	for k := range patch {
		updatedFields = append(updatedFields, k)
	}
	sort.Strings(updatedFields)

	_, _ = RecordAdminActivity(
		db,
		"config.update",
		"config",
		"system",
		"system",
		1,
		map[string]interface{}{"fields": updatedFields},
	)

	return nil
}

// configInteger 接受 JSON 数字和旧客户端的十进制字符串，拒绝小数、溢出和丢失精度的浮点值。
func configInteger(value interface{}) (int64, error) {
	switch value := value.(type) {
	case int:
		return int64(value), nil
	case int64:
		return value, nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || math.Abs(value) > 1<<53 {
			return 0, fmt.Errorf("invalid integer")
		}
		return int64(value), nil
	case json.Number:
		number, ok := new(big.Rat).SetString(value.String())
		if !ok || !number.IsInt() || !number.Num().IsInt64() {
			return 0, fmt.Errorf("invalid integer")
		}
		return number.Num().Int64(), nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	default:
		return 0, fmt.Errorf("invalid integer")
	}
}
