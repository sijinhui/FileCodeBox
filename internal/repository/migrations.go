package repository

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"

	"gorm.io/gorm"
)

const portSchemaVersion = "go-port-v1"
const utcSchemaVersion = "utc-timestamps-v1"
const uploadSchemaVersion = "upload-capabilities-v2"
const claimSchemaVersion = "download-claims-v1"
const chunkConcurrencySchemaVersion = "chunk-concurrency-v1"
const deliverySchemaVersion = "delivery-codes-v1"
const managementSchemaVersion = "share-management-v1"
const pickupSchemaVersion = "pickup-reservations-v1"
const collectionSchemaVersion = "collections-v1"
const publicationMetadataSchemaVersion = "publication-metadata-v1"
const shareAdjustmentSchemaVersion = "share-adjustment-v1"
const shareEventsSchemaVersion = "share-events-v1"
const deliveryBatchSchemaVersion = "delivery-batches-v1"
const deliveryFilePolicySchemaVersion = "delivery-file-policy-v1"

type SchemaMigration struct {
	Name       string `gorm:"primaryKey"`
	Origin     string
	BackupPath string
	AppliedAt  time.Time
}

var legacyTables = [][2]string{
	{"filecodes", "file_codes"}, {"keyvalue", "key_values"}, {"uploadchunk", "upload_chunks"},
	{"presignuploadsession", "presign_upload_sessions"}, {"storagereservation", "storage_reservations"},
}

