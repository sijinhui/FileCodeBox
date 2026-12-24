package service

import (
	"errors"
	"fmt"
	"time"

	"filecodebox/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrReservationMismatch  = errors.New("上传容量预留信息不一致")
	ErrStorageQuotaExceeded = errors.New("存储空间已达到管理员设置的容量上限")
)

const LocalRefMarker = "local-ref"

// StorageUsage 存储容量使用快照
type StorageUsage struct {
	Limit     int64  `json:"limit"`
	Used      int64  `json:"used"`
	Reserved  int64  `json:"reserved"`
	Available *int64 `json:"available"`
}

// GetStorageUsage 获取当前系统磁盘使用量与预占量
func GetStorageUsage(db *gorm.DB, limit int64) (StorageUsage, error) {
	var usedBytes int64
	var reservedBytes int64

	// 统计非本地穿透引用的物理文件大小总和
	err := db.Model(&model.FileCode{}).
		Where("file_path IS NULL OR file_path != ?", LocalRefMarker).
		Select("COALESCE(SUM(size), 0)").
		Scan(&usedBytes).Error
	if err != nil {
		return StorageUsage{}, err
	}

	// 到期只结束上传许可；对象清理成功或发布提交后才能释放容量。
	err = db.Model(&model.StorageReservation{}).
		Select("COALESCE(SUM(size), 0)").
		Scan(&reservedBytes).Error
	if err != nil {
		return StorageUsage{}, err
	}

	usage := StorageUsage{
		Limit:    limit,
		Used:     usedBytes,
		Reserved: reservedBytes,
	}

	if limit > 0 {
		var avail int64
		if usedBytes < limit && reservedBytes < limit-usedBytes {
			avail = limit - usedBytes - reservedBytes
		}
		usage.Available = &avail
	}

	return usage, nil
}

// lockQuota 先取得 SQLite 写锁，保证后续检查与占位不受其他连接写入干扰。
func lockQuota(tx *gorm.DB, token string) error {
	return tx.Exec("UPDATE storage_reservations SET size = size WHERE token = ?", token).Error
}

// ReserveStorage 在同一事务内检查当前容量并建立或续期预留。
// 不限容量时仍记录预留，管理员启用上限后可正确统计进行中的上传。
func ReserveStorage(db *gorm.DB, token string, size int64, ttlSeconds int, limit int64) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, token); err != nil {
			return err
		}
		return reserveStorage(tx, token, size, ttlSeconds, limit)
	})
}

func reserveStorage(tx *gorm.DB, token string, size int64, ttlSeconds int, limit int64) error {
	if token == "" || size < 0 || limit < 0 || ttlSeconds <= 0 {
		return fmt.Errorf("非法容量预留参数")
	}
	now := time.Now().UTC()
	var existing model.StorageReservation
	err := tx.Where("token = ?", token).Take(&existing).Error
	if err == nil && existing.Size != size {
		return ErrReservationMismatch
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if existing.DeliveryID != nil {
		if err := validateReservedDelivery(tx, &existing); err != nil {
			return err
		}
	}
	if limit > 0 {
		var usedBytes, reservedBytes int64
		if err := tx.Model(&model.FileCode{}).
			Where("file_path IS NULL OR file_path != ?", LocalRefMarker).
			Select("COALESCE(SUM(size), 0)").Scan(&usedBytes).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.StorageReservation{}).
			Where("token != ?", token).
			Select("COALESCE(SUM(size), 0)").Scan(&reservedBytes).Error; err != nil {
			return err
		}
		// 减法检查避免 used + reserved + size 溢出。
		if usedBytes > limit || reservedBytes > limit-usedBytes || size > limit-usedBytes-reservedBytes {
			return ErrStorageQuotaExceeded
		}
	}
	reservation := model.StorageReservation{Token: token, Size: size, ExpiresAt: now.Add(time.Duration(ttlSeconds) * time.Second)}
	if existing.DeliveryDeadline != nil {
		reservation.ExpiresAt = minTime(reservation.ExpiresAt, *existing.DeliveryDeadline)
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "token"}},
		DoUpdates: clause.AssignmentColumns([]string{"expires_at"}),
	}).Create(&reservation).Error
}

// commitReservedFile 将预留、分享记录和上传会话终态在一个事务中提交。
func commitReservedFile(db *gorm.DB, token string, limit int64, file *model.FileCode, finish func(*gorm.DB) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, token); err != nil {
			return err
		}
		if err := reserveStorage(tx, token, file.Size, 300, limit); err != nil {
			return err
		}
		var upload model.UploadSession
		if file.UploadID != "" {
			err := tx.Where("upload_id = ?", file.UploadID).Take(&upload).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			file.CollectionID = upload.CollectionID
		}
		if file.CollectionID != "" {
			if err := requireCollectionUpload(tx, &upload); err != nil {
				return err
			}
			var collection model.Collection
			if err := tx.First(&collection, "id = ?", file.CollectionID).Error; err != nil {
				return err
			}
			file.ExpiredAt, file.ExpiredCount = &collection.UploadExpiresAt, -1
		} else if err := consumeReservedDelivery(tx, token, file); err != nil {
			return err
		}
		if err := bindReservedPickup(tx, file); err != nil {
			return err
		}
		if err := tx.Create(file).Error; err != nil {
			return err
		}
		if file.UploadID != "" {
			if err := tx.Model(&model.PickupReservation{}).Where("upload_id = ?", file.UploadID).Updates(map[string]interface{}{"file_id": file.ID, "state": UploadReady}).Error; err != nil {
				return err
			}
		}
		if err := createShareManagement(tx, file); err != nil {
			return err
		}
		if finish != nil {
			if err := finish(tx); err != nil {
				return err
			}
		}
		if file.CollectionID != "" {
			return tx.Model(&model.StorageReservation{}).Where("token = ?", token).Update("size", 0).Error
		}
		return ReleaseStorage(tx, token)
	})
}

// ReleaseStorage 释放指定 token 的容量预留。
func ReleaseStorage(db *gorm.DB, token string) error {
	return db.Where("token = ?", token).Delete(&model.StorageReservation{}).Error
}
