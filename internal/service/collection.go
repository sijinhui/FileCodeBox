package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/pkg/validator"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const MaxCollectionFiles = 50
const MaxCollectionBytes int64 = 10 << 30

var ErrCollectionPolicy = errors.New("集合仅支持 Local、2–50 个文件、总大小不超过站点集合上限，且仅支持按时间保存")
var ErrCollectionNotReady = errors.New("集合尚未全部上传完成，或已取消、到期、撤回")

type collectionKey struct{}

type CollectionInput struct {
	PublicNote  string                `json:"public_note,omitempty"`
	Files       []CollectionFileInput `json:"files"`
	ExpireValue int                   `json:"expire_value"`
	ExpireStyle string                `json:"expire_style"`
}
type CollectionFileInput struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	Fingerprint string `json:"fingerprint"`
	Capability  string `json:"capability"`
}
type CollectionMemberStatus struct {
	model.CollectionMember
	Checksum *FileChecksum `json:"checksum,omitempty"`
	State    string        `json:"state"`
	Code     string        `json:"code,omitempty"`
}
type CollectionStatus struct {
	model.Collection
	PublicNote string                   `json:"public_note,omitempty"`
	Members    []CollectionMemberStatus `json:"members"`
}

func InitCollection(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, input CollectionInput) (*CollectionStatus, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	management, err := optionalManagementDigest(ctx)
	if err != nil || management == "" {
		return nil, ErrManagementCredential
	}
	if len(input.Files) < 2 || len(input.Files) > MaxCollectionFiles || input.ExpireValue <= 0 ||
		(input.ExpireStyle != "day" && input.ExpireStyle != "hour" && input.ExpireStyle != "minute") {
		return nil, ErrCollectionPolicy
	}
	input.PublicNote, err = NormalizePublicNote(input.PublicNote)
	if err != nil {
		return nil, err
	}
	var total int64
	seen := map[string]bool{identity: true}
	memberIdentities := make([]string, 0, len(input.Files))
	for _, file := range input.Files {
		if file.Size < 0 || file.Size > (1<<40)-total || len(file.Name) > 1024 || len(file.Fingerprint) > 128 {
			return nil, ErrCollectionPolicy
		}
		total += file.Size
		hash, _, err := uploadIdentity(WithUploadCredential(ctx, file.Capability))
		if err != nil || seen[hash] {
			return nil, ErrUploadConflict
		}
		seen[hash] = true
		memberIdentities = append(memberIdentities, hash)
	}
	canonical, _ := json.Marshal([]interface{}{input, management})
	digest := sha256.Sum256(canonical)
	initHash := hex.EncodeToString(digest[:])
	unlock := lockUpload("collection-init:" + identity)
	defer unlock()
	var previous model.Collection
	if err := db.Where("credential_hash = ?", identity).Take(&previous).Error; err == nil {
		if previous.State == UploadCancelled && previous.InitHash == "" {
			return nil, ErrUploadCancelled
		}
		if previous.InitHash != initHash {
			return nil, ErrUploadConflict
		}
		return collectionStatus(db, &previous, true)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if time.Since(issued) >= UploadInitWindow {
		return nil, ErrUploadExpired
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if cfg.FileStorage != "local" {
		return nil, ErrCollectionPolicy
	}
	if total > cfg.CollectionMaxBytes {
		return nil, ErrCollectionPolicy
	}
	if !validator.ValidateExpireStyle(input.ExpireStyle, cfg.ExpireStyle) {
		return nil, ErrUploadExpiryPolicy
	}
	for _, file := range input.Files {
		if file.Size > cfg.UploadSize {
			return nil, ErrUploadSizePolicy
		}
	}
	// Acquire all member init locks in deterministic order BEFORE entering the
	// configuration snapshot or SQLite transaction, preserving global lock order
	// (collection-init -> init:* -> cfgMgr -> SQLite) and preventing AB-BA deadlocks
	// with concurrent single-file init/lookup/cancel requests on the same credential.
	sortedIdentities := append([]string(nil), memberIdentities...)
	sort.Strings(sortedIdentities)
	for _, memberHash := range sortedIdentities {
		unlockMember := lockUpload("init:" + memberHash)
		defer unlockMember()
	}
	// Resolve outside the database transaction; backend resolution may query SQLite.
	resolved, err := storage.Resolve(driver, cfg.StorageID)
	if err != nil {
		return nil, err
	}
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	now := time.Now().UTC()
	collection := model.Collection{PublicNote: input.PublicNote, ID: id, CredentialHash: identity, ManagementHash: management, InitHash: initHash,
		State: UploadUploading, ExpireValue: input.ExpireValue, ExpireStyle: input.ExpireStyle, UploadExpiresAt: now.Add(24 * time.Hour)}
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		if cfg.FileStorage != "local" || total > cfg.CollectionMaxBytes {
			return ErrCollectionPolicy
		}
		if !validator.ValidateExpireStyle(input.ExpireStyle, cfg.ExpireStyle) {
			return ErrUploadExpiryPolicy
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := lockQuota(tx, "collection:"+id); err != nil {
				return err
			}
			if _, _, _, _, err := GetExpireInfo(tx, input.ExpireValue, input.ExpireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType); err != nil {
				return err
			}
			code, err := GenerateUniqueCode(tx, cfg.CodeGenerateType)
			if err != nil {
				return err
			}
			collection.Code = code
			for index, file := range input.Files {
				memberCtx := context.WithValue(WithManagementCredential(WithUploadCredential(ctx, file.Capability), ""), collectionKey{}, id)
				memberCtx = withInitLockHeld(memberCtx, memberIdentities[index])
				// Authorization was checked above; the outer transaction revalidates delivery using tx.
				memberCtx = withFixedUploadPolicy(memberCtx, cfg)
				var uploadID, kind string
				var deadline time.Time
				if cfg.EnableChunk == 1 && file.Size > 0 {
					state, err := InitChunkUpload(memberCtx, tx, cfg, file.Name, file.Size, DefaultChunkSize, file.Fingerprint)
					if err != nil {
						return err
					}
					uploadID, kind, deadline = state.UploadID, "chunk", state.IdleExpiresAt
				} else {
					state, err := InitPresignUpload(memberCtx, tx, cfg, resolved, file.Name, file.Size, input.ExpireValue, input.ExpireStyle)
					if err != nil {
						return err
					}
					uploadID, kind, deadline = state.UploadID, "presign", state.IdleExpiresAt
				}
				collection.UploadExpiresAt = minTime(collection.UploadExpiresAt, deadline)
				member := model.CollectionMember{CollectionID: id, Position: index, UploadID: uploadID, Kind: kind, Name: validator.SanitizeFilename(file.Name), Size: file.Size}
				if err := tx.Create(&member).Error; err != nil {
					return err
				}
			}
			collection.RetainUntil = collection.UploadExpiresAt.Add(UploadResultRetention)
			if err := tx.Create(&collection).Error; err != nil {
				return err
			}
			return tx.Create(&model.PickupReservation{Code: code, PublicationID: id, UploadID: id, State: UploadUploading, RetainUntil: collection.RetainUntil}).Error
		})
	})
	if err != nil {
		return nil, err
	}
	return collectionStatus(db, &collection, true)
}

