package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"

	"gorm.io/gorm"
)

// SuffixCount 后缀聚合统计
type SuffixCount struct {
	Suffix string `json:"suffix"`
	Count  int64  `json:"count"`
}

// FileMetadata 元数据结构
type FileMetadata struct {
	Note      string   `json:"note"`
	Tags      []string `json:"tags"`
	UpdatedAt *string  `json:"updated_at"`
}

// BuildFileStatusInsights 计算文件健康度洞察
func BuildFileStatusInsights(fc *model.FileCode, now time.Time) map[string]interface{} {
	isExpired := fc.IsExpired(now)
	hasDownloadLimit := fc.ExpiredCount >= 0
	isPermanent := fc.ExpiredAt == nil && fc.ExpiredCount < 0
	canDownload := fc.Text != nil || (fc.FilePath != "" || fc.UUIDFileName != "")

	var remainingDownloads *int
	if hasDownloadLimit {
		rem := fc.ExpiredCount
		if rem < 0 {
			rem = 0
		}
		remainingDownloads = &rem
	}

	var secondsUntilExpiration *int64
	if fc.ExpiredAt != nil {
		diff := int64(fc.ExpiredAt.Sub(now).Seconds())
		secondsUntilExpiration = &diff
	}

	ageSeconds := int64(now.Sub(fc.CreatedAt).Seconds())
	if ageSeconds < 0 {
		ageSeconds = 0
	}

	reasons := make([]string, 0)
	if isExpired {
		reasons = append(reasons, "expired")
	}
	if hasDownloadLimit && remainingDownloads != nil && *remainingDownloads == 0 {
		reasons = append(reasons, "download_limit_exhausted")
	}
	if secondsUntilExpiration != nil && *secondsUntilExpiration > 0 && *secondsUntilExpiration <= 86400 {
		reasons = append(reasons, "expires_soon")
	}
	if fc.UsedCount == 0 {
		reasons = append(reasons, "never_retrieved")
	}
	if !canDownload {
		reasons = append(reasons, "storage_metadata_incomplete")
	}
	if fc.IsChunked {
		reasons = append(reasons, "chunked_upload")
	}

	severity := "success"
	state := "available"
	nextAction := "monitor"

	if isExpired || (hasDownloadLimit && remainingDownloads != nil && *remainingDownloads == 0) {
		severity = "danger"
		state = "expired"
		nextAction = "extend_or_delete"
	} else if !canDownload {
		severity = "danger"
		state = "storage_incomplete"
		nextAction = "inspect_storage"
	} else if containsString(reasons, "expires_soon") {
		severity = "warning"
		state = "expiring_soon"
		nextAction = "extend_expiration"
	} else if isPermanent {
		state = "permanent"
		nextAction = "monitor"
	}

	return map[string]interface{}{
		"severity":    severity,
		"state":       state,
		"next_action": nextAction,
		"reasons":     reasons,
		"metrics": map[string]interface{}{
			"age_seconds":              ageSeconds,
			"seconds_until_expiration": secondsUntilExpiration,
			"remaining_downloads":      remainingDownloads,
			"used_count":               fc.UsedCount,
		},
	}
}

