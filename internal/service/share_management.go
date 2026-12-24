package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"gorm.io/gorm"
)

type managementKey struct{}

var ErrManagementCredential = errors.New("分享管理凭证无效或已过期")

func WithManagementCredential(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, managementKey{}, token)
}

func managementDigest(raw string) (string, error) {
	if !strings.HasPrefix(raw, "m1.") || len(raw) != 67 || strings.ToLower(raw) != raw {
		return "", ErrManagementCredential
	}
	if _, err := hex.DecodeString(raw[3:]); err != nil {
		return "", ErrManagementCredential
	}
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:]), nil
}

func optionalManagementDigest(ctx context.Context) (string, error) {
	raw, _ := ctx.Value(managementKey{}).(string)
	if raw == "" {
		return "", nil
	}
	return managementDigest(raw)
}

func createShareManagement(tx *gorm.DB, file *model.FileCode) error {
	hash := file.ManagementHash
	if file.UploadID != "" {
		var state model.UploadSession
		err := tx.Where("upload_id = ?", file.UploadID).Take(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			hash = state.ManagementHash
		}
	}
	if hash == "" {
		return nil
	}
	return tx.Create(&model.ShareManagement{TokenHash: hash, FileID: file.ID, Code: file.Code,
		Name: file.Prefix + file.Suffix, State: UploadReady, ExpiredAt: file.ExpiredAt,
		ExpiredCount: file.ExpiredCount}).Error
}

func ManagedShare(db *gorm.DB, raw string, configs ...config.DynamicConfig) (*model.ShareManagement, error) {
	hash, err := managementDigest(raw)
	if err != nil {
		return nil, err
	}
	var grant model.ShareManagement
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("token_hash = ?", hash).Take(&grant).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		if grant.RetainUntil != nil && !grant.RetainUntil.After(now) {
			return ErrManagementCredential
		}
		var file model.FileCode
		if err := tx.First(&file, grant.FileID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if len(configs) > 0 {
			grant.Adjustment = shareAdjustmentPolicy(configs[0], &file, &grant, now)
		}
		grant.Code, grant.Name, grant.UsedCount = file.Code, file.Prefix+file.Suffix, file.UsedCount
		grant.ExpiredAt, grant.ExpiredCount = file.ExpiredAt, file.ExpiredCount
		if file.RevokedAt != nil {
			grant.State = "revoked"
			grant.CleanupPending = true
		} else if file.IsExpired(now) {
			grant.State = UploadExpired
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrManagementCredential
	}
	return &grant, err
}

func RevokeManagedShare(ctx context.Context, db *gorm.DB, driver storage.Driver, raw string) (*model.ShareManagement, error) {
	grant, err := ManagedShare(db, raw)
	if err != nil {
		return nil, err
	}
	// The file gate persists revocation before attempting object deletion.
	cleanupErr := removeTrackedFile(ctx, db, driver, grant.FileID, false)
	current, err := ManagedShare(db, raw)
	if err != nil {
		return nil, err
	}
	if cleanupErr != nil && current.State != "revoked" {
		return nil, cleanupErr
	}
	return current, nil
}
