package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/pkg/codegen"
	"filecodebox/pkg/token"
	"filecodebox/pkg/validator"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrTextTooLarge  = errors.New("内容过多,建议采用文件形式")
	ErrFileNotFound  = errors.New("文件不存在")
	ErrFileExpired   = errors.New("文件已过期")
	ErrMaxSaveExceed = errors.New("超出最长保存时间限制")
	ErrAuthFailed    = errors.New("下载鉴权失败")
)

// CstLocation UTC+8 时区，对齐 Python 原版
var CstLocation = time.FixedZone("CST", 8*3600)

// GenerateUniqueCode 安全循环生成全局唯一的取件码
func GenerateUniqueCode(db *gorm.DB, style string) (string, error) {
	for i := 0; i < 100; i++ {
		code, err := codegen.GenerateCode(style)
		if err != nil {
			return "", err
		}
		var count int64
		if err := db.Model(&model.FileCode{}).Where("code = ?", code).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			if err := db.Model(&model.PickupReservation{}).Where("code = ?", code).Count(&count).Error; err != nil {
				return "", err
			}
		}
		if count == 0 {
			return code, nil
		}
	}
	return "", errors.New("无法分配唯一取件码，请重试")
}

// MaxSaveTimesDesc 格式化最长保存时间描述
func MaxSaveTimesDesc(seconds int) string {
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	minutes := (seconds % 3600) / 60
	secs := seconds % 60

	var desc string
	if days > 0 {
		desc += fmt.Sprintf("%d天", days)
	}
	if hours > 0 {
		desc += fmt.Sprintf("%d小时", hours)
	}
	if minutes > 0 {
		desc += fmt.Sprintf("%d分钟", minutes)
	}
	if secs > 0 {
		desc += fmt.Sprintf("%d秒", secs)
	}
	return desc
}

// GetExpireInfo 计算到期时间、剩余次数与分配唯一提取码
func GetExpireInfo(db *gorm.DB, expireValue int, expireStyle string, maxSaveSeconds int, codeStyle string) (*time.Time, int, int, string, error) {
	now := time.Now().UTC()
	expiredCount := -1
	usedCount := 0
	var expiredAt *time.Time

	const maxDurationSeconds = math.MaxInt64 / int64(time.Second)
	maxSeconds := int64(7 * 24 * 3600)
	if maxSaveSeconds > 0 {
		maxSeconds = int64(maxSaveSeconds)
	}
	if maxSeconds > maxDurationSeconds {
		maxSeconds = maxDurationSeconds
	}

	exceedErr := func() error {
		desc := MaxSaveTimesDesc(maxSaveSeconds)
		if desc == "" {
			desc = "7天"
		}
		return fmt.Errorf("%w: 限制最长时间为 %s，可换用其他方式", ErrMaxSaveExceed, desc)
	}

	switch expireStyle {
	case "day", "hour", "minute":
		if expireValue <= 0 {
			return nil, 0, 0, "", ErrUploadExpiryPolicy
		}
		unitSeconds := int64(60)
		switch expireStyle {
		case "hour":
			unitSeconds = 3600
		case "day":
			unitSeconds = 86400
		}
		if int64(expireValue) > maxSeconds/unitSeconds {
			return nil, 0, 0, "", exceedErr()
		}
		t := now.Add(time.Duration(int64(expireValue)*unitSeconds) * time.Second)
		expiredAt = &t
	case "count":
		if expireValue <= 0 {
			return nil, 0, 0, "", ErrUploadExpiryPolicy
		}
		fallbackSeconds := min(int64(24*3600), maxSeconds)
		t := now.Add(time.Duration(fallbackSeconds) * time.Second) // 按次数计，默认保底 24 小时且不超出最长保存时间
		expiredAt = &t
		expiredCount = expireValue
	case "forever":
		expiredAt = nil
	default:
		fallbackSeconds := min(int64(24*3600), maxSeconds)
		t := now.Add(time.Duration(fallbackSeconds) * time.Second)
		expiredAt = &t
	}

	code, err := GenerateUniqueCode(db, codeStyle)
	if err != nil {
		return nil, 0, 0, "", err
	}

	return expiredAt, expiredCount, usedCount, code, nil
}