// BuildFileTimeline 构建文件生命周期时间线
func BuildFileTimeline(fc *model.FileCode, now time.Time) []map[string]interface{} {
	hasDownloadLimit := fc.ExpiredCount >= 0
	isPermanent := fc.ExpiredAt == nil && fc.ExpiredCount < 0
	isText := fc.Text != nil

	var remainingDownloads *int
	if hasDownloadLimit {
		rem := fc.ExpiredCount
		if rem < 0 {
			rem = 0
		}
		remainingDownloads = &rem
	}

	var secondsUntilExpiration *int64
	if fc.ExpiredAt != nil {
		diff := int64(fc.ExpiredAt.Sub(now).Seconds())
		secondsUntilExpiration = &diff
	}

	createdTime := fc.CreatedAt.In(CstLocation).Format("2006-01-02 15:04:05")

	timeline := []map[string]interface{}{
		{
			"key":       "created",
			"status":    "done",
			"severity":  "success",
			"timestamp": createdTime,
		},
		{
			"key":       "content_ready",
			"status":    "done",
			"severity":  "success",
			"timestamp": createdTime,
			"detail":    map[bool]string{true: "text", false: "file"}[isText],
		},
	}

	if fc.UploadID != "" {
		timeline = append(timeline, map[string]interface{}{
			"key":       "upload_session",
			"status":    "done",
			"severity":  "info",
			"timestamp": createdTime,
			"detail":    fc.UploadID,
		})
	}

	if isPermanent {
		timeline = append(timeline, map[string]interface{}{
			"key":       "expiration_policy",
			"status":    "unlimited",
			"severity":  "success",
			"timestamp": nil,
		})
	} else if fc.ExpiredAt != nil {
		expired := secondsUntilExpiration != nil && *secondsUntilExpiration <= 0
		severity := "warning"
		status := "pending"
		if expired {
			severity = "danger"
			status = "expired"
		}
		timeline = append(timeline, map[string]interface{}{
			"key":       "expiration_policy",
			"status":    status,
			"severity":  severity,
			"timestamp": fc.ExpiredAt.In(CstLocation).Format("2006-01-02 15:04:05"),
			"value":     secondsUntilExpiration,
		})
	}

	if hasDownloadLimit {
		exhausted := remainingDownloads != nil && *remainingDownloads == 0
		severity := "info"
		status := "active"
		if exhausted {
			severity = "danger"
			status = "exhausted"
		}
		timeline = append(timeline, map[string]interface{}{
			"key":       "download_limit",
			"status":    status,
			"severity":  severity,
			"timestamp": nil,
			"value":     remainingDownloads,
		})
	} else {
		timeline = append(timeline, map[string]interface{}{
			"key":       "download_limit",
			"status":    "unlimited",
			"severity":  "success",
			"timestamp": nil,
			"value":     nil,
		})
	}

	retrievedStatus := "pending"
	retrievedSeverity := "neutral"
	if fc.UsedCount > 0 {
		retrievedStatus = "done"
		retrievedSeverity = "success"
	}
	timeline = append(timeline, map[string]interface{}{
		"key":       "retrieved",
		"status":    retrievedStatus,
		"severity":  retrievedSeverity,
		"timestamp": nil,
		"value":     fc.UsedCount,
	})

	return timeline
}

// BuildAdminFileItem 组装单条文件记录后台输出
func BuildAdminFileItem(fc *model.FileCode, now time.Time) map[string]interface{} {
	isText := fc.Text != nil
	isExpired := fc.IsExpired(now)
	name := fc.Prefix + fc.Suffix
	var remainingDownloads *int
	if fc.ExpiredCount >= 0 {
		rem := fc.ExpiredCount
		if rem < 0 {
			rem = 0
		}
		remainingDownloads = &rem
	}

	var expiredAtStr interface{}
	if fc.ExpiredAt != nil {
		s := fc.ExpiredAt.In(CstLocation).Format("2006-01-02 15:04:05")
		expiredAtStr = s
	}

	insights := BuildFileStatusInsights(fc, now)

	item := map[string]interface{}{
		"id":                  fc.ID,
		"code":                fc.Code,
		"prefix":              fc.Prefix,
		"suffix":              fc.Suffix,
		"uuid_file_name":      fc.UUIDFileName,
		"file_path":           fc.FilePath,
		"size":                fc.Size,
		"text":                textContent(fc.Text),
		"expired_at":          expiredAtStr,
		"expired_count":       fc.ExpiredCount,
		"used_count":          fc.UsedCount,
		"created_at":          fc.CreatedAt.In(CstLocation).Format("2006-01-02 15:04:05"),
		"file_hash":           fc.FileHash,
		"is_chunked":          fc.IsChunked,
		"upload_id":           fc.UploadID,
		"delivery_id":         fc.DeliveryID,
		"collection_id":       fc.CollectionID,
		"can_modify_share":    fc.CollectionID == "",
		"is_local_ref":        fc.FilePath == LocalRefMarker,
		"name":                name,
		"type":                map[bool]string{true: "text", false: "file"}[isText],
		"status":              map[bool]string{true: "expired", false: "active"}[isExpired],
		"is_text":             isText,
		"is_expired":          isExpired,
		"remaining_downloads": remainingDownloads,
		"status_insights":     insights,
	}

	return item
}

