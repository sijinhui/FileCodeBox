package task

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"filecodebox/internal/api/middleware"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"

	"gorm.io/gorm"
)

// PruneEmptyDirectories 递归自底向上清理空文件夹
func PruneEmptyDirectories(dirPath string) {
	if dirPath == "" {
		return
	}
	cleanPath, err := filepath.Abs(dirPath)
	if err != nil {
		return
	}

	var pruneHelper func(path string, isRoot bool) bool
	pruneHelper = func(path string, isRoot bool) bool {
		entries, err := os.ReadDir(path)
		if err != nil {
			return false
		}

		allChildrenPruned := true
		hasFiles := false

		for _, entry := range entries {
			childPath := filepath.Join(path, entry.Name())
			if entry.IsDir() {
				if !pruneHelper(childPath, false) {
					allChildrenPruned = false
				}
			} else {
				hasFiles = true
			}
		}

		if !hasFiles && allChildrenPruned {
			if !isRoot {
				_ = os.Remove(path)
			}
			return true
		}
		return false
	}

	pruneHelper(cleanPath, true)
}

// CleanExpiredFiles 回收过期文件、释放配额预留并修剪空目录
func CleanExpiredFiles(ctx context.Context, db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver, uploadRoot string) {
	cfg := cfgMgr.Get()
	now := time.Now().UTC()

	if err := service.CleanupCollections(ctx, db, driver); err != nil {
		slog.Warn(fmt.Sprintf("清理集合失败: %v", err))
	}

	if err := service.CleanupShareEvents(ctx, db); err != nil {
		slog.Warn(fmt.Sprintf("清理分享事件失败: %v", err))
	}
	if err := service.CleanupDeliveryBatches(ctx, db); err != nil {
		slog.Warn(fmt.Sprintf("清理寄件批次结果失败: %v", err))
	}

	// 1. 清理内存中过期 IP 限频统计
	middleware.CleanExpiredIPs()

	// 3. 文本预留不对应外部对象，可回收中断请求遗留的过期预留。
	// 分片及文件预留由各自会话清理成功后释放，不能仅凭期限回收。
	if err := db.Where("expires_at <= ? AND token LIKE ?", now, "text:%").Delete(&model.StorageReservation{}).Error; err != nil {
		slog.Error(fmt.Sprintf("清理过期容量预留失败: %v", err))
	}
	if err := db.Where("kind = ? AND retain_until <= ? AND state IN ?", "text", now,
		[]string{service.UploadReady, service.UploadCancelled}).Delete(&model.UploadSession{}).Error; err != nil {
		slog.Warn(fmt.Sprintf("清理文本上传结果失败: %v", err))
	}

	if err := db.Where("retain_until <= ? AND cleanup_pending = ?", now, false).Delete(&model.ShareManagement{}).Error; err != nil {
		slog.Warn(fmt.Sprintf("清理分享管理终态失败: %v", err))
	}

	if err := db.Where("file_id = 0 AND retain_until <= ? AND state != ?", now, service.UploadUploading).Delete(&model.PickupReservation{}).Error; err != nil {
		slog.Warn(fmt.Sprintf("清理预占码终态失败: %v", err))
	}
	// Expired claims no longer grant new reads; active readers are separately
	// protected in memory until their bounded transfer finishes.
	if err := db.WithContext(ctx).Where("expires_at <= ?", now).Delete(&model.DownloadClaim{}).Error; err != nil {
		slog.Warn(fmt.Sprintf("清理过期领取会话失败: %v", err))
	}
	var expiredFiles []model.FileCode
	err := db.WithContext(ctx).Select("id, code").Where("revoked_at IS NOT NULL OR (expired_at IS NOT NULL AND expired_at <= ?) OR expired_count = 0", now).
		FindInBatches(&expiredFiles, 100, func(_ *gorm.DB, _ int) error {
			for _, file := range expiredFiles {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := service.CleanupExpiredFile(ctx, db, driver, file.ID); err != nil && !errors.Is(err, service.ErrDownloadBusy) {
					slog.Warn(fmt.Sprintf("保留过期文件记录等待重试 code=%s: %v", file.Code, err))
				}
			}
			return nil
		}).Error
	if err != nil {
		slog.Error(fmt.Sprintf("扫描过期文件记录失败: %v", err))
	}

	// 所有过期集合与单文件物理对象删除完毕后，再自底向上修剪空目录
	if cfg.FileStorage == "local" && uploadRoot != "" {
		PruneEmptyDirectories(uploadRoot)
	}
}