// BuildFilePath 构建文件在存储介质中的安全保存路径
func BuildFilePath(fileName string, fileUUID string, storagePath string) (path, suffix, prefix, sanitizedName, savePath string) {
	now := time.Now().In(CstLocation)
	sanitizedName = validator.SanitizeFilename(fileName)
	storagePath = strings.Trim(storagePath, "/")

	basePath := fmt.Sprintf("share/data/%s/%s", now.Format("2006/01/02"), fileUUID)
	if storagePath != "" {
		path = fmt.Sprintf("%s/%s", storagePath, basePath)
	} else {
		path = basePath
	}

	suffix = filepath.Ext(sanitizedName)
	prefix = strings.TrimSuffix(sanitizedName, suffix)
	savePath = fmt.Sprintf("%s/%s%s", path, prefix, suffix)
	return path, suffix, prefix, sanitizedName, savePath
}

// CreateTextShare 文本分享
func CreateTextShare(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, text string, expireValue int, expireStyle string) (string, error) {
	textSize := int64(len([]byte(text)))
	if textSize > 222*1024 {
		return "", ErrTextTooLarge
	}
	if raw, _ := ctx.Value(managementKey{}).(string); raw != "" {
		return createDeliveryTextShare(ctx, db, cfg, text, expireValue, expireStyle)
	}
	if _, provided := DeliveryAuthorizationFrom(ctx); provided {
		return createDeliveryTextShare(ctx, db, cfg, text, expireValue, expireStyle)
	}

	tokenID := fmt.Sprintf("text:%s", uuid.New().String())
	if err := ReserveStorage(db, tokenID, textSize, 300, cfg.StorageLimit); err != nil {
		return "", err
	}
	defer func() {
		_ = ReleaseStorage(db, tokenID)
	}()

	fileCode, err := textShareFile(db, cfg, text, expireValue, expireStyle)
	if err != nil {
		return "", err
	}
	if err := commitReservedFile(db, tokenID, cfg.StorageLimit, fileCode, nil); err != nil {
		return "", err
	}
	notifyUploadPublished(ctx)
	return fileCode.Code, nil
}