// GetFileMetadata 获取文件元数据备注与标签
func GetFileMetadata(db *gorm.DB, fileID uint) FileMetadata {
	metaKey := fmt.Sprintf("%s%d", FileMetadataKeyPrefix, fileID)
	var kv model.KeyValue
	res := FileMetadata{
		Note: "",
		Tags: []string{},
	}
	if err := db.Where("`key` = ?", metaKey).First(&kv).Error; err == nil && kv.Value != "" {
		_ = json.Unmarshal([]byte(kv.Value), &res)
	}
	if res.Tags == nil {
		res.Tags = []string{}
	}
	return res
}

const MaxAdminBatchIDs = 200

// UpdateFileMetadata 更新文件元数据
func UpdateFileMetadata(db *gorm.DB, fileID uint, note *string, tags []string, updateNote bool, updateTags bool) (*FileMetadata, error) {
	var fc model.FileCode
	if err := db.First(&fc, fileID).Error; err != nil {
		return nil, fmt.Errorf("文件不存在")
	}

	keyvalueWriteLock.Lock()
	current := GetFileMetadata(db, fileID)
	if updateNote {
		if note == nil {
			current.Note = ""
		} else {
			current.Note = truncateRunes(strings.TrimSpace(*note), MaxMetadataNoteLength)
		}
	}

	if updateTags {
		cleanTags := make([]string, 0)
		seen := make(map[string]bool)
		for _, t := range tags {
			t = truncateRunes(strings.TrimSpace(t), MaxMetadataTagLength)
			if t == "" {
				continue
			}
			low := strings.ToLower(t)
			if seen[low] {
				continue
			}
			seen[low] = true
			cleanTags = append(cleanTags, t)
			if len(cleanTags) >= MaxMetadataTags {
				break
			}
		}
		current.Tags = cleanTags
	}

	nowStr := time.Now().In(CstLocation).Format(time.RFC3339)
	current.UpdatedAt = &nowStr

	metaKey := fmt.Sprintf("%s%d", FileMetadataKeyPrefix, fileID)
	dataBytes, err := json.Marshal(current)
	if err != nil {
		keyvalueWriteLock.Unlock()
		return nil, err
	}

	var kv model.KeyValue
	var writeErr error
	if err := db.Where("`key` = ?", metaKey).First(&kv).Error; err == nil && kv.ID != 0 {
		writeErr = db.Model(&kv).Update("value", string(dataBytes)).Error
	} else {
		writeErr = db.Create(&model.KeyValue{
			Key:   metaKey,
			Value: string(dataBytes),
		}).Error
	}
	keyvalueWriteLock.Unlock()
	if writeErr != nil {
		return nil, writeErr
	}

	_, _ = RecordAdminActivity(
		db,
		"file.metadata_update",
		"file",
		fileID,
		fc.Prefix+fc.Suffix,
		1,
		map[string]interface{}{
			"update_note": updateNote,
			"update_tags": updateTags,
			"tag_count":   len(current.Tags),
		},
	)

	return &current, nil
}