func collectionStatus(db *gorm.DB, collection *model.Collection, private bool) (*CollectionStatus, error) {
	now := time.Now().UTC()
	if !collection.RetainUntil.After(now) && collection.State != UploadReady {
		return nil, ErrUploadExpired
	}
	result := &CollectionStatus{Collection: *collection, Members: []CollectionMemberStatus{}}
	if collection.State == UploadUploading && !collection.UploadExpiresAt.After(now) {
		result.State = UploadExpired
	}
	if collection.State == UploadReady && collection.ExpiredAt != nil && !collection.ExpiredAt.After(now) {
		result.State = UploadExpired
	}
	if result.State == UploadReady {
		result.PublicNote = collection.PublicNote
	}
	var members []model.CollectionMember
	if err := db.Where("collection_id = ?", collection.ID).Order("position").Find(&members).Error; err != nil {
		return nil, err
	}
	filesByUpload := make(map[string]model.FileCode, len(members))
	sessionsByUpload := make(map[string]model.UploadSession, len(members))
	if len(members) > 0 {
		var files []model.FileCode
		if err := db.Where("collection_id = ?", collection.ID).Find(&files).Error; err != nil {
			return nil, err
		}
		for i := range files {
			filesByUpload[files[i].UploadID] = files[i]
		}
		if len(filesByUpload) < len(members) {
			var sessions []model.UploadSession
			if err := db.Where("collection_id = ?", collection.ID).Find(&sessions).Error; err != nil {
				return nil, err
			}
			for i := range sessions {
				sessionsByUpload[sessions[i].UploadID] = sessions[i]
			}
		}
	}
	for _, member := range members {
		item := CollectionMemberStatus{CollectionMember: member, State: UploadUploading}
		if file, ok := filesByUpload[member.UploadID]; ok {
			item.State = UploadReady
			if collection.State == UploadReady {
				result.UsedCount += file.UsedCount
			}
			if result.State == UploadReady {
				item.Code = file.Code
				item.Checksum = TrustedFileChecksum(&file)
			}
		} else if session, ok := sessionsByUpload[member.UploadID]; ok {
			item.State = effectiveUploadState(&session, now)
		} else {
			item.State = UploadExpired
		}
		if result.State != UploadReady && result.State != UploadUploading {
			item.State = result.State
		}
		if !private {
			item.UploadID = ""
		}
		result.Members = append(result.Members, item)
	}
	return result, nil
}