// CleanIncompleteUploads 孤立切片与未完成分片会话清道夫
func CleanIncompleteUploads(ctx context.Context, db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver) {
	cfg := cfgMgr.Get()
	expireHours := cfg.ChunkExpireHours
	if expireHours <= 0 {
		expireHours = 24
	}

	now := time.Now().UTC()
	expireThreshold := now.Add(-time.Duration(expireHours) * time.Hour)

	var expiredSessions []model.UploadChunk
	err := db.WithContext(ctx).Where("chunk_index = -1 AND (completed = ? OR expires_at <= ? OR (expires_at IS NULL AND created_at <= ?))", true, now, expireThreshold).
		FindInBatches(&expiredSessions, 100, func(_ *gorm.DB, _ int) error {
			for _, session := range expiredSessions {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := service.CleanupChunkUpload(ctx, db, cfg, driver, session.UploadID); err != nil {
					slog.Warn(fmt.Sprintf("保留分片会话等待重试 upload_id=%s: %v", session.UploadID, err))
				}
			}
			return nil
		}).Error
	if err != nil {
		slog.Error(fmt.Sprintf("扫描未完成分片上传任务失败: %v", err))
		return
	}

	var pending []model.UploadSession
	if err := db.WithContext(ctx).Where("kind = ? AND (cleanup_pending = ? OR (state IN ? AND (idle_expires_at <= ? OR absolute_expires_at <= ?)))",
		"chunk", true, []string{service.UploadUploading, service.UploadVerifying}, now, now).
		FindInBatches(&pending, 100, func(_ *gorm.DB, _ int) error {
			for _, session := range pending {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := service.CleanupChunkUpload(ctx, db, cfg, driver, session.UploadID); err != nil {
					slog.Warn(fmt.Sprintf("保留上传终态等待清理 upload_id=%s: %v", session.UploadID, err))
				}
			}
			return nil
		}).Error; err != nil {
		slog.Error(fmt.Sprintf("扫描上传终态失败: %v", err))
		return
	}
	if err := db.Where("kind = ? AND state IN ? AND cleanup_pending = ? AND retain_until <= ?", "chunk",
		[]string{service.UploadReady, service.UploadCancelled, service.UploadExpired, service.UploadFailed}, false, now).
		Delete(&model.UploadSession{}).Error; err != nil {
		slog.Warn(fmt.Sprintf("清理过期上传结果失败: %v", err))
	}

}

// CleanExpiredPresignSessions includes legacy and internal form cleanup records.
func CleanExpiredPresignSessions(ctx context.Context, db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver) {
	now := time.Now().UTC()
	var sessions []model.PresignUploadSession
	err := db.WithContext(ctx).Where("expires_at <= ?", now).FindInBatches(&sessions, 100, func(_ *gorm.DB, _ int) error {
		for _, session := range sessions {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := service.CleanupPresignUpload(ctx, db, driver, session.UploadID); err != nil {
				slog.Warn(fmt.Sprintf("保留预签名会话等待重试 upload_id=%s: %v", session.UploadID, err))
			}
		}
		return nil
	}).Error
	if err != nil {
		slog.Error(fmt.Sprintf("扫描过期预签名会话失败: %v", err))
		return
	}
	var pending []model.UploadSession
	err = db.WithContext(ctx).Where("kind = ? AND (cleanup_pending = ? OR (state IN ? AND (idle_expires_at <= ? OR absolute_expires_at <= ?)))",
		"presign", true, []string{service.UploadUploading, service.UploadVerifying}, now, now).
		FindInBatches(&pending, 100, func(_ *gorm.DB, _ int) error {
			for _, state := range pending {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := service.CleanupPresignUpload(ctx, db, driver, state.UploadID); err != nil {
					slog.Warn(fmt.Sprintf("保留预签名终态等待清理 upload_id=%s: %v", state.UploadID, err))
				}
			}
			return nil
		}).Error
	if err != nil {
		slog.Error(fmt.Sprintf("扫描预签名终态失败: %v", err))
		return
	}
	if err := db.WithContext(ctx).Where("kind = ? AND state IN ? AND cleanup_pending = ? AND retain_until <= ?", "presign",
		[]string{service.UploadReady, service.UploadCancelled, service.UploadExpired, service.UploadFailed}, false, now).
		Delete(&model.UploadSession{}).Error; err != nil {
		slog.Warn(fmt.Sprintf("清理过期预签名结果失败: %v", err))
	}
}