// CreateFileShare 文件流分享
func CreateFileShare(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, fileName string, r io.Reader, size int64, contentType string, expireValue int, expireStyle string, publicNotes ...string) (string, string, error) {
	note, err := optionalPublicNote(publicNotes)
	if err != nil {
		return "", "", err
	}
	_, deliveryProvided := DeliveryAuthorizationFrom(ctx)
	managementRaw, _ := ctx.Value(managementKey{}).(string)
	if deliveryProvided || managementRaw != "" {
		state, err := InitPresignUpload(ctx, db, cfg, driver, fileName, size, expireValue, expireStyle, note)
		if err != nil {
			return "", "", err
		}
		if state.State == UploadReady {
			return state.Code, state.Name, nil
		}
		code, err := CommitProxyUpload(ctx, db, cfg, driver, &model.PresignUploadSession{UploadID: state.UploadID}, r, size, contentType)
		return code, state.FileName, err
	}
	driver, err = storage.Resolve(driver, cfg.StorageID)
	if err != nil {
		return "", "", err
	}
	if size > cfg.UploadSize {
		maxMB := float64(cfg.UploadSize) / (1024 * 1024)
		return "", "", fmt.Errorf("大小超过限制,最大为%.2f MB", maxMB)
	}

	fileUUID := strings.ReplaceAll(uuid.New().String(), "-", "")
	path, suffix, prefix, sanitizedName, savePath := BuildFilePath(fileName, fileUUID, cfg.StoragePath)
	input, err := prepareUpload(cfg, sanitizedName, contentType, r, size)
	if err != nil {
		return "", "", err
	}
	if !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
		return "", "", fmt.Errorf("过期时间类型错误")
	}

	expiredAt, expiredCount, usedCount, code, err := GetExpireInfo(db, expireValue, expireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType)
	if err != nil {
		return "", "", err
	}
	// 普通表单上传也保存待提交对象的位置，回滚删除失败时仍可由会话清理任务重试。
	tokenID := "presign:" + fileUUID
	unlock := lockUpload(tokenID)
	defer unlock()
	if err := ReserveStorage(db, tokenID, size, 3600, cfg.StorageLimit); err != nil {
		return "", "", err
	}
	session := model.PresignUploadSession{StorageID: cfg.StorageID, UploadID: fileUUID, FileName: sanitizedName,
		FileSize: size, SavePath: savePath, Mode: "form", ExpireValue: expireValue, ExpireStyle: expireStyle,
		ExpiresAt: time.Now().UTC().Add(time.Hour)}
	if err := db.Create(&session).Error; err != nil {
		return "", "", errors.Join(err, ReleaseStorage(db, tokenID))
	}
	rollback := func(cause error) (string, string, error) {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		cleanupErr := driver.DeleteFile(cleanupCtx, storage.StoredFile{FilePath: path, UUIDFileName: sanitizedName})
		if cleanupErr != nil {
			updateErr := db.Model(&session).Update("expires_at", time.Now().UTC()).Error
			return "", "", errors.Join(cause, cleanupErr, updateErr)
		}
		dbErr := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Delete(&session).Error; err != nil {
				return err
			}
			return ReleaseStorage(tx, tokenID)
		})
		return "", "", errors.Join(cause, dbErr)
	}

	// Hash exactly the bytes written, without a second full-file read.
	wholeHash := sha256.New()
	if err := driver.SaveFile(ctx, io.TeeReader(input, wholeHash), savePath, contentType); err != nil {
		return rollback(fmt.Errorf("保存文件失败: %w", err))
	}

	if err := input.finish(); err != nil {
		return rollback(err)
	}

	fileCode := model.FileCode{
		PublicNote: note, HashSource: ServerSHA256Source, FileHash: hex.EncodeToString(wholeHash.Sum(nil)),
		StorageID:    cfg.StorageID,
		Code:         code,
		Prefix:       prefix,
		Suffix:       suffix,
		UUIDFileName: sanitizedName,
		FilePath:     path,
		Size:         size,
		ExpiredAt:    expiredAt,
		ExpiredCount: expiredCount,
		UsedCount:    usedCount,
	}

	if err := commitReservedFile(db, tokenID, cfg.StorageLimit, &fileCode, func(tx *gorm.DB) error {
		result := tx.Delete(&session)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrSessionNotFound
		}
		return nil
	}); err != nil {
		return rollback(err)
	}

	notifyUploadPublished(ctx)
	return code, sanitizedName, nil
}

// GetCodeFileByCode 根据提取码获取记录
func GetCodeFileByCode(db *gorm.DB, code string, checkExpired bool) (*model.FileCode, error) {
	normalized := strings.TrimSpace(code)
	if normalized == "" {
		return nil, ErrFileNotFound
	}

	var fc model.FileCode
	if err := db.Where("code = ?", normalized).First(&fc).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFileNotFound
		}
		return nil, err
	}

	if err := requireCollectionDownload(db, &fc); err != nil {
		return nil, err
	}
	if checkExpired && fc.IsExpired(time.Now().In(CstLocation)) {
		return nil, ErrFileExpired
	}

	return &fc, nil
}