// GetFileDetail 获取单个文件的完整后台详情（包含生命周期时间线和元数据）
func GetFileDetail(db *gorm.DB, fileID uint, cfg config.DynamicConfig) (map[string]interface{}, error) {
	var fc model.FileCode
	if err := db.First(&fc, fileID).Error; err != nil {
		return nil, fmt.Errorf("文件不存在")
	}

	now := time.Now().In(CstLocation)
	item := BuildAdminFileItem(&fc, now)
	timeline := BuildFileTimeline(&fc, now)
	metadata := GetFileMetadata(db, fileID)
	backendKind := cfg.FileStorage
	if fc.StorageID != "" {
		var backend model.StorageBackend
		if err := db.Select("kind").Where("id = ?", fc.StorageID).Take(&backend).Error; err != nil {
			return nil, err
		}
		backendKind = backend.Kind
	}

	isText := fc.Text != nil
	hasDownloadLimit := fc.ExpiredCount >= 0
	isPermanent := fc.ExpiredAt == nil && fc.ExpiredCount < 0
	textLen := 0
	if fc.Text != nil {
		textLen = len(*fc.Text)
	}

	item["filename"] = item["name"]
	item["display_name"] = item["name"]
	item["is_permanent"] = isPermanent
	item["has_download_limit"] = hasDownloadLimit
	item["has_expiration_time"] = fc.ExpiredAt != nil
	item["text_length"] = textLen
	item["can_preview_text"] = isText
	item["can_download"] = isText || (fc.FilePath != "" || fc.UUIDFileName != "")
	item["storage_backend"] = backendKind

	item["policy"] = map[string]interface{}{
		"expired_at":          item["expired_at"],
		"expired_count":       fc.ExpiredCount,
		"remaining_downloads": item["remaining_downloads"],
		"is_expired":          item["is_expired"],
		"is_permanent":        isPermanent,
	}

	item["storage"] = map[string]interface{}{
		"backend":        backendKind,
		"file_path":      fc.FilePath,
		"uuid_file_name": fc.UUIDFileName,
		"file_hash":      fc.FileHash,
		"is_chunked":     fc.IsChunked,
		"upload_id":      fc.UploadID,
	}

	item["timeline"] = timeline
	item["metadata"] = metadata
	item["note"] = metadata.Note
	item["tags"] = metadata.Tags
	item["metadata_updated_at"] = metadata.UpdatedAt

	return item, nil
}

// DeleteFilePhysical 物理删除单个文件与元数据
func DeleteFilePhysical(ctx context.Context, db *gorm.DB, driver storage.Driver, fileID uint) error {
	var fc model.FileCode
	if err := db.First(&fc, fileID).Error; err != nil {
		return fmt.Errorf("文件不存在")
	}

	if fc.CollectionID != "" {
		return ErrCollectionMemberOperation
	}

	targetName := fc.Prefix + fc.Suffix

	if err := RemoveStoredFile(ctx, db, driver, &fc); err != nil {
		return err
	}

	_, _ = RecordAdminActivity(
		db,
		"file.delete",
		"file",
		fc.ID,
		targetName,
		1,
		map[string]interface{}{"code": fc.Code},
	)

	return nil
}

// RemoveStoredFile durably revokes access before waiting for readers and
// deleting the object. A deletion failure preserves quota and retry metadata.
func RemoveStoredFile(ctx context.Context, db *gorm.DB, driver storage.Driver, fc *model.FileCode) error {
	if fc == nil {
		return ErrFileNotFound
	}
	return removeTrackedFile(ctx, db, driver, fc.ID, false)
}

