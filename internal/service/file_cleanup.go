package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"gorm.io/gorm"
)

// CleanupExpiredFile rechecks expiry under the same coordinator as activation.
// A last-use share remains available to its active claims until their fixed
// deadlines, and an already started transfer has a bounded period to finish.
func CleanupExpiredFile(ctx context.Context, db *gorm.DB, driver storage.Driver, fileID uint) error {
	return removeTrackedFile(ctx, db, driver, fileID, true)
}

func removeTrackedFile(ctx context.Context, db *gorm.DB, driver storage.Driver, fileID uint, expiredOnly bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	gate, release := acquireFileGate(db, fileID)
	defer release()
	gate.mu.Lock()
	var file model.FileCode
	remove := false
	terminalState := "revoked"
	if expiredOnly {
		terminalState = UploadExpired
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE file_codes SET used_count = used_count WHERE id = ?", fileID).Error; err != nil {
			return err
		}
		// Deletion needs the text/file distinction, never the text payload.
		if err := tx.Select("id, code, revoked_at, expired_at, expired_count, collection_id, used_count, storage_id, file_path, uuid_file_name, prefix, suffix, CASE WHEN text IS NULL THEN NULL ELSE '' END AS text").First(&file, fileID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		now := time.Now().UTC()
		if expiredOnly && file.RevokedAt == nil {
			collectionExpired := false
			if file.CollectionID != "" {
				var collection model.Collection
				if err := tx.First(&collection, "id = ?", file.CollectionID).Error; err != nil {
					return err
				}
				collectionExpired = collection.State == UploadExpired || (collection.State == UploadReady && collection.ExpiredAt != nil && !collection.ExpiredAt.After(now))
			}
			if !file.IsExpired(now) && !collectionExpired {
				return nil
			}
			if len(gate.readers) > 0 || len(gate.collections) > 0 {
				return ErrDownloadBusy
			}
			if !collectionExpired && (file.ExpiredAt == nil || file.ExpiredAt.After(now)) {
				var protected int64
				if err := tx.Model(&model.DownloadClaim{}).Where("file_id = ? AND activated_at IS NOT NULL AND expires_at > ?", fileID, now).Count(&protected).Error; err != nil {
					return err
				}
				if protected > 0 {
					return ErrDownloadBusy
				}
			}
		}
		if file.RevokedAt == nil {
			if err := tx.Model(&file).Update("revoked_at", now).Error; err != nil {
				return err
			}
			file.RevokedAt = &now
		}
		if err := tx.Model(&model.ShareManagement{}).Where("file_id = ? AND retain_until IS NULL", file.ID).Updates(map[string]interface{}{
			"code": file.Code, "state": terminalState, "used_count": file.UsedCount, "expired_at": file.ExpiredAt, "expired_count": file.ExpiredCount,
			"cleanup_pending": true, "retain_until": now.Add(UploadResultRetention),
		}).Error; err != nil {
			return err
		}
		remove = true
		return nil
	})
	var readers []context.CancelFunc
	if err == nil && remove {
		for _, cancel := range gate.readers {
			readers = append(readers, cancel)
		}
		for _, cancel := range gate.collections {
			readers = append(readers, cancel)
		}
	}
	gate.mu.Unlock()
	if err != nil || !remove {
		return err
	}
	for _, cancel := range readers {
		cancel()
	}
	// Cancel signals reach local descriptors and cloud response streams. A
	// blocked client write also has a deadline set by the HTTP download layer.
	waitCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		gate.mu.Lock()
		active := len(gate.readers) + len(gate.collections)
		gate.mu.Unlock()
		if active == 0 {
			break
		}
		select {
		case <-waitCtx.Done():
			return errors.Join(ErrDownloadBusy, waitCtx.Err())
		case <-ticker.C:
		}
	}
	if file.FilePath != LocalRefMarker && file.Text == nil {
		resolved, err := storage.Resolve(driver, file.StorageID)
		if err != nil {
			return err
		}
		if err := resolved.DeleteFile(waitCtx, storage.StoredFile{StorageID: file.StorageID, FilePath: file.FilePath, UUIDFileName: file.UUIDFileName,
			Code: file.Code, Prefix: file.Prefix, Suffix: file.Suffix}); err != nil {
			return err
		}
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("file_id = ?", file.ID).Delete(&model.DownloadClaim{}).Error; err != nil {
			return err
		}
		if err := tx.Where("key = ?", fmt.Sprintf("%s%d", FileMetadataKeyPrefix, file.ID)).Delete(&model.KeyValue{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ShareManagement{}).Where("file_id = ?", file.ID).Update("cleanup_pending", false).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.PickupReservation{}).Where("file_id = ?", file.ID).Updates(map[string]interface{}{"file_id": 0, "state": terminalState, "retain_until": time.Now().UTC().Add(UploadResultRetention)}).Error; err != nil {
			return err
		}
		return tx.Delete(&file).Error
	})
}