// migrateDatabase 先保存一致性备份，再在事务中复制旧表、升级结构和规范化时间。
// Python 表保留原样。已有真实 Go 数据与 Python 数据同时存在时拒绝自动合并。
func migrateDatabase(db *gorm.DB) error {
	ported, err := migrationApplied(db, portSchemaVersion)
	if err != nil {
		return err
	}
	utc, err := migrationApplied(db, utcSchemaVersion)
	if err != nil {
		return err
	}
	uploads, err := migrationApplied(db, uploadSchemaVersion)
	if err != nil {
		return err
	}
	claims, err := migrationApplied(db, claimSchemaVersion)
	if err != nil {
		return err
	}
	concurrency, err := migrationApplied(db, chunkConcurrencySchemaVersion)
	if err != nil {
		return err
	}
	delivery, err := migrationApplied(db, deliverySchemaVersion)
	if err != nil {
		return err
	}
	management, err := migrationApplied(db, managementSchemaVersion)
	if err != nil {
		return err
	}
	pickups, err := migrationApplied(db, pickupSchemaVersion)
	if err != nil {
		return err
	}
	collections, err := migrationApplied(db, collectionSchemaVersion)
	if err != nil {
		return err
	}
	publicationMetadata, err := migrationApplied(db, publicationMetadataSchemaVersion)
	if err != nil {
		return err
	}
	adjustment, err := migrationApplied(db, shareAdjustmentSchemaVersion)
	if err != nil {
		return err
	}
	events, err := migrationApplied(db, shareEventsSchemaVersion)
	if err != nil {
		return err
	}
	batches, err := migrationApplied(db, deliveryBatchSchemaVersion)
	if err != nil {
		return err
	}
	filePolicy, err := migrationApplied(db, deliveryFilePolicySchemaVersion)
	if err != nil {
		return err
	}
	legacy := false
	existing := false
	for _, tables := range legacyTables {
		legacy = legacy || db.Migrator().HasTable(tables[0])
		existing = existing || db.Migrator().HasTable(tables[1])
	}
	if legacy && !ported {
		if err := checkLegacyDestination(db); err != nil {
			return err
		}
	}
	backup := ""
	if (!ported || !utc || !uploads || !claims || !concurrency || !delivery || !management || !pickups || !collections || !publicationMetadata || !adjustment || !events || !batches || !filePolicy) && (legacy || existing) {
		backup, err = backupDatabase(db)
		if err != nil {
			return fmt.Errorf("创建迁移前备份失败，未修改数据库: %w", err)
		}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		// 首个 SQL 取得 SQLite 写锁；并发启动的进程等待后重新读取迁移版本。
		if err := tx.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations
			(name TEXT PRIMARY KEY, origin TEXT, backup_path TEXT, applied_at DATETIME)`).Error; err != nil {
			return err
		}
		if err := tx.Exec("UPDATE schema_migrations SET origin = origin WHERE 0").Error; err != nil {
			return err
		}
		ported, err := migrationApplied(tx, portSchemaVersion)
		if err != nil {
			return err
		}
		utc, err := migrationApplied(tx, utcSchemaVersion)
		if err != nil {
			return err
		}
		uploads, err := migrationApplied(tx, uploadSchemaVersion)
		if err != nil {
			return err
		}
		claims, err := migrationApplied(tx, claimSchemaVersion)
		if err != nil {
			return err
		}
		concurrency, err := migrationApplied(tx, chunkConcurrencySchemaVersion)
		if err != nil {
			return err
		}
		delivery, err := migrationApplied(tx, deliverySchemaVersion)
		if err != nil {
			return err
		}
		management, err := migrationApplied(tx, managementSchemaVersion)
		if err != nil {
			return err
		}
		if legacy && !ported {
			if err := checkLegacyDestination(tx); err != nil {
				return err
			}
		}
		if err := dropPickupRegistry(tx); err != nil {
			return err
		}
		if err := tx.AutoMigrate(&SchemaMigration{}, &model.FileCode{}, &model.UploadChunk{}, &model.KeyValue{},
			&model.PresignUploadSession{}, &model.StorageReservation{}, &model.StorageBackend{}, &model.UploadSession{}, &model.DownloadClaim{}, &model.DeliveryCode{}, &model.ShareManagement{}, &model.PickupReservation{}, &model.Collection{}, &model.CollectionMember{}, &model.ShareEvent{}, &model.DeliveryBatch{}); err != nil {
			return err
		}
		origin := "go"
		if !ported {
			if legacy {
				origin = "python"
				// checkLegacyDestination 已确认这些仅为未初始化的默认值。
				if err := tx.Where("1 = 1").Delete(&model.KeyValue{}).Error; err != nil {
					return err
				}
				for _, tables := range legacyTables {
					if tx.Migrator().HasTable(tables[0]) {
						if err := copyLegacyTable(tx, tables[0], tables[1]); err != nil {
							return err
						}
					}
				}
			}
			if err := normalizeLegacySettings(tx); err != nil {
				return err
			}
			if err := tx.Create(&SchemaMigration{Name: portSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		} else {
			var migration SchemaMigration
			if err := tx.First(&migration, "name = ?", portSchemaVersion).Error; err != nil {
				return err
			}
			origin = migration.Origin
		}
		if !utc {
			location := time.UTC
			if origin == "python" {
				location = time.FixedZone("CST", 8*3600)
			}
			for table, columns := range map[string][]string{
				"file_codes": {"created_at", "expired_at"}, "key_values": {"created_at"},
				"upload_chunks": {"created_at", "expires_at"}, "presign_upload_sessions": {"created_at", "expires_at"},
				"storage_reservations": {"expires_at"},
			} {
				if err := normalizeTimes(tx, table, columns, location); err != nil {
					return err
				}
			}
			if err := tx.Create(&SchemaMigration{Name: utcSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if !uploads {
			// Previous cleanup could discard a lease before its objects. Restore
			// missing reservations from their authoritative cleanup metadata.
			// Do not mint capabilities for old sessions: their owner is unknown.
			for _, statement := range []string{
				`INSERT INTO storage_reservations(token,size,expires_at)
				 SELECT 'chunk:' || u.upload_id, u.file_size, COALESCE(u.expires_at,u.created_at)
				 FROM upload_chunks u WHERE u.chunk_index = -1 AND u.completed = 0
				 AND NOT EXISTS (SELECT 1 FROM file_codes f WHERE f.upload_id = u.upload_id)
				 ON CONFLICT(token) DO NOTHING`,
				`INSERT INTO storage_reservations(token,size,expires_at)
				 SELECT 'presign:' || u.upload_id, u.file_size, u.expires_at
				 FROM presign_upload_sessions u
				 WHERE NOT EXISTS (SELECT 1 FROM file_codes f WHERE f.upload_id = u.upload_id)
				 ON CONFLICT(token) DO NOTHING`,
			} {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			if err := tx.Create(&SchemaMigration{Name: uploadSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if !claims {
			if err := tx.Create(&SchemaMigration{Name: claimSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if !concurrency {
			var invalid int64
			if err := tx.Model(&model.UploadChunk{}).Where("chunk_index = -1 AND (file_size < 0 OR file_size > 4611686018427387903)").Count(&invalid).Error; err != nil {
				return err
			}
			if invalid != 0 {
				return errors.New("旧分片会话大小非法，无法恢复暂存空间预留")
			}
			// Old sessions keep serial negotiation. Count legacy metadata too;
			// capability records must never be fabricated during migration.
			if err := tx.Exec(`UPDATE upload_chunks SET temp_reserved_bytes =
				CASE WHEN completed = 1 THEN file_size ELSE file_size * 2 END
				WHERE chunk_index = -1`).Error; err != nil {
				return err
			}
			if err := tx.Create(&SchemaMigration{Name: chunkConcurrencySchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if collections, err := migrationApplied(tx, collectionSchemaVersion); err != nil {
			return err
		} else if !collections {
			if err := tx.Create(&SchemaMigration{Name: collectionSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if err := InstallPickupRegistry(tx); err != nil {
			return err
		}
		if applied, err := migrationApplied(tx, publicationMetadataSchemaVersion); err != nil {
			return err
		} else if !applied {
			if err := tx.Create(&SchemaMigration{Name: publicationMetadataSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if applied, err := migrationApplied(tx, shareAdjustmentSchemaVersion); err != nil {
			return err
		} else if !applied {
			if err := preserveExistingShareRestrictions(tx); err != nil {
				return err
			}
			if err := tx.Create(&SchemaMigration{Name: shareAdjustmentSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if applied, err := migrationApplied(tx, shareEventsSchemaVersion); err != nil {
			return err
		} else if !applied {
			if err := tx.Create(&SchemaMigration{Name: shareEventsSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if applied, err := migrationApplied(tx, deliveryBatchSchemaVersion); err != nil {
			return err
		} else if !applied {
			if err := tx.Create(&SchemaMigration{Name: deliveryBatchSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if applied, err := migrationApplied(tx, deliveryFilePolicySchemaVersion); err != nil {
			return err
		} else if !applied {
			// No old initialization limits can be reconstructed reliably. Keep
			// snapshots empty; old unfinished delivery files must be restarted.
			if err := tx.Create(&SchemaMigration{Name: deliveryFilePolicySchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if pickups, err := migrationApplied(tx, pickupSchemaVersion); err != nil {
			return err
		} else if !pickups {
			if err := tx.Create(&SchemaMigration{Name: pickupSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if !management {
			if err := tx.Create(&SchemaMigration{Name: managementSchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		if !delivery {
			// Old files and upload sessions remain unassociated; never fabricate
			// delivery ownership or a secret for pre-upgrade data.
			if err := tx.Create(&SchemaMigration{Name: deliverySchemaVersion, Origin: origin, BackupPath: backup, AppliedAt: time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("数据库迁移已回滚（备份 %s）: %w", backup, err)
	}
	return nil
}

func migrationApplied(db *gorm.DB, name string) (bool, error) {
	if !db.Migrator().HasTable(&SchemaMigration{}) {
		return false, nil
	}
	var count int64
	err := db.Model(&SchemaMigration{}).Where("name = ?", name).Count(&count).Error
	return count > 0, err
}

func checkLegacyDestination(db *gorm.DB) error {
	for _, tables := range legacyTables {
		if tables[1] == "key_values" || !db.Migrator().HasTable(tables[1]) {
			continue
		}
		var count int64
		if err := db.Table(tables[1]).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("Python 与 Go 表同时包含业务数据（%s），请先离线核对迁移来源", tables[1])
		}
	}
	if !db.Migrator().HasTable("key_values") {
		return nil
	}
	var values []model.KeyValue
	if err := db.Find(&values).Error; err != nil {
		return err
	}
	for _, value := range values {
		switch value.Key {
		case "sys_start":
		case "settings":
			cfg := config.DefaultDynamicConfig()
			if err := json.Unmarshal([]byte(value.Value), cfg); err != nil {
				return err
			}
			if cfg.IsInitialized() {
				return errors.New("Python 与 Go 配置同时存在，拒绝覆盖已初始化的 Go 配置")
			}
			cfg.JWTSecret = ""
			cfg.AdminToken = ""
			if !reflect.DeepEqual(cfg, config.DefaultDynamicConfig()) {
				return errors.New("Go 配置已有自定义值，拒绝自动覆盖")
			}
		default:
			return fmt.Errorf("Go 表包含配置数据 %q，拒绝自动覆盖", value.Key)
		}
	}
	return nil
}

func backupDatabase(db *gorm.DB) (string, error) {
	var databases []struct{ Name, File string }
	if err := db.Raw("PRAGMA database_list").Scan(&databases).Error; err != nil {
		return "", err
	}
	for _, database := range databases {
		if database.Name != "main" || database.File == "" {
			continue
		}
		backup := database.File + ".before-go-" + time.Now().UTC().Format("20060102T150405.000000000Z") + ".sqlite"
		file, err := os.OpenFile(backup, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		if err := file.Close(); err != nil {
			return "", err
		}
		if err := db.Exec("VACUUM main INTO ?", backup).Error; err != nil {
			return "", err
		}
		if err := os.Chmod(backup, 0600); err != nil {
			return "", err
		}
		return backup, nil
	}
	return "in-memory database", nil
}

func copyLegacyTable(tx *gorm.DB, source, destination string) error {
	sourceColumns, err := tx.Migrator().ColumnTypes(source)
	if err != nil {
		return err
	}
	destinationColumns, err := tx.Migrator().ColumnTypes(destination)
	if err != nil {
		return err
	}
	available := make(map[string]bool)
	for _, column := range sourceColumns {
		available[column.Name()] = true
	}
	var columns []string
	for _, column := range destinationColumns {
		if available[column.Name()] {
			columns = append(columns, `"`+column.Name()+`"`)
		}
	}
	if len(columns) == 0 {
		return fmt.Errorf("旧表 %s 没有可迁移字段", source)
	}
	names := strings.Join(columns, ",")
	return tx.Exec(fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s", destination, names, names, source)).Error
}

func normalizeLegacySettings(tx *gorm.DB) error {
	var settings model.KeyValue
	err := tx.Where("key = ?", "settings").Take(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(settings.Value), &values); err != nil {
		return err
	}
	renamed := map[string]string{"adminSessionExpire": "admin_session_expire", "enableChunk": "enable_chunk", "errorCount": "error_count",
		"errorMinute": "error_minute", "expireStyle": "expire_style", "loginCount": "login_count", "loginMinute": "login_minute",
		"openUpload": "open_upload", "robotsText": "robots_text", "serverHost": "server_host", "serverPort": "server_port",
		"serverWorkers": "server_workers", "showAdminAddr": "show_admin_addr", "storageLimit": "storage_limit",
		"themesSelect": "themes_select", "trustedProxies": "trusted_proxies", "uploadCount": "upload_count", "uploadMinute": "upload_minute", "uploadSize": "upload_size"}
	for old, current := range renamed {
		if value, ok := values[old]; ok {
			if _, exists := values[current]; !exists {
				values[current] = value
			}
			delete(values, old)
		}
	}
	var proxyText string
	if raw, ok := values["trusted_proxies"]; ok && json.Unmarshal(raw, &proxyText) == nil {
		proxies := []string{}
		for _, proxy := range strings.Split(proxyText, ",") {
			if value := strings.TrimSpace(proxy); value != "" {
				proxies = append(proxies, value)
			}
		}
		values["trusted_proxies"], _ = json.Marshal(proxies)
	}
	data, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return tx.Model(&settings).Update("value", string(data)).Error
}

func normalizeTimes(tx *gorm.DB, table string, columns []string, naiveLocation *time.Location) error {
	for _, column := range columns {
		var after uint
		for {
			var rows []struct {
				ID       uint
				RawValue string
			}
			query := fmt.Sprintf("SELECT id, CAST(%s AS TEXT) AS raw_value FROM %s WHERE id > ? AND %s IS NOT NULL ORDER BY id LIMIT 200", column, table, column)
			if err := tx.Raw(query, after).Scan(&rows).Error; err != nil {
				return err
			}
			if len(rows) == 0 {
				break
			}
			for _, row := range rows {
				parsed, err := parseStoredTime(row.RawValue, naiveLocation)
				if err != nil {
					return fmt.Errorf("%s.%s id=%d 时间格式无法迁移: %w", table, column, row.ID, err)
				}
				if err := tx.Exec(fmt.Sprintf("UPDATE %s SET %s = ? WHERE id = ?", table, column), parsed.UTC(), row.ID).Error; err != nil {
					return err
				}
				after = row.ID
			}
		}
	}
	return nil
}

func parseStoredTime(value string, naiveLocation *time.Location) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999 -0700 MST", "2006-01-02 15:04:05.999999999-0700"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02"} {
		if parsed, err := time.ParseInLocation(layout, value, naiveLocation); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, errors.New("不支持的时间格式")
}
