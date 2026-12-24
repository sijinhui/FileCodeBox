package service

import (
	"context"
	"errors"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"gorm.io/gorm"
	"time"
)

func CancelCollection(ctx context.Context, db *gorm.DB, driver storage.Driver) (*CollectionStatus, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	initUnlock := lockUpload("collection-init:" + identity)
	current, err := CurrentCollection(ctx, db)
	if errors.Is(err, ErrFileNotFound) && time.Since(issued) < UploadInitWindow {
		now := time.Now().UTC()
		tombstone := model.Collection{ID: "cancel-" + identity[:24], Code: "cancel-" + identity,
			CredentialHash: identity, ManagementHash: "cancel-" + identity, State: UploadCancelled,
			UploadExpiresAt: now, RetainUntil: now.Add(UploadResultRetention)}
		err = db.Create(&tombstone).Error
		if err == nil {
			current = &CollectionStatus{Collection: tombstone, Members: []CollectionMemberStatus{}}
		}
	}
	initUnlock()
	if err != nil {
		return nil, err
	}
	if len(current.Members) == 0 && current.State == UploadCancelled {
		return current, nil
	}
	if current.State == UploadReady {
		return nil, ErrUploadCompleted
	}
	if err := terminateCollection(ctx, db, driver, current.ID, UploadCancelled); err != nil {
		return nil, err
	}
	return CurrentCollection(ctx, db)
}

func ManagedCollection(db *gorm.DB, raw string) (*CollectionStatus, error) {
	hash, err := managementDigest(raw)
	if err != nil {
		return nil, err
	}
	var collection model.Collection
	if err := db.Where("management_hash = ?", hash).Take(&collection).Error; err != nil {
		return nil, ErrManagementCredential
	}
	return collectionStatus(db, &collection, false)
}

func RevokeManagedCollection(ctx context.Context, db *gorm.DB, driver storage.Driver, raw string) (*CollectionStatus, error) {
	collection, err := ManagedCollection(db, raw)
	if err != nil {
		return nil, err
	}
	if err := terminateCollection(ctx, db, driver, collection.ID, "revoked"); err != nil {
		return nil, err
	}
	return ManagedCollection(db, raw)
}

func terminateCollection(ctx context.Context, db *gorm.DB, driver storage.Driver, id, terminal string) error {
	unlock := lockUpload("collection:" + id)
	defer unlock()
	now := time.Now().UTC()
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, "collection:"+id); err != nil {
			return err
		}
		var collection model.Collection
		if err := tx.First(&collection, "id = ?", id).Error; err != nil {
			return err
		}
		if terminal == UploadCancelled && collection.State == UploadReady {
			return ErrUploadCompleted
		}
		var usedCount int
		if err := tx.Model(&model.FileCode{}).Where("collection_id = ?", id).Select("COALESCE(SUM(used_count),0)").Scan(&usedCount).Error; err != nil {
			return err
		}
		if collection.State == UploadExpired {
			usedCount = max(usedCount, collection.UsedCount)
		}
		if collection.State == UploadUploading || collection.State == UploadReady || (terminal == "revoked" && collection.State == UploadExpired) {
			if err := tx.Model(&collection).Updates(map[string]interface{}{"state": terminal, "used_count": usedCount, "cleanup_pending": true, "retain_until": now.Add(UploadResultRetention)}).Error; err != nil {
				return err
			}
			collection.State = terminal
		}
		if err := tx.Model(&model.PickupReservation{}).Where("upload_id = ?", id).Updates(map[string]interface{}{"state": collection.State, "retain_until": now.Add(UploadResultRetention)}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.UploadSession{}).Where("collection_id = ? AND state IN ?", id, []string{UploadUploading, UploadVerifying}).Updates(map[string]interface{}{"state": UploadCancelled, "cleanup_pending": true}).Error; err != nil {
			return err
		}
		// Return all unconsumed delivery slots in the same transaction as revocation.
		return tx.Exec(`UPDATE storage_reservations SET delivery_active=0 WHERE token IN
		 (SELECT kind || ':' || upload_id FROM upload_sessions WHERE collection_id=?)`, id).Error
	})
	if err != nil {
		return err
	}
	return cleanupCollectionObjects(ctx, db, driver, id)
}

func cleanupCollectionObjects(ctx context.Context, db *gorm.DB, driver storage.Driver, id string) error {
	var collection model.Collection
	if err := db.First(&collection, "id = ?", id).Error; err != nil {
		return err
	}
	var members []model.CollectionMember
	if err := db.Where("collection_id = ?", id).Find(&members).Error; err != nil {
		return err
	}
	pending := false
	for _, member := range members {
		var file model.FileCode
		if err := db.Where("upload_id = ? AND collection_id = ?", member.UploadID, id).Take(&file).Error; err == nil {
			var cleanupErr error
			if collection.State == UploadExpired {
				cleanupErr = CleanupExpiredFile(ctx, db, driver, file.ID)
			} else {
				cleanupErr = RemoveStoredFile(ctx, db, driver, &file)
			}
			if cleanupErr != nil {
				pending = true
				continue
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var state model.UploadSession
		if err := db.Where("upload_id = ?", member.UploadID).Take(&state).Error; err == nil {
			var cleanupErr error
			if member.Kind == "chunk" {
				cleanupErr = CleanupChunkUpload(ctx, db, *config.DefaultDynamicConfig(), driver, member.UploadID)
			} else {
				cleanupErr = CleanupPresignUpload(ctx, db, driver, member.UploadID)
			}
			if cleanupErr != nil {
				pending = true
				continue
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := ReleaseStorage(db, member.Kind+":"+member.UploadID); err != nil {
			return err
		}
	}
	return db.Model(&model.Collection{}).Where("id = ?", id).Update("cleanup_pending", pending).Error
}

func CleanupCollections(ctx context.Context, db *gorm.DB, driver storage.Driver) error {
	now := time.Now().UTC()
	var expired []model.Collection
	var firstErr error
	if err := db.Where("cleanup_pending = ? OR (state = ? AND upload_expires_at <= ?) OR (state = ? AND julianday(expired_at) <= julianday(?))", true, UploadUploading, now, UploadReady, now).
		FindInBatches(&expired, 50, func(_ *gorm.DB, _ int) error {
			for _, collection := range expired {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := terminateCollection(ctx, db, driver, collection.ID, UploadExpired); err != nil {
					if firstErr == nil && !errors.Is(err, ErrDownloadBusy) {
						firstErr = err
					}
				}
			}
			return nil
		}).Error; err != nil {
		return err
	}
	txErr := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DELETE FROM collection_members WHERE collection_id IN (SELECT id FROM collections WHERE state NOT IN ('uploading','ready') AND cleanup_pending=0 AND retain_until <= ?)`, now).Error; err != nil {
			return err
		}
		return tx.Where("state NOT IN ? AND cleanup_pending = ? AND retain_until <= ?", []string{UploadUploading, UploadReady}, false, now).Delete(&model.Collection{}).Error
	})
	return errors.Join(firstErr, txErr)
}