func CurrentCollection(ctx context.Context, db *gorm.DB) (*CollectionStatus, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	var collection model.Collection
	if err := db.Where("credential_hash = ?", identity).Take(&collection).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if time.Since(issued) >= UploadInitWindow {
				return nil, ErrUploadExpired
			}
			return nil, ErrFileNotFound
		}
		return nil, err
	}
	return collectionStatus(db, &collection, true)
}

func PublicCollection(db *gorm.DB, code, publicationID string) (*CollectionStatus, error) {
	var collection model.Collection
	query := db.Where("code = ?", code)
	if publicationID != "" {
		query = query.Where("id = ?", publicationID)
	}
	if err := query.Take(&collection).Error; err != nil {
		return nil, ErrFileNotFound
	}
	return collectionStatus(db, &collection, false)
}

func requireCollectionUpload(tx *gorm.DB, session *model.UploadSession) error {
	if session.CollectionID == "" {
		return nil
	}
	var collection model.Collection
	if err := tx.Where("id = ? AND state = ? AND upload_expires_at > ?", session.CollectionID, UploadUploading, time.Now().UTC()).Take(&collection).Error; err != nil {
		return ErrCollectionNotReady
	}
	return nil
}

func requireCollectionDownload(tx *gorm.DB, file *model.FileCode) error {
	if file.CollectionID == "" {
		return nil
	}
	var collection model.Collection
	if err := tx.Where("id = ? AND state = ?", file.CollectionID, UploadReady).Take(&collection).Error; err != nil || collection.ExpiredAt == nil || !collection.ExpiredAt.After(time.Now()) {
		return ErrCollectionNotReady
	}
	return nil
}

