package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"filecodebox/internal/model"
	"gorm.io/gorm"
)

const (
	DownloadClaimLifetime    = 30 * time.Minute
	DownloadTransferLifetime = 2 * time.Hour
	MaxDownloadClaims        = 16384
	MaxFileDownloadClaims    = 128
)

var (
	ErrDownloadCredential = errors.New("领取凭证无效或不属于此分享")
	ErrDownloadExpired    = errors.New("领取会话已到期，请重新验证取件码")
	ErrDownloadChanged    = errors.New("文件内容版本已改变，不能继续原领取会话")
	ErrDownloadBusy       = errors.New("下载请求繁忙，请稍后重试")
	ErrFileRevoked        = errors.New("分享已撤回")
)

type DownloadAccess struct {
	Claim model.DownloadClaim
	File  model.FileCode
	Token string
}

func NewDownloadClaimToken() (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("c1.%d.%x", time.Now().UnixMilli(), secret), nil
}

func downloadIdentity(raw string) (string, time.Time, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] != "c1" || len(parts[1]) != 13 || len(parts[2]) != 64 {
		return "", time.Time{}, ErrDownloadCredential
	}
	if _, err := hex.DecodeString(parts[2]); err != nil || parts[2] != strings.ToLower(parts[2]) {
		return "", time.Time{}, ErrDownloadCredential
	}
	stamp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, ErrDownloadCredential
	}
	issued := time.UnixMilli(stamp).UTC()
	if issued.After(time.Now().UTC().Add(5 * time.Minute)) {
		return "", time.Time{}, ErrDownloadCredential
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), issued, nil
}

func downloadFileVersion(fc *model.FileCode) string {
	parts := []interface{}{fc.ID, fc.Code, fc.CreatedAt.UTC(), fc.Size, fc.FileHash, fc.Text}
	if fc.Text == nil {
		// Text lives in SQLite. Startup may bind its formerly empty storage ID
		// while migrating legacy objects; that does not change the text body.
		// Physical files must still bind their backend and exact object path.
		parts = append(parts, fc.StorageID, fc.FilePath, fc.UUIDFileName)
	}
	value, _ := json.Marshal(parts)
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func validateDownloadAccess(access *DownloadAccess, now time.Time) error {
	if access.File.RevokedAt != nil {
		return ErrFileRevoked
	}
	if !access.Claim.ExpiresAt.After(now) {
		return ErrDownloadExpired
	}
	if access.File.ExpiredAt != nil && !access.File.ExpiredAt.After(now) {
		return ErrFileExpired
	}
	if access.Claim.FileVersion != downloadFileVersion(&access.File) {
		return ErrDownloadChanged
	}
	if access.File.ExpiredCount == 0 && access.Claim.ActivatedAt == nil {
		return ErrFileExpired
	}
	return nil
}

func requirePublication(tx *gorm.DB, file *model.FileCode, code string, publicationIDs []string) error {
	if len(publicationIDs) == 0 || publicationIDs[0] == "" {
		return nil
	}
	if file.CollectionID != "" {
		if file.CollectionID != publicationIDs[0] {
			return ErrFileNotFound
		}
		return nil
	}
	var bound int64
	if err := tx.Model(&model.PickupReservation{}).Where("code = ? AND publication_id = ? AND file_id = ?", code, publicationIDs[0], file.ID).Count(&bound).Error; err != nil {
		return err
	}
	if bound != 1 {
		return ErrFileNotFound
	}
	return nil
}

// CreateDownloadClaim does not reserve or consume a retrieval. Each first body
// competes atomically for the remaining count; pending claims grant no priority.
// New clients save raw before making the request, so text-response loss is also
// recoverable. Legacy callers receive a fresh credential in the response/link.
func CreateDownloadClaim(ctx context.Context, db *gorm.DB, code, raw string, publicationIDs ...string) (*DownloadAccess, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if raw == "" {
		var err error
		raw, err = NewDownloadClaimToken()
		if err != nil {
			return nil, err
		}
	}
	digest, issued, err := downloadIdentity(raw)
	if err != nil {
		return nil, err
	}
	unlock := lockUpload("claim-init:" + digest)
	defer unlock()
	fc, err := GetCodeFileByCode(db, code, false)
	if err != nil {
		return nil, err
	}
	gate, release := acquireFileGate(db, fc.ID)
	defer release()
	gate.mu.Lock()
	defer gate.mu.Unlock()
	access := &DownloadAccess{Token: raw}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Take the SQLite write lock before checking global and per-file caps.
		if err := tx.Exec("UPDATE file_codes SET used_count = used_count WHERE id = ?", fc.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&access.File, fc.ID).Error; err != nil {
			return err
		}
		if err := requirePublication(tx, &access.File, code, publicationIDs); err != nil {
			return err
		}
		if err := requireCollectionDownload(tx, &access.File); err != nil {
			return err
		}
		now := time.Now().UTC()
		err := tx.Where("token_hash = ?", digest).Take(&access.Claim).Error
		if err == nil {
			if access.Claim.FileID != fc.ID {
				return ErrDownloadCredential
			}
			return validateDownloadAccess(access, now)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if now.Sub(issued) >= UploadInitWindow {
			return ErrDownloadExpired
		}
		if access.File.IsExpired(now) {
			return ErrFileExpired
		}
		var total, perFile int64
		if err := tx.Model(&model.DownloadClaim{}).Where("expires_at > ?", now).Count(&total).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.DownloadClaim{}).Where("file_id = ? AND expires_at > ?", fc.ID, now).Count(&perFile).Error; err != nil {
			return err
		}
		if total >= MaxDownloadClaims || perFile >= MaxFileDownloadClaims {
			return ErrDownloadBusy
		}
		expiry := now.Add(DownloadClaimLifetime)
		if access.File.ExpiredAt != nil && access.File.ExpiredAt.Before(expiry) {
			expiry = *access.File.ExpiredAt
		}
		access.Claim = model.DownloadClaim{TokenHash: digest, FileID: fc.ID, FileVersion: downloadFileVersion(&access.File), ExpiresAt: expiry}
		return tx.Create(&access.Claim).Error
	})
	if err != nil {
		return nil, err
	}
	return access, nil
}

