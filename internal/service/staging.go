package service

import (
	"context"
	"errors"
	"path"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"gorm.io/gorm"
)

// OfferStagedUpload keeps the browser PUT URL separate from the published
// object. A durable cleanup record outlives the URL, including cancellation,
// confirmation, and a replayed PUT after the first successful confirmation.
func OfferStagedUpload(ctx context.Context, db *gorm.DB, driver storage.Driver, result *PresignStatusResult) error {
	session, err := GetValidPresignSession(ctx, db, result.UploadID, "proxy")
	if err != nil {
		return err
	}
	resolved, err := storage.Resolve(driver, session.StorageID)
	if err != nil {
		return err
	}
	tmp := model.PresignUploadSession{
		StorageID: session.StorageID, UploadID: "tmp-" + session.UploadID, Mode: "staging",
		FileName: session.FileName, FileSize: session.FileSize, SavePath: session.SavePath + ".staging",
		ExpiresAt: session.ExpiresAt.Add(PresignTransferTimeout),
	}
	ttl := time.Until(session.ExpiresAt).Truncate(time.Second)
	if ttl <= 0 {
		return ErrUploadExpired
	}
	link, err := resolved.GeneratePresignedUploadURL(ctx, tmp.SavePath, ttl)
	if err != nil || link == "" {
		return ErrUploadDirectUnavailable
	}
	if err := db.Create(&tmp).Error; err != nil {
		return err
	}
	result.UploadURL = link
	result.Mode = "direct"
	result.DirectUploadSupported = true
	return nil
}

func stagedUpload(db *gorm.DB, id string) (*model.PresignUploadSession, error) {
	tmp, err := loadPresignSession(db, "tmp-"+id)
	if errors.Is(err, ErrSessionNotFound) {
		return nil, ErrUploadDirectUnavailable
	}
	if err != nil {
		return nil, err
	}
	if tmp.Mode != "staging" {
		return nil, ErrUploadDirectUnavailable
	}
	return tmp, nil
}

// Reuse the streaming validation, quota, cancellation and atomic publication
// path. Never promote the object that the browser still has permission to write.
func publishStaged(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, id string) (string, error) {
	tmp, err := stagedUpload(db, id)
	if err != nil {
		return "", err
	}
	session, err := CheckPresignUpload(ctx, db, cfg, id)
	if err != nil {
		return "", err
	}
	if session.StorageID != tmp.StorageID || tmp.SavePath != session.SavePath+".staging" {
		return "", ErrUploadConflict
	}
	resolved, err := storage.Resolve(driver, tmp.StorageID)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithDeadline(ctx, session.ExpiresAt)
	defer cancel()
	file := storage.StoredFile{FilePath: path.Dir(tmp.SavePath), UUIDFileName: path.Base(tmp.SavePath)}
	obj, err := resolved.GetFileResponse(ctx, file)
	if err != nil {
		return "", ErrUploadDirectUnavailable
	}
	defer obj.Close()
	if obj.Stream == nil || obj.ContentSize != session.FileSize {
		return "", ErrUploadSizeMismatch
	}
	code, err := CommitProxyUpload(ctx, db, cfg, driver, session, obj.Stream, obj.ContentSize, obj.MediaType)
	if err == nil {
		// The scheduled cleanup will retry even if a later PUT recreates it.
		_ = resolved.DeleteFile(ctx, file)
	}
	return code, err
}