func PublishCollection(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, publicNotes ...string) (*CollectionStatus, error) {
	current, err := CurrentCollection(ctx, db)
	if err != nil {
		return nil, err
	}
	if err := requireSamePublicNote(current.Collection.PublicNote, publicNotes); err != nil {
		return nil, err
	}
	if current.State == UploadReady {
		return current, nil
	}
	unlock := lockUpload("collection:" + current.ID)
	defer unlock()
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := lockQuota(tx, "collection:"+current.ID); err != nil {
				return err
			}
			var collection model.Collection
			if err := tx.First(&collection, "id = ?", current.ID).Error; err != nil {
				return err
			}
			if collection.State == UploadReady {
				return nil
			}
			if collection.State != UploadUploading || !collection.UploadExpiresAt.After(time.Now().UTC()) {
				return ErrCollectionNotReady
			}
			var total int64
			for _, member := range current.Members {
				if member.Size < 0 || member.Size > cfg.CollectionMaxBytes-total {
					return ErrCollectionPolicy
				}
				total += member.Size
			}
			if !validator.ValidateExpireStyle(collection.ExpireStyle, cfg.ExpireStyle) {
				return ErrUploadExpiryPolicy
			}
			expiry, _, _, _, err := GetExpireInfo(tx, collection.ExpireValue, collection.ExpireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType)
			if err != nil {
				return err
			}
			for _, member := range current.Members {
				var state model.UploadSession
				if err := tx.Where("upload_id = ? AND collection_id = ? AND state = ?", member.UploadID, collection.ID, UploadReady).Take(&state).Error; err != nil {
					return ErrCollectionNotReady
				}
				if err := requireDeliverySession(ctx, tx, &state); err != nil {
					return err
				}
				var file model.FileCode
				if err := tx.Where("upload_id = ? AND collection_id = ? AND revoked_at IS NULL", member.UploadID, collection.ID).Take(&file).Error; err != nil {
					return ErrCollectionNotReady
				}
				if file.Size > cfg.UploadSize {
					return ErrUploadSizePolicy
				}
				if !validator.IsDeclaredTypeAllowed(file.Prefix+file.Suffix, cfg.AllowedFileTypes) {
					return validator.ErrDisallowedType
				}
				if err := checkStagedDeliveryFilePolicy(tx, cfg, &state, file.Prefix+file.Suffix, file.Size); err != nil {
					return err
				}
				reservation := member.Kind + ":" + member.UploadID
				if err := consumeReservedDelivery(tx, reservation, &file); err != nil {
					return err
				}
				if err := ReleaseStorage(tx, reservation); err != nil {
					return err
				}
				if err := tx.Model(&file).Updates(map[string]interface{}{"expired_at": expiry, "expired_count": -1, "delivery_id": file.DeliveryID}).Error; err != nil {
					return err
				}
			}
			usage, err := GetStorageUsage(tx, cfg.StorageLimit)
			if err != nil {
				return err
			}
			if cfg.StorageLimit > 0 && (usage.Used > cfg.StorageLimit || usage.Reserved > cfg.StorageLimit-usage.Used) {
				return ErrStorageQuotaExceeded
			}
			if err := tx.Model(&collection).Updates(map[string]interface{}{"state": UploadReady, "expired_at": expiry, "retain_until": expiry.Add(UploadResultRetention)}).Error; err != nil {
				return err
			}
			return tx.Model(&model.PickupReservation{}).Where("upload_id = ?", collection.ID).Updates(map[string]interface{}{"state": UploadReady, "retain_until": expiry.Add(UploadResultRetention)}).Error
		})
	})
	if err != nil {
		return nil, err
	}
	notifyUploadPublished(ctx)
	return CurrentCollection(ctx, db)
}

func releaseCleanedChunkStorage(tx *gorm.DB, state *model.UploadSession, token string) error {
	if state != nil && state.CollectionID != "" && state.State == UploadReady {
		var count int64
		if err := tx.Model(&model.Collection{}).Where("id = ? AND state = ?", state.CollectionID, UploadUploading).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
	}
	return ReleaseStorage(tx, token)
}
