package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/pkg/validator"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func createDeliveryTextShare(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, text string, expireValue int, expireStyle string) (string, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return "", err
	}
	managementHash, err := optionalManagementDigest(ctx)
	if err != nil {
		return "", err
	}
	params, _ := json.Marshal([]interface{}{text, expireValue, expireStyle})
	digest := sha256.Sum256(params)
	if managementHash != "" {
		params = append(params, []byte(managementHash)...)
		digest = sha256.Sum256(params)
	}
	initHash := hex.EncodeToString(digest[:])
	unlock := lockUpload("init:" + identity)
	defer unlock()
	var previous model.UploadSession
	err = db.Where("credential_hash = ?", identity).Take(&previous).Error
	if err == nil {
		if previous.Kind == "text" && previous.InitHash == "" && previous.State == UploadCancelled {
			return "", ErrUploadCancelled
		}
		if previous.Kind != "text" || previous.InitHash != initHash {
			return "", ErrUploadConflict
		}
		if err := requireDeliverySession(ctx, db, &previous); err != nil {
			return "", err
		}
		if !previous.RetainUntil.After(time.Now().UTC()) {
			return "", ErrUploadExpired
		}
		if previous.State == UploadReady {
			return previous.ResultCode, nil
		}
		return "", ErrUploadCancelled
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	now := time.Now().UTC()
	if now.Sub(issued) >= UploadInitWindow {
		return "", ErrUploadExpired
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return "", err
	}
	if expireValue <= 0 || !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
		return "", ErrUploadExpiryPolicy
	}
	deadline := now.Add(5 * time.Minute)
	state := model.UploadSession{ManagementHash: managementHash, UploadID: strings.ReplaceAll(uuid.NewString(), "-", ""), Kind: "text",
		CredentialHash: identity, InitHash: initHash, State: UploadUploading, IdleExpiresAt: deadline,
		AbsoluteExpiresAt: deadline, RetainUntil: deadline.Add(UploadResultRetention)}
	if err := bindDeliverySession(ctx, db, cfg, &state); err != nil {
		return "", err
	}
	var code string
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		reservation := "text:" + state.UploadID
		if err := lockQuota(tx, reservation); err != nil {
			return err
		}
		if err := reserveUploadStorage(ctx, tx, reservation, int64(len(text)), 300, cfg.StorageLimit, &state); err != nil {
			return err
		}
		file, err := textShareFile(tx, cfg, text, expireValue, expireStyle)
		if err != nil {
			return err
		}
		file.UploadID = state.UploadID
		if err := tx.Create(&state).Error; err != nil {
			return err
		}
		if err := commitReservedFile(tx, reservation, cfg.StorageLimit, file, func(commit *gorm.DB) error {
			now := time.Now().UTC()
			result := commit.Model(&state).Where("state = ? AND absolute_expires_at > ?", UploadUploading, now).
				Updates(map[string]interface{}{"state": UploadReady, "result_code": file.Code, "result_name": "Text.txt",
					"result_expired_at": file.ExpiredAt, "result_expired_count": file.ExpiredCount,
					"retain_until": now.Add(UploadResultRetention)})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrUploadExpired
			}
			return nil
		}); err != nil {
			return err
		}
		code = file.Code
		return nil
	})
	if err != nil {
		return "", err
	}
	notifyUploadPublished(ctx)
	return code, nil
}

func textShareFile(db *gorm.DB, cfg config.DynamicConfig, text string, expireValue int, expireStyle string) (*model.FileCode, error) {
	expires, remaining, used, code, err := GetExpireInfo(db, expireValue, expireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType)
	if err != nil {
		return nil, err
	}
	return &model.FileCode{Code: code, Text: &text, Prefix: "Text", Suffix: ".txt", UUIDFileName: "Text.txt",
		Size: int64(len(text)), ExpiredAt: expires, ExpiredCount: remaining, UsedCount: used}, nil
}

// Text is published in one transaction; capability-only status/cancel also
// covers a lost response or cancellation before that transaction arrives.
func CurrentTextUpload(ctx context.Context, db *gorm.DB, cancel bool) (*UploadStatusResult, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	unlock := lockUpload("init:" + identity)
	defer unlock()
	var state model.UploadSession
	err = db.Where("credential_hash = ?", identity).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		now := time.Now().UTC()
		if now.Sub(issued) >= UploadInitWindow {
			return nil, ErrUploadExpired
		}
		if !cancel {
			return nil, ErrSessionNotFound
		}
		state = model.UploadSession{UploadID: strings.ReplaceAll(uuid.NewString(), "-", ""), Kind: "text", CredentialHash: identity,
			State: UploadCancelled, IdleExpiresAt: now, AbsoluteExpiresAt: now, RetainUntil: now.Add(UploadResultRetention)}
		err = db.Create(&state).Error
	}
	if err != nil {
		return nil, err
	}
	if state.Kind != "text" {
		return nil, ErrUploadCredential
	}
	if !state.RetainUntil.After(time.Now().UTC()) {
		return nil, ErrUploadExpired
	}
	if cancel && state.State == UploadReady {
		return nil, ErrUploadCompleted
	}
	return &UploadStatusResult{ProtocolVersion: UploadProtocolVersion, UploadID: state.UploadID, State: state.State,
		Code: state.ResultCode, Name: state.ResultName, ExpiredAt: state.ResultExpiredAt, ExpiredCount: state.ResultExpiredCount,
		RetainUntil: state.RetainUntil, IdleExpiresAt: state.IdleExpiresAt, AbsoluteExpiresAt: state.AbsoluteExpiresAt}, nil
}
