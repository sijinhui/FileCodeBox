package backend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Manager struct {
	db      *gorm.DB
	config  *config.ConfigManager
	static  config.StaticConfig
	mu      sync.RWMutex
	drivers map[string]storage.Driver
}

// NewManager 在配置发布前登记并验证驱动，旧记录一直使用已持久化的后端 ID。
func NewManager(db *gorm.DB, cfgMgr *config.ConfigManager, static *config.StaticConfig, initial storage.Driver) (*Manager, error) {
	if manager, ok := initial.(*Manager); ok {
		return manager, nil
	}
	m := &Manager{db: db, config: cfgMgr, static: *static, drivers: make(map[string]storage.Driver)}
	if err := db.AutoMigrate(&model.StorageBackend{}); err != nil {
		return nil, err
	}
	current := cfgMgr.Get()
	oldPrefix := current.StoragePath
	snapshot, err := capture(&current, static)
	if err != nil {
		return nil, err
	}
	id, err := m.register(snapshot, initial)
	if err != nil {
		return nil, err
	}
	legacyID := current.StorageID
	if legacyID == "" {
		legacyID = id
		var unbound int64
		for _, entity := range []interface{}{&model.FileCode{}, &model.UploadChunk{}, &model.PresignUploadSession{}} {
			var count int64
			if err := db.Model(entity).Where("storage_id = '' OR storage_id IS NULL").Count(&count).Error; err != nil {
				return nil, err
			}
			unbound += count
		}
		if unbound > 0 && snapshot.Kind == "local" {
			legacy := snapshot
			var migration repository.SchemaMigration
			if db.Migrator().HasTable(&migration) {
				err := db.Where("name = ?", "go-port-v1").Take(&migration).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, err
				}
			}
			if migration.Origin == "python" {
				var databases []struct{ Name, File string }
				if err := db.Raw("PRAGMA database_list").Scan(&databases).Error; err != nil {
					return nil, err
				}
				for _, database := range databases {
					if database.Name == "main" && database.File != "" {
						legacy.LocalRoot = filepath.Dir(database.File)
					}
				}
				legacy.PythonChunks = true
			} else if oldPrefix != "" {
				// 旧 Go 稳定部署曾把 storage_path 当物理根目录，保留该对象位置。
				legacy.LocalRoot, err = filepath.Abs(oldPrefix)
				if err != nil {
					return nil, err
				}
			}
			legacyID, err = m.register(legacy, nil)
			if err != nil {
				return nil, err
			}
		}
	}
	_, err = cfgMgr.UpdatePersisted(map[string]interface{}{"storage_id": id, "storage_path": current.StoragePath, "file_storage": current.FileStorage},
		func(_ *config.DynamicConfig, candidate *config.DynamicConfig) error {
			return db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("UPDATE key_values SET value = value WHERE key = 'settings'").Error; err != nil {
					return err
				}
				for _, entity := range []interface{}{&model.FileCode{}, &model.UploadChunk{}, &model.PresignUploadSession{}} {
					if err := tx.Model(entity).Where("storage_id = '' OR storage_id IS NULL").Update("storage_id", legacyID).Error; err != nil {
						return err
					}
				}
				return repository.SaveDynamicConfig(tx, candidate)
			})
		})
	if err != nil {
		m.Close()
		return nil, err
	}
	cfgMgr.SetValidator(func(candidate *config.DynamicConfig) error {
		snapshot, err := capture(candidate, &m.static)
		if err != nil {
			return err
		}
		id, err := m.register(snapshot, nil)
		if err != nil {
			return err
		}
		candidate.StorageID = id
		return nil
	})
	return m, nil
}

func (m *Manager) register(snapshot Snapshot, supplied storage.Driver) (string, error) {
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.drivers[id]; exists {
		return id, nil
	}
	driver := supplied
	if driver == nil {
		driver, err = snapshot.driver()
		if err != nil {
			return "", err
		}
	}
	record := model.StorageBackend{ID: id, Kind: snapshot.Kind, Config: string(data)}
	if err := m.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&record).Error; err != nil {
		if closer, ok := driver.(io.Closer); ok {
			_ = closer.Close()
		}
		return "", err
	}
	m.drivers[id] = driver
	return id, nil
}

func (m *Manager) Resolve(id string) (storage.Driver, error) {
	if id == "" {
		id = m.config.StorageID()
	}
	m.mu.RLock()
	driver := m.drivers[id]
	m.mu.RUnlock()
	if driver != nil {
		return driver, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if driver := m.drivers[id]; driver != nil {
		return driver, nil
	}
	var record model.StorageBackend
	if err := m.db.Where("id = ?", id).Take(&record).Error; err != nil {
		return nil, fmt.Errorf("存储后端快照不可用: %w", err)
	}
	var snapshot Snapshot
	if err := json.Unmarshal([]byte(record.Config), &snapshot); err != nil {
		return nil, err
	}
	driver, err := snapshot.driver()
	if err != nil {
		return nil, err
	}
	m.drivers[id] = driver
	return driver, nil
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var errs []error
	for id, driver := range m.drivers {
		if closer, ok := driver.(io.Closer); ok {
			errs = append(errs, closer.Close())
		}
		delete(m.drivers, id)
	}
	return errors.Join(errs...)
}