func GetDownloadClaim(ctx context.Context, db *gorm.DB, code, raw string, publicationIDs ...string) (*DownloadAccess, error) {
	digest, issued, err := downloadIdentity(raw)
	if err != nil {
		return nil, err
	}
	access := &DownloadAccess{Token: raw}
	// Read the claim and share from one SQLite snapshot. A concurrent first
	// body must not combine an old pending claim with a newly exhausted share.
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("token_hash = ?", digest).Take(&access.Claim).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if time.Since(issued) >= UploadInitWindow {
					return ErrDownloadExpired
				}
				return ErrDownloadCredential
			}
			return err
		}
		if err := tx.First(&access.File, access.Claim.FileID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrFileNotFound
			}
			return err
		}
		if strings.TrimSpace(code) != access.File.Code {
			return ErrDownloadCredential
		}
		if err := requirePublication(tx, &access.File, code, publicationIDs); err != nil {
			return err
		}
		if err := requireCollectionDownload(tx, &access.File); err != nil {
			return err
		}
		return validateDownloadAccess(access, time.Now().UTC())
	})
	if err != nil {
		return nil, err
	}
	return access, nil
}

func DownloadClaimURL(access *DownloadAccess) string {
	query := url.Values{"code": {access.File.Code}, "claim": {access.Token}}
	return "/share/download?" + query.Encode()
}

// Activate executes after HTTP conditions/ranges and storage opening succeed,
// immediately before committing a 200/206 response header. A single activated
// claim may serve several parallel ranges without consuming another count.
func (read *FileRead) Activate() error {
	if err := read.Context.Err(); err != nil {
		return err
	}
	if read.checkVersion != nil {
		if err := read.checkVersion(); err != nil {
			return err
		}
	}
	read.gate.mu.Lock()
	defer read.gate.mu.Unlock()
	var file model.FileCode
	var claim model.DownloadClaim
	newActivation := false
	err := read.db.WithContext(read.Context).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE file_codes SET used_count = used_count WHERE id = ?", read.File.ID).Error; err != nil {
			return err
		}
		if err := tx.First(&file, read.File.ID).Error; err != nil {
			return ErrFileNotFound
		}
		if read.collection != nil {
			if err := read.collection.validate(tx, &file); err != nil {
				return err
			}
		} else if err := requireCollectionDownload(tx, &file); err != nil {
			return err
		}
		if file.RevokedAt != nil {
			return ErrFileRevoked
		}
		if downloadFileVersion(&file) != read.fileVersion {
			return ErrDownloadChanged
		}
		if read.collection != nil {
			// One internal authorization per member of this bounded ZIP. It is
			// never exported as a reusable claim or renewed after expiry.
			before := file.UsedCount
			err := read.collection.activate(tx, &file)
			newActivation = err == nil && file.UsedCount > before
			return err
		}
		if read.Access == nil {
			return nil
		} // Administrator reads never consume.
		if err := tx.First(&claim, read.Access.Claim.ID).Error; err != nil {
			return ErrDownloadExpired
		}
		if claim.ObjectVersion != read.objectVersion || claim.FileVersion != read.fileVersion {
			return ErrDownloadChanged
		}
		if claim.ActivatedAt != nil {
			// An already authorized read may finish after natural expiry, but
			// was admitted before both fixed deadlines and remains time bounded.
			if !claim.ExpiresAt.After(read.startedAt) {
				return ErrDownloadExpired
			}
			if file.ExpiredAt != nil && !file.ExpiredAt.After(read.startedAt) {
				return ErrFileExpired
			}
			return nil
		}
		now := time.Now().UTC()
		if !claim.ExpiresAt.After(now) {
			return ErrDownloadExpired
		}
		result := tx.Model(&model.FileCode{}).Where("id = ? AND revoked_at IS NULL AND expired_count != 0 AND (expired_at IS NULL OR expired_at > ?)", file.ID, now).
			Updates(map[string]interface{}{"expired_count": gorm.Expr("CASE WHEN expired_count > 0 THEN expired_count - 1 ELSE expired_count END"), "used_count": gorm.Expr("used_count + 1")})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrFileExpired
		}
		activation := tx.Model(&model.DownloadClaim{}).Where("id = ? AND activated_at IS NULL AND expires_at > ?", claim.ID, now).Update("activated_at", now)
		if activation.Error != nil {
			return activation.Error
		}
		if activation.RowsAffected != 1 {
			return ErrDownloadExpired
		}
		file.UsedCount++
		if file.ExpiredCount > 0 {
			file.ExpiredCount--
		}
		claim.ActivatedAt = &now
		newActivation = true
		return nil
	})
	if err == nil {
		if newActivation {
			mode := "file"
			if file.Text != nil {
				mode = "text"
			}
			if read.collection != nil {
				mode = "zip"
			}
			observeShareEvent(read.db, model.ShareEvent{Subject: eventSubject(&file), FileID: file.ID, ClaimID: claim.ID, Kind: "claim_activated", Mode: mode})
		}
		read.File = file
		if read.collection != nil {
			read.collection.mu.Lock()
			read.collection.activated[file.ID] = true
			read.collection.mu.Unlock()
		}
		if read.Access != nil {
			read.Access.File, read.Access.Claim = file, claim
		}
	}
	return err
}