// Metadata bound to an original publication must not resolve a recycled code.
// Both the file lookup and identity check use one read snapshot and consume no claim.
func GetPublicationMetadata(db *gorm.DB, code, publicationID string) (*model.FileCode, error) {
	var file *model.FileCode
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		file, err = GetCodeFileByCode(tx, code, true)
		if err != nil {
			return err
		}
		return requirePublication(tx, file, strings.TrimSpace(code), []string{publicationID})
	})
	return file, err
}

// ConsumeFileUsage 原子扣减分享的使用次数
func ConsumeFileUsage(db *gorm.DB, fileCodeID uint) bool {
	now := time.Now().UTC()
	result := db.Model(&model.FileCode{}).
		Where("id = ? AND revoked_at IS NULL AND expired_count != 0 AND (expired_at > ? OR expired_at IS NULL)", fileCodeID, now).
		Updates(map[string]interface{}{
			"expired_count": gorm.Expr("CASE WHEN expired_count > 0 THEN expired_count - 1 ELSE expired_count END"),
			"used_count":    gorm.Expr("used_count + 1"),
		})

	return result.Error == nil && result.RowsAffected > 0
}

// BuildFileMetadata 构建文件元数据响应
func BuildFileMetadata(fc *model.FileCode) map[string]interface{} {
	isText := fc.Text != nil
	var remainingDownloads interface{} = nil
	if fc.ExpiredCount > 0 {
		remainingDownloads = fc.ExpiredCount
	}

	var expiredAtStr interface{} = nil
	if fc.ExpiredAt != nil {
		expiredAtStr = fc.ExpiredAt.In(CstLocation).Format("2006-01-02 15:04:05")
	}

	return map[string]interface{}{
		"public_note":         fc.PublicNote,
		"checksum":            TrustedFileChecksum(fc),
		"code":                fc.Code,
		"name":                fc.Prefix + fc.Suffix,
		"size":                fc.Size,
		"type":                map[bool]string{true: "text", false: "file"}[isText],
		"is_text":             isText,
		"created_at":          fc.CreatedAt.In(CstLocation).Format("2006-01-02 15:04:05"),
		"expired_at":          expiredAtStr,
		"expired_count":       fc.ExpiredCount,
		"used_count":          fc.UsedCount,
		"remaining_downloads": remainingDownloads,
	}
}

// BuildSelectDetail 构建 /share/select/ 的详情响应
func BuildSelectDetail(ctx context.Context, fc *model.FileCode, driver storage.Driver, jwtSecret string) (map[string]interface{}, error) {
	meta := BuildFileMetadata(fc)
	proxy := false

	var downloadURL interface{} = nil
	if fc.Text == nil {
		if fc.ExpiredCount >= 0 || fc.FilePath == LocalRefMarker {
			proxy = true
			// 按次消费或本地引用，强制走服务端鉴权中转
			tokenKey := token.GetSelectToken(fc.Code, jwtSecret, 0)
			downloadURL = fmt.Sprintf("/share/download?key=%s&code=%s", tokenKey, fc.Code)
		} else {
			directURL, err := driver.GetFileURL(ctx, storage.StoredFile{
				StorageID:    fc.StorageID,
				FilePath:     fc.FilePath,
				UUIDFileName: fc.UUIDFileName,
				Code:         fc.Code,
				Prefix:       fc.Prefix,
				Suffix:       fc.Suffix,
			})
			if err != nil || directURL == "" {
				proxy = true
				tokenKey := token.GetSelectToken(fc.Code, jwtSecret, 0)
				downloadURL = fmt.Sprintf("/share/download?key=%s&code=%s", tokenKey, fc.Code)
			} else {
				downloadURL = directURL
			}
		}
	}

	var textVal interface{} = downloadURL
	var contentVal interface{} = nil
	if fc.Text != nil {
		textVal = *fc.Text
		contentVal = *fc.Text
	}

	meta["text"] = textVal
	meta["content"] = contentVal
	meta["download_url"] = downloadURL
	meta["download_via_proxy"] = proxy

	return meta, nil
}
