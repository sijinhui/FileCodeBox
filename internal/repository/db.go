package repository

import (
	"encoding/json"
	"filecodebox/pkg/hash"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/sqlitedb"
	"filecodebox/pkg/token"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// InitDB 初始化数据库连接并自动迁移数据表，驱动由显式构建标签选择。
func InitDB(dsn string) (*gorm.DB, error) {
	if dsn == "" {
		dsn = "./data/filecodebox.db"
	}

	// 自动创建数据库父级目录
	dir := filepath.Dir(dsn)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create db directory: %w", err)
	}

	db, err := gorm.Open(sqlitedb.Open(dsn), &gorm.Config{
		Logger:  logger.New(log.Default(), logger.Config{LogLevel: logger.Error, IgnoreRecordNotFoundError: true, ParameterizedQueries: true}),
		NowFunc: func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	// SQLite 使用单写连接；事务在首次写入时取得数据库锁。
	sqlDB.SetMaxOpenConns(1)

	if err := migrateDatabase(db); err != nil {
		sqlDB.Close()
		return nil, err
	}

	// 初始化系统启动时间记录
	if err := initSysStart(db); err != nil {
		sqlDB.Close()
		return nil, err
	}

	// 迁移（含首次升级前的 VACUUM INTO 备份）完成后启用 WAL 日志模式，降低短事务 fsync 开销。
	var journalMode string
	_ = db.Raw("PRAGMA journal_mode=WAL").Scan(&journalMode).Error

	return db, nil
}

func initSysStart(db *gorm.DB) error {
	now := time.Now().UTC().Format(time.RFC3339)
	value, _ := json.Marshal(now)
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}}, DoNothing: true}).
		Create(&model.KeyValue{Key: "sys_start", Value: string(value)}).Error
}

// LoadDynamicConfig 从数据库 key_values 表读取系统动态配置，若不存在则持久化默认配置
func LoadDynamicConfig(db *gorm.DB) (*config.DynamicConfig, error) {
	var kv model.KeyValue
	err := db.Where("key = ?", "settings").First(&kv).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			defaultCfg := config.DefaultDynamicConfig()
			if err := SaveDynamicConfig(db, defaultCfg); err != nil {
				return nil, err
			}
			return defaultCfg, nil
		}
		return nil, err
	}

	cfg := config.DefaultDynamicConfig()
	if err := json.Unmarshal([]byte(kv.Value), cfg); err != nil {
		return nil, fmt.Errorf("failed to parse dynamic settings from db: %w", err)
	}
	if !config.ValidTheme(cfg.ThemesSelect) {
		cfg.ThemesSelect = config.DefaultTheme
	}
	cfg.SiteURL, err = config.NormalizeSiteURL(cfg.SiteURL)
	if err != nil {
		return nil, err
	}
	if normalizedBG, err := config.NormalizeBackgroundURL(cfg.Background); err == nil {
		cfg.Background = normalizedBG
	} else {
		cfg.Background = ""
	}
	if err := cfg.ValidateShareAdjustment(); err != nil {
		return nil, err
	}
	if err := cfg.ValidateDownloadPolicy(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// SaveDynamicConfig 持久化保存系统动态配置到数据库
func SaveDynamicConfig(db *gorm.DB, cfg *config.DynamicConfig) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value"}),
	}).Create(&model.KeyValue{Key: "settings", Value: string(data)})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("settings write affected %d rows", result.RowsAffected)
	}
	return nil
}

// EnsureJWTSecret persists startup security upgrades before the server listens.
func EnsureJWTSecret(db *gorm.DB, cfg *config.DynamicConfig, staticSecret string) error {
	updated := cfg.Clone()
	switch {
	case hash.VerifyPassword("FileCodeBox2023", updated.AdminToken):
		updated.AdminToken = ""
	case updated.AdminToken != "" && !hash.IsPasswordHashed(updated.AdminToken):
		hashed, err := hash.HashPassword(updated.AdminToken)
		if err != nil {
			return err
		}
		updated.AdminToken = hashed
	}
	if token.IsPlaceholderSecret(cfg.JWTSecret) || len(cfg.JWTSecret) < 32 {
		if cfg.JWTSecret == "" && len(staticSecret) >= 32 && !token.IsPlaceholderSecret(staticSecret) {
			updated.JWTSecret = staticSecret
		} else {
			updated.JWTSecret = token.GenerateJWTSecret()
		}
	}
	if updated.JWTSecret == cfg.JWTSecret && updated.AdminToken == cfg.AdminToken {
		return nil
	}
	if err := SaveDynamicConfig(db, &updated); err != nil {
		return fmt.Errorf("persist security settings: %w", err)
	}
	*cfg = updated
	return nil
}