// BatchDeleteFiles 批量物理删除文件
func BatchDeleteFiles(ctx context.Context, db *gorm.DB, driver storage.Driver, ids []uint) (map[string]interface{}, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("请选择要删除的文件")
	}
	if len(ids) > MaxAdminBatchIDs {
		return nil, fmt.Errorf("单次批量操作最多支持 %d 个文件", MaxAdminBatchIDs)
	}

	uniqueMap := make(map[uint]bool)
	var uniqueIDs []uint
	for _, id := range ids {
		if !uniqueMap[id] {
			uniqueMap[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}

	deleted := make([]uint, 0)
	missing := make([]uint, 0)
	failed := make([]map[string]interface{}, 0)

	for _, id := range uniqueIDs {
		var fc model.FileCode
		if err := db.First(&fc, id).Error; err != nil {
			missing = append(missing, id)
			continue
		}

		if fc.CollectionID != "" {
			failed = append(failed, map[string]interface{}{"id": id, "reason": ErrCollectionMemberOperation.Error(), "error_code": "COLLECTION_MEMBER_OPERATION"})
			continue
		}

		if err := RemoveStoredFile(ctx, db, driver, &fc); err != nil {
			failed = append(failed, adminFileOperationFailure(id, err))
			continue
		}

		deleted = append(deleted, id)
	}

	if len(deleted) > 0 {
		_, _ = RecordAdminActivity(
			db,
			"files.batch_delete",
			"file",
			nil,
			"",
			len(deleted),
			map[string]interface{}{
				"deleted": len(deleted),
				"missing": len(missing),
			},
		)
	}

	return map[string]interface{}{
		"requested_count": len(ids),
		"unique_count":    len(uniqueIDs),
		"deleted_count":   len(deleted),
		"missing_count":   len(missing),
		"failed_count":    len(failed),
		"deleted":         deleted,
		"missing":         missing,
		"failed":          failed,
	}, nil
}

// UpdateFile 更新单个文件分享参数
func UpdateFile(db *gorm.DB, id uint, code, prefix, suffix *string, expiredAtStr *string, expiredCount *int) error {
	updates := make(map[string]interface{})
	if code != nil {
		trimmed := strings.TrimSpace(*code)
		if trimmed != "" {
			if len(trimmed) > 64 || strings.ContainsAny(trimmed, " \t\r\n") {
				return fmt.Errorf("取件码不能包含空白字符且长度不能超过 64 位")
			}
			updates["code"] = trimmed
		}
	}
	if prefix != nil {
		updates["prefix"] = *prefix
	}
	if suffix != nil {
		updates["suffix"] = *suffix
	}
	if expiredAtStr != nil {
		if *expiredAtStr == "" {
			updates["expired_at"] = nil
			if expiredCount == nil {
				updates["expired_count"] = -1
			}
		} else {
			timestamp, err := parseAdminDateTime(*expiredAtStr)
			if err != nil {
				return err
			}
			updates["expired_at"] = timestamp
		}
	}

	if expiredCount != nil {
		updates["expired_count"] = *expiredCount
	}

	if len(updates) > 0 {
		return updateAdminFile(db, id, func(*model.FileCode) (map[string]interface{}, error) { return updates, nil })
	}
	return nil
}

// BatchUpdateFiles 批量更新文件过期时间或次数
func BatchUpdateFiles(db *gorm.DB, ids []uint, expiredAtStr *string, expiredCount *int, clearExpiredAt bool) (map[string]interface{}, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("请选择要更新的文件")
	}
	if len(ids) > MaxAdminBatchIDs {
		return nil, fmt.Errorf("单次批量操作最多支持 %d 个文件", MaxAdminBatchIDs)
	}

	updates := make(map[string]interface{})
	if clearExpiredAt {
		updates["expired_at"] = nil
		if expiredCount == nil {
			updates["expired_count"] = -1
		}
	} else if expiredAtStr != nil {
		if *expiredAtStr == "" {
			updates["expired_at"] = nil
			if expiredCount == nil {
				updates["expired_count"] = -1
			}
		} else {
			timestamp, err := parseAdminDateTime(*expiredAtStr)
			if err != nil {
				return nil, err
			}
			updates["expired_at"] = timestamp
		}
	}
	if expiredCount != nil {
		updates["expired_count"] = *expiredCount
	}

	if len(updates) == 0 {
		return nil, fmt.Errorf("请选择要更新的字段")
	}

	uniqueMap := make(map[uint]bool)
	var uniqueIDs []uint
	for _, id := range ids {
		if !uniqueMap[id] {
			uniqueMap[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}

	updated := make([]uint, 0)
	missing := make([]uint, 0)
	failed := make([]map[string]interface{}, 0)

	for _, id := range uniqueIDs {
		if err := updateAdminFile(db, id, func(*model.FileCode) (map[string]interface{}, error) { return updates, nil }); errors.Is(err, gorm.ErrRecordNotFound) {
			missing = append(missing, id)
		} else if err != nil {
			failed = append(failed, adminFileOperationFailure(id, err))
		} else {
			updated = append(updated, id)
		}
	}

	if len(updated) > 0 {
		_, _ = RecordAdminActivity(
			db,
			"files.batch_update",
			"file",
			nil,
			"",
			len(updated),
			map[string]interface{}{"updated": len(updated)},
		)
	}

	return map[string]interface{}{
		"requested_count": len(ids),
		"unique_count":    len(uniqueIDs),
		"updated_count":   len(updated),
		"missing_count":   len(missing),
		"failed_count":    len(failed),
		"updated":         updated,
		"missing":         missing,
		"failed":          failed,
	}, nil
}

// ApplyFilePolicyAction 应用单个文件策略快捷操作 (extend_24h, extend_7d, make_permanent, reset_download_limit)
func ApplyFilePolicyAction(db *gorm.DB, fileID uint, action string, downloadLimit *int) (map[string]interface{}, error) {
	res, err := ApplyFilesPolicyAction(db, []uint{fileID}, action, downloadLimit)
	if err != nil {
		return nil, err
	}
	if len(res["missing"].([]uint)) > 0 {
		return nil, fmt.Errorf("文件不存在")
	}
	if failures := res["failed"].([]map[string]interface{}); len(failures) > 0 {
		if failures[0]["error_code"] == "COLLECTION_MEMBER_OPERATION" {
			return nil, ErrCollectionMemberOperation
		}
		return nil, fmt.Errorf("%v", failures[0]["reason"])
	}
	return res, nil
}

// ApplyFilesPolicyAction 批量应用策略快捷操作
func ApplyFilesPolicyAction(db *gorm.DB, ids []uint, action string, downloadLimit *int) (map[string]interface{}, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("请选择要更新的文件")
	}
	if len(ids) > MaxAdminBatchIDs {
		return nil, fmt.Errorf("单次批量操作最多支持 %d 个文件", MaxAdminBatchIDs)
	}

	switch action {
	case "extend_24h", "extend_7d", "make_permanent":
	case "reset_download_limit":
		if downloadLimit != nil && *downloadLimit < 1 {
			return nil, fmt.Errorf("取件次数必须大于 0")
		}
	default:
		return nil, fmt.Errorf("不支持的策略动作")
	}
	now := time.Now().UTC()
	uniqueMap := make(map[uint]bool)
	var uniqueIDs []uint
	for _, id := range ids {
		if !uniqueMap[id] {
			uniqueMap[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}

	updated := make([]uint, 0)
	missing := make([]uint, 0)
	failed := make([]map[string]interface{}, 0)

	for _, id := range uniqueIDs {
		err := updateAdminFile(db, id, func(fc *model.FileCode) (map[string]interface{}, error) {
			updates := make(map[string]interface{})
			switch action {
			case "extend_24h":
				baseTime := now
				if fc.ExpiredAt != nil && fc.ExpiredAt.After(now) {
					baseTime = *fc.ExpiredAt
				}
				newExp := baseTime.Add(24 * time.Hour)
				updates["expired_at"] = newExp.UTC()
			case "extend_7d":
				baseTime := now
				if fc.ExpiredAt != nil && fc.ExpiredAt.After(now) {
					baseTime = *fc.ExpiredAt
				}
				newExp := baseTime.Add(7 * 24 * time.Hour)
				updates["expired_at"] = newExp.UTC()
			case "make_permanent":
				updates["expired_at"] = nil
				updates["expired_count"] = -1
			case "reset_download_limit":
				limit := 5
				if downloadLimit != nil {
					limit = *downloadLimit
				}
				if limit < 1 {
					return nil, fmt.Errorf("取件次数必须大于 0")
				}
				updates["expired_count"] = limit
			default:
				return nil, fmt.Errorf("不支持的策略动作")
			}

			return updates, nil
		})
		if errors.Is(err, gorm.ErrRecordNotFound) {
			missing = append(missing, id)
		} else if err != nil {
			failed = append(failed, adminFileOperationFailure(id, err))
		} else {
			updated = append(updated, id)
		}
	}

	if len(updated) > 0 {
		_, _ = RecordAdminActivity(
			db,
			"files.batch_policy_action",
			"file",
			nil,
			"",
			len(updated),
			map[string]interface{}{
				"policy_action": action,
				"updated":       len(updated),
			},
		)
	}

	return map[string]interface{}{
		"requested_count": len(ids),
		"unique_count":    len(uniqueIDs),
		"updated_count":   len(updated),
		"missing_count":   len(missing),
		"failed_count":    len(failed),
		"action":          action,
		"updated":         updated,
		"missing":         missing,
		"failed":          failed,
	}, nil
}

// PreviewFile 在线预览文本文件
func PreviewFile(db *gorm.DB, fileID uint, maxChars int) (map[string]interface{}, error) {
	if maxChars < 1 {
		maxChars = 4000
	}
	if maxChars > 20000 {
		maxChars = 20000
	}

	var fc model.FileCode
	if err := db.First(&fc, fileID).Error; err != nil {
		return nil, fmt.Errorf("文件不存在")
	}

	if fc.Text == nil {
		return nil, fmt.Errorf("仅文本分享支持预览")
	}

	content := *fc.Text
	totalRunes := utf8.RuneCountInString(content)
	preview := truncateRunes(content, maxChars)
	previewRunes := utf8.RuneCountInString(preview)

	var expAt *string
	if fc.ExpiredAt != nil {
		s := fc.ExpiredAt.In(CstLocation).Format("2006-01-02 15:04:05")
		expAt = &s
	}

	return map[string]interface{}{
		"id":             fc.ID,
		"code":           fc.Code,
		"name":           fc.Prefix + fc.Suffix,
		"type":           "text",
		"content":        preview,
		"length":         totalRunes,
		"preview_length": previewRunes,
		"truncated":      totalRunes > maxChars,
		"max_chars":      maxChars,
		"created_at":     fc.CreatedAt.In(CstLocation).Format("2006-01-02 15:04:05"),
		"expired_at":     expAt,
	}, nil
}

// GetStoredDownloadFile 获取供下载的底层文件流或直读文件
func GetStoredDownloadFile(ctx context.Context, db *gorm.DB, driver storage.Driver, fileID uint, localRoot string) (*storage.StoredDownload, *model.FileCode, error) {
	read, err := OpenAdminDownload(ctx, db, driver, fileID, localRoot)
	if err != nil {
		return nil, nil, err
	}
	return read.Payload, &read.File, nil
}

// 内部辅助过滤函数
func containsString(slice []string, val string) bool {
	for _, s := range slice {
		if s == val {
			return true
		}
	}
	return false
}

// 无时区的浏览器 datetime-local 与旧后台格式按 CST 解释，持久化统一为 UTC。
func parseAdminDateTime(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed.UTC(), nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if parsed, err := time.ParseInLocation(layout, value, CstLocation); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("过期时间格式错误")
}

func adminFileOperationFailure(id uint, err error) map[string]interface{} {
	result := map[string]interface{}{"id": id, "reason": err.Error()}
	if errors.Is(err, ErrCollectionMemberOperation) {
		result["error_code"] = "COLLECTION_MEMBER_OPERATION"
	}
	return result
}
