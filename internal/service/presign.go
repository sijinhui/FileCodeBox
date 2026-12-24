package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/pkg/validator"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	PresignSessionExpiresSeconds = 900
	PresignTransferTimeout       = 10 * time.Minute
	presignDrainTimeout          = 30 * time.Second
)

type presignCoordinatorKey struct {
	db *sql.DB
	id string
}

type presignCoordinator struct {
	mu        sync.Mutex
	active    context.CancelFunc
	exclusive bool
	drained   chan struct{}
	users     int // guarded by presignCoordinators, not mu
}

var presignCoordinators = struct {
	sync.Mutex
	entries map[presignCoordinatorKey]*presignCoordinator
}{entries: make(map[presignCoordinatorKey]*presignCoordinator)}

func retainPresignCoordinator(db *gorm.DB, id string) (*presignCoordinator, func(), error) {
	conn, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	key := presignCoordinatorKey{conn, id}
	presignCoordinators.Lock()
	entry := presignCoordinators.entries[key]
	if entry == nil {
		entry = &presignCoordinator{drained: make(chan struct{})}
		close(entry.drained)
		presignCoordinators.entries[key] = entry
	}
	entry.users++
	presignCoordinators.Unlock()
	return entry, func() {
		presignCoordinators.Lock()
		defer presignCoordinators.Unlock()
		entry.users--
		if entry.users == 0 {
			delete(presignCoordinators.entries, key)
		}
	}, nil
}

type presignBarrier struct {
	entry   *presignCoordinator
	drop    func()
	drained <-chan struct{}
}

// blockPresignWrite aborts any active proxy upload stream for id without waiting
// on a mutex held across storage I/O. Revocation must already be durable in DB.
func blockPresignWrite(db *gorm.DB, id string) (*presignBarrier, error) {
	entry, drop, err := retainPresignCoordinator(db, id)
	if err != nil {
		return nil, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.exclusive {
		drop()
		return nil, ErrUploadBusy
	}
	entry.exclusive = true
	if entry.active != nil {
		entry.active()
	}
	return &presignBarrier{entry: entry, drop: drop, drained: entry.drained}, nil
}

func (b *presignBarrier) close() {
	b.entry.mu.Lock()
	b.entry.exclusive = false
	b.entry.mu.Unlock()
	b.drop()
}

func (b *presignBarrier) wait(ctx context.Context) bool {
	select {
	case <-b.drained:
		return true
	default:
	}
	waitCtx, cancel := context.WithTimeout(ctx, presignDrainTimeout)
	defer cancel()
	select {
	case <-b.drained:
		return true
	case <-waitCtx.Done():
		return false
	}
}

func presignInactiveError(db *gorm.DB, stateID uint) error {
	var current model.UploadSession
	if err := db.First(&current, stateID).Error; err == nil {
		switch current.State {
		case UploadCancelled, UploadFailed:
			return ErrUploadCancelled
		case UploadReady:
			return ErrUploadCompleted
		}
	}
	return ErrUploadExpired
}

var ErrUploadDirectUnavailable = errors.New("直传对象尚不可用或该会话仅支持代理上传")

type PresignStatusResult struct {
	ProtocolVersion       int        `json:"protocol_version"`
	UploadID              string     `json:"upload_id"`
	State                 string     `json:"state"`
	FileName              string     `json:"file_name,omitempty"`
	FileSize              int64      `json:"file_size"`
	Mode                  string     `json:"mode"`
	DirectUploadSupported bool       `json:"direct_upload_supported"`
	UploadURL             string     `json:"upload_url,omitempty"`
	ProxyUploadURL        string     `json:"proxy_upload_url,omitempty"`
	LegacyProxyUploadURL  string     `json:"legacy_proxy_upload_url,omitempty"`
	ExpiresIn             int        `json:"expires_in"`
	CreatedAt             time.Time  `json:"created_at"`
	ExpiresAt             time.Time  `json:"expires_at"`
	IdleExpiresAt         time.Time  `json:"idle_expires_at"`
	AbsoluteExpiresAt     time.Time  `json:"absolute_expires_at"`
	RetainUntil           time.Time  `json:"retain_until"`
	IsExpired             bool       `json:"is_expired"`
	CleanupPending        bool       `json:"cleanup_pending"`
	Code                  string     `json:"code,omitempty"`
	Name                  string     `json:"name,omitempty"`
	ExpiredAt             *time.Time `json:"expired_at"`
	ExpiredCount          int        `json:"expired_count"`
}

type PresignInitResult = PresignStatusResult

func presignFileRules(cfg config.DynamicConfig, session *model.PresignUploadSession) error {
	if session.FileSize < 0 || session.FileSize > cfg.UploadSize {
		return ErrUploadSizePolicy
	}
	if !validator.IsDeclaredTypeAllowed(session.FileName, cfg.AllowedFileTypes) {
		return validator.ErrDisallowedType
	}
	if session.ExpireValue <= 0 || !validator.ValidateExpireStyle(session.ExpireStyle, cfg.ExpireStyle) {
		return ErrUploadExpiryPolicy
	}
	return nil
}

// InitPresignUpload reserves an authenticated session. The web client may
// additionally negotiate a PUT URL for an isolated staging object.
func InitPresignUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, fileName string, fileSize int64, expireValue int, expireStyle string, publicNotes ...string) (*PresignInitResult, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if len(fileName) > 1024 {
		return nil, ErrUploadConflict
	}
	name := validator.SanitizeFilename(fileName)
	managementHash, err := optionalManagementDigest(ctx)
	if err != nil {
		return nil, err
	}
	note, err := optionalPublicNote(publicNotes)
	if err != nil {
		return nil, err
	}
	params, _ := json.Marshal([]interface{}{name, fileSize, expireValue, expireStyle})
	if managementHash != "" {
		params = append(params, []byte(managementHash)...)
	}
	digest := sha256.Sum256(appendPublicNote(params, note))
	initHash := hex.EncodeToString(digest[:])
	unlock := lockUploadInit(ctx, identity)
	defer unlock()
	var previous model.UploadSession
	err = db.Where("credential_hash = ?", identity).Take(&previous).Error
	if err == nil {
		if previous.Kind == "presign" && previous.InitHash == "" && previous.State == UploadCancelled {
			return nil, ErrUploadCancelled
		}
		if previous.Kind != "presign" || previous.InitHash != initHash {
			return nil, ErrUploadConflict
		}
		if err := requireDeliverySession(ctx, db, &previous); err != nil {
			return nil, err
		}
		if !previous.RetainUntil.After(time.Now().UTC()) {
			return nil, ErrUploadExpired
		}
		if previous.State != UploadReady {
			if err := requireActiveUpload(&previous); err != nil {
				return nil, err
			}
			if _, err := currentUploadConfig(ctx, cfg); err != nil {
				return nil, err
			}
		}
		return presignStatus(db, &previous)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
	if now.Sub(issued) >= UploadInitWindow {
		return nil, ErrUploadExpired
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := storage.Resolve(driver, cfg.StorageID); err != nil {
		return nil, err
	}
	uploadID := strings.ReplaceAll(uuid.NewString(), "-", "")
	_, _, _, _, savePath := BuildFilePath(name, uploadID, cfg.StoragePath)
	deadline := now.Add(PresignSessionExpiresSeconds * time.Second)
	session := model.PresignUploadSession{StorageID: cfg.StorageID, UploadID: uploadID,
		FileName: name, FileSize: fileSize, SavePath: savePath, Mode: "proxy",
		ExpireValue: expireValue, ExpireStyle: expireStyle, ExpiresAt: deadline}
	if err := presignFileRules(cfg, &session); err != nil {
		return nil, err
	}
	// Validate retention before reserving any capacity; no share is created here.
	if _, _, _, _, err := GetExpireInfo(db, expireValue, expireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType); err != nil {
		return nil, err
	}
	state := model.UploadSession{PublicNote: note, ManagementHash: managementHash, UploadID: uploadID, Kind: "presign", CredentialHash: identity, InitHash: initHash,
		State: UploadUploading, IdleExpiresAt: deadline, AbsoluteExpiresAt: deadline, RetainUntil: deadline.Add(UploadResultRetention)}
	state.CollectionID, _ = ctx.Value(collectionKey{}).(string)
	if err := bindDeliverySession(ctx, db, cfg, &state); err != nil {
		return nil, err
	}
	session.ExpiresAt = state.IdleExpiresAt
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		if err := presignFileRules(cfg, &session); err != nil {
			return err
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := lockQuota(tx, "presign:"+uploadID); err != nil {
				return err
			}
			if err := bindDeliverySession(ctx, tx, cfg, &state); err != nil {
				return err
			}
			session.ExpiresAt = state.IdleExpiresAt
			if err := captureDeliveryFilePolicy(ctx, tx, cfg, &state, name, fileSize); err != nil {
				return err
			}
			if err := reserveUploadStorage(ctx, tx, "presign:"+uploadID, fileSize, PresignSessionExpiresSeconds, cfg.StorageLimit, &state); err != nil {
				return err
			}
			if err := tx.Create(&session).Error; err != nil {
				return err
			}
			return tx.Create(&state).Error
		})
	})
	if err != nil {
		return nil, err
	}
	return presignStatus(db, &state)
}

func loadPresignSession(db *gorm.DB, uploadID string) (*model.PresignUploadSession, error) {
	var session model.PresignUploadSession
	if err := db.Where("upload_id = ?", uploadID).Take(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	return &session, nil
}

// GetValidPresignSession never accepts an ID or a form-cleanup record as authority.
func GetValidPresignSession(ctx context.Context, db *gorm.DB, uploadID, expectedMode string) (*model.PresignUploadSession, error) {
	state, err := getUploadSession(ctx, db, uploadID, "presign")
	if err != nil {
		return nil, err
	}
	if err := requireDeliverySession(ctx, db, state); err != nil {
		return nil, err
	}
	if err := requireActiveUpload(state); err != nil {
		return nil, err
	}
	session, err := loadPresignSession(db, uploadID)
	if err != nil {
		return nil, err
	}
	if session.IsExpired(time.Now().UTC()) {
		return nil, ErrUploadExpired
	}
	if session.Mode == "form" {
		return nil, ErrUploadCredential
	}
	if session.Mode != "proxy" || (expectedMode != "" && expectedMode != session.Mode) {
		return nil, ErrUploadDirectUnavailable
	}
	return session, nil
}

// CheckPresignUpload is called before parsing or reading the upload body.
func CheckPresignUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, uploadID string) (*model.PresignUploadSession, error) {
	session, err := GetValidPresignSession(ctx, db, uploadID, "proxy")
	if err != nil {
		return nil, err
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := presignFileRules(cfg, session); err != nil {
		return nil, err
	}
	state, err := getUploadSession(ctx, db, uploadID, "presign")
	if err != nil {
		return nil, err
	}
	if err := checkDeliveryFilePolicy(db, cfg, state, "", nil); err != nil {
		return nil, err
	}
	return session, nil
}

// CommitProxyUpload streams exactly one object, then rechecks live policy and
// atomically publishes its share and durable result. Replays do not read a body.
// Body streaming and storage I/O run outside lockUpload so concurrent cancel or
// cleanup can persist revocation immediately and abort the in-flight transfer.
func CommitProxyUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, session *model.PresignUploadSession, r io.Reader, actualSize int64, contentType string) (string, error) {
	if session == nil {
		return "", ErrSessionNotFound
	}
	uploadID := session.UploadID
	ctx, cancel := context.WithTimeout(ctx, PresignTransferTimeout)
	defer cancel()
	ctx, stopDelivery := BeginDeliveryOperation(ctx, db)
	defer stopDelivery()

	entry, drop, err := retainPresignCoordinator(db, uploadID)
	if err != nil {
		return "", err
	}
	defer drop()

	entry.mu.Lock()
	state, err := getUploadSession(ctx, db, uploadID, "presign")
	if err != nil {
		entry.mu.Unlock()
		return "", err
	}
	if err := requireDeliverySession(ctx, db, state); err != nil {
		entry.mu.Unlock()
		return "", err
	}
	if state.State == UploadReady {
		entry.mu.Unlock()
		return state.ResultCode, nil
	}
	if entry.exclusive || entry.active != nil {
		entry.mu.Unlock()
		return "", ErrUploadBusy
	}
	session, err = CheckPresignUpload(ctx, db, cfg, uploadID)
	if err != nil {
		entry.mu.Unlock()
		return "", err
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		entry.mu.Unlock()
		return "", err
	}
	if actualSize != session.FileSize {
		entry.mu.Unlock()
		return "", ErrUploadSizeMismatch
	}
	entry.active = cancel
	entry.drained = make(chan struct{})
	entry.mu.Unlock()
	defer func() {
		entry.mu.Lock()
		entry.active = nil
		close(entry.drained)
		entry.mu.Unlock()
	}()

	input, err := prepareUpload(cfg, session.FileName, contentType, r, actualSize)
	if err != nil {
		return "", err
	}
	if err := checkDeliveryFilePolicy(db, cfg, state, contentType, input.head); err != nil {
		return "", err
	}
	driver, err = storage.Resolve(driver, session.StorageID)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", presignCancelError(db, state.ID, err)
	}
	now := time.Now().UTC()
	ttlSeconds := max(1, min(PresignSessionExpiresSeconds, int(session.ExpiresAt.Sub(now).Seconds())+1))
	if err := ReserveStorage(db, "presign:"+session.UploadID, session.FileSize, ttlSeconds, cfg.StorageLimit); err != nil {
		return "", err
	}
	update := db.Model(&model.UploadSession{}).Where("id = ? AND state IN ? AND idle_expires_at > ? AND absolute_expires_at > ?",
		state.ID, []string{UploadUploading, UploadVerifying}, now, now).Update("state", UploadVerifying)
	if update.Error != nil {
		return "", update.Error
	}
	if update.RowsAffected != 1 {
		return "", presignInactiveError(db, state.ID)
	}
	stored := storage.StoredFile{FilePath: filepath.Dir(session.SavePath), UUIDFileName: filepath.Base(session.SavePath)}
	rollback := func(cause error) (string, error) {
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		// Metadata and the reservation survive even when deletion fails.
		return "", errors.Join(cause, driver.DeleteFile(cleanupCtx, stored))
	}
	wholeHash := sha256.New()
	if err := driver.SaveFile(ctx, io.TeeReader(input, wholeHash), session.SavePath, contentType); err != nil {
		if errors.Is(err, context.Canceled) {
			err = presignCancelError(db, state.ID, err)
		}
		return rollback(err)
	}
	if err := input.finish(); err != nil {
		return rollback(err)
	}
	if err := ctx.Err(); err != nil {
		return rollback(presignCancelError(db, state.ID, err))
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return rollback(err)
	}
	if err := presignFileRules(cfg, session); err != nil {
		return rollback(err)
	}
	if err := validator.ValidateFileMagic(session.FileName, contentType, input.head, cfg.AllowedFileTypes); err != nil {
		return rollback(err)
	}
	var file *model.FileCode
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		if err := presignFileRules(cfg, session); err != nil {
			return err
		}
		if err := validator.ValidateFileMagic(session.FileName, contentType, input.head, cfg.AllowedFileTypes); err != nil {
			return err
		}
		var err error
		file, err = presignFile(db, cfg, session)
		if err != nil {
			return err
		}
		file.FileHash = hex.EncodeToString(wholeHash.Sum(nil))
		file.HashSource, file.PublicNote = ServerSHA256Source, state.PublicNote
		return commitPresignFile(db, cfg, session, state, file, contentType, input.head)
	})
	if err != nil {
		return rollback(err)
	}

	notifyUploadPublished(ctx)
	return file.Code, nil
}

func presignCancelError(db *gorm.DB, stateID uint, fallback error) error {
	var current model.UploadSession
	if err := db.First(&current, stateID).Error; err == nil {
		switch current.State {
		case UploadCancelled, UploadFailed:
			return ErrUploadCancelled
		case UploadExpired:
			return ErrUploadExpired
		}
	}
	return fallback
}

func presignFile(db *gorm.DB, cfg config.DynamicConfig, session *model.PresignUploadSession) (*model.FileCode, error) {
	expiredAt, expiredCount, usedCount, code, err := GetExpireInfo(db, session.ExpireValue, session.ExpireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType)
	if err != nil {
		return nil, err
	}
	filename := filepath.Base(session.SavePath)
	suffix := filepath.Ext(filename)
	return &model.FileCode{StorageID: session.StorageID, Code: code, Prefix: strings.TrimSuffix(filename, suffix), Suffix: suffix,
		UUIDFileName: filename, FilePath: filepath.Dir(session.SavePath), Size: session.FileSize,
		ExpiredAt: expiredAt, ExpiredCount: expiredCount, UsedCount: usedCount, UploadID: session.UploadID}, nil
}

func commitPresignFile(db *gorm.DB, cfg config.DynamicConfig, session *model.PresignUploadSession, state *model.UploadSession, file *model.FileCode, contentType string, head []byte) error {
	return commitReservedFile(db, "presign:"+session.UploadID, cfg.StorageLimit, file, func(tx *gorm.DB) error {
		if err := sealDeliveryFilePolicy(tx, cfg, state, session.FileName, file.Size, contentType, head); err != nil {
			return err
		}
		now := time.Now().UTC()
		update := tx.Model(&model.UploadSession{}).Where("id = ? AND state = ? AND idle_expires_at > ? AND absolute_expires_at > ?",
			state.ID, UploadVerifying, now, now).Updates(map[string]interface{}{
			"state": UploadReady, "result_code": file.Code, "result_name": session.FileName,
			"result_expired_at": file.ExpiredAt, "result_expired_count": file.ExpiredCount,
			"retain_until": now.Add(UploadResultRetention), "cleanup_pending": false})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return presignInactiveError(tx, state.ID)
		}
		removed := tx.Where("upload_id = ?", session.UploadID).Delete(&model.PresignUploadSession{})
		if removed.Error != nil {
			return removed.Error
		}
		if removed.RowsAffected != 1 {
			return ErrSessionNotFound
		}
		return nil
	})
}

// ConfirmDirectUpload preserves the endpoint but never publishes an object
// reachable by an unrevocable legacy PUT URL. A completed result is replayable.
func ConfirmDirectUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, session *model.PresignUploadSession, publicNotes ...string) (string, error) {
	if session == nil {
		return "", ErrSessionNotFound
	}
	state, err := getUploadSession(ctx, db, session.UploadID, "presign")
	if err != nil {
		return "", err
	}
	if err := requireDeliverySession(ctx, db, state); err != nil {
		return "", err
	}
	if err := requireSamePublicNote(state.PublicNote, publicNotes); err != nil {
		return "", err
	}
	if state.State == UploadReady {
		return state.ResultCode, nil
	}
	if err := requireActiveUpload(state); err != nil {
		return "", err
	}
	if _, err := currentUploadConfig(ctx, cfg); err != nil {
		return "", err
	}
	return publishStaged(ctx, db, cfg, driver, session.UploadID)
}

func GetPresignStatus(ctx context.Context, db *gorm.DB, uploadID string) (*PresignStatusResult, error) {
	state, err := getUploadSession(ctx, db, uploadID, "presign")
	if err != nil {
		return nil, err
	}
	return presignStatus(db, state)
}

func presignStatus(db *gorm.DB, state *model.UploadSession) (*PresignStatusResult, error) {
	now := time.Now().UTC()
	effective := effectiveUploadState(state, now)
	result := &PresignStatusResult{ProtocolVersion: UploadProtocolVersion, UploadID: state.UploadID, State: effective,
		Mode: "proxy", CreatedAt: state.CreatedAt, ExpiresAt: state.IdleExpiresAt, IdleExpiresAt: state.IdleExpiresAt,
		AbsoluteExpiresAt: state.AbsoluteExpiresAt, RetainUntil: state.RetainUntil, IsExpired: effective == UploadExpired,
		CleanupPending: state.CleanupPending, Code: state.ResultCode, Name: state.ResultName,
		ExpiredAt: state.ResultExpiredAt, ExpiredCount: state.ResultExpiredCount}
	if state.State == UploadReady {
		return result, nil
	}
	session, err := loadPresignSession(db, state.UploadID)
	if errors.Is(err, ErrSessionNotFound) {
		if state.State == UploadCancelled || state.State == UploadExpired || state.State == UploadFailed {
			return result, nil
		}
		var current model.UploadSession
		if err := db.First(&current, state.ID).Error; err != nil {
			return nil, err
		}
		if current.State != state.State {
			return presignStatus(db, &current)
		}
	}
	if err != nil {
		return nil, err
	}
	result.FileName, result.FileSize = session.FileName, session.FileSize
	if effective == UploadUploading || effective == UploadVerifying {
		if _, err := stagedUpload(db, state.UploadID); err == nil {
			result.Mode = "direct"
			result.DirectUploadSupported = true
		} else if !errors.Is(err, ErrUploadDirectUnavailable) {
			return nil, err
		}
		result.ExpiresIn = max(0, int(time.Until(state.IdleExpiresAt).Seconds()))
		result.ProxyUploadURL = fmt.Sprintf("/presign/upload/proxy/%s", session.UploadID)
		result.LegacyProxyUploadURL = fmt.Sprintf("/api/presign/upload/proxy/%s", session.UploadID)
		result.UploadURL = result.ProxyUploadURL
	}
	return result, nil
}

func LookupPresignUpload(ctx context.Context, db *gorm.DB) (*PresignStatusResult, error) {
	digest, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	unlock := lockUpload("init:" + digest)
	defer unlock()
	var state model.UploadSession
	if err := db.Where("credential_hash = ? AND kind = ?", digest, "presign").Take(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if time.Since(issued) >= UploadInitWindow {
				return nil, ErrUploadExpired
			}
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	return GetPresignStatus(ctx, db, state.UploadID)
}

func CancelCurrentPresignUpload(ctx context.Context, db *gorm.DB, driver storage.Driver) (*PresignStatusResult, error) {
	digest, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	unlock := lockUpload("init:" + digest)
	defer unlock()
	var state model.UploadSession
	err = db.Where("credential_hash = ?", digest).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		now := time.Now().UTC()
		if now.Sub(issued) >= UploadInitWindow {
			return nil, ErrUploadExpired
		}
		state = model.UploadSession{UploadID: strings.ReplaceAll(uuid.NewString(), "-", ""), Kind: "presign",
			CredentialHash: digest, State: UploadCancelled, IdleExpiresAt: now, AbsoluteExpiresAt: now, RetainUntil: now.Add(UploadResultRetention)}
		if err := db.Create(&state).Error; err != nil {
			return nil, err
		}
		return presignStatus(db, &state)
	}
	if err != nil {
		return nil, err
	}
	if state.Kind != "presign" {
		return nil, ErrUploadCredential
	}
	if err := CancelPresignUpload(ctx, db, driver, state.UploadID); err != nil {
		return nil, err
	}
	return GetPresignStatus(ctx, db, state.UploadID)
}

// CancelPresignUpload commits revocation before aborting any in-flight stream
// and attempting physical cleanup.
func CancelPresignUpload(ctx context.Context, db *gorm.DB, driver storage.Driver, uploadID string) error {
	unlock := lockUpload("presign:" + uploadID)
	defer unlock()
	state, err := getUploadSession(ctx, db, uploadID, "presign")
	if err != nil {
		return err
	}
	if state.State == UploadReady {
		return ErrUploadCompleted
	}
	if state.State == UploadUploading || state.State == UploadVerifying {
		terminal := UploadCancelled
		if effectiveUploadState(state, time.Now().UTC()) == UploadExpired {
			terminal = UploadExpired
		}
		if err := markUploadTerminal(db, state, terminal); err != nil {
			if errors.Is(err, ErrUploadConflict) {
				if current, reloadErr := getUploadSession(ctx, db, uploadID, "presign"); reloadErr == nil {
					state = current
					if state.State == UploadReady {
						return ErrUploadCompleted
					}
					if state.State == UploadCancelled || state.State == UploadExpired || state.State == UploadFailed {
						err = nil
					}
				}
			}
			if err != nil {
				return err
			}
		}
	}
	barrier, err := blockPresignWrite(db, uploadID)
	if err != nil {
		slog.Warn(fmt.Sprintf("预签名上传已终止，等待重试清理 upload_id=%s: %v", uploadID, err))
		return nil
	}
	defer barrier.close()
	if !barrier.wait(ctx) {
		slog.Warn(fmt.Sprintf("预签名上传已终止，在途写入尚未退出，等待后台重试清理 upload_id=%s", uploadID))
		return nil
	}
	if err := cleanPresignObjects(ctx, db, driver, uploadID, state); err != nil {
		slog.Warn(fmt.Sprintf("预签名上传已终止，等待重试清理 upload_id=%s: %v", uploadID, err))
	}
	return nil
}

// CleanupPresignUpload is the privileged scheduler path, including legacy and
// internal form records. The caller cannot use it as a public upload operation.
func CleanupPresignUpload(ctx context.Context, db *gorm.DB, driver storage.Driver, uploadID string) error {
	unlock := lockUpload("presign:" + uploadID)
	defer unlock()
	var state model.UploadSession
	err := db.Where("upload_id = ? AND kind = ?", uploadID, "presign").Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		session, err := loadPresignSession(db, uploadID)
		if errors.Is(err, ErrSessionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !session.IsExpired(time.Now().UTC()) {
			return nil
		}
		barrier, err := blockPresignWrite(db, uploadID)
		if err != nil {
			return err
		}
		defer barrier.close()
		if !barrier.wait(ctx) {
			return ErrUploadBusy
		}
		return cleanPresignObjects(ctx, db, driver, uploadID, nil)
	}
	if err != nil {
		return err
	}
	if state.State == UploadUploading || state.State == UploadVerifying {
		if effectiveUploadState(&state, time.Now().UTC()) != UploadExpired {
			return nil
		}
		if err := markUploadTerminal(db, &state, UploadExpired); err != nil {
			if errors.Is(err, ErrUploadConflict) {
				if reloadErr := db.First(&state, state.ID).Error; reloadErr == nil &&
					(state.State == UploadReady || state.State == UploadCancelled || state.State == UploadExpired || state.State == UploadFailed) {
					err = nil
				}
			}
			if err != nil {
				return err
			}
		}
	}
	barrier, err := blockPresignWrite(db, uploadID)
	if err != nil {
		return err
	}
	defer barrier.close()
	if !barrier.wait(ctx) {
		return ErrUploadBusy
	}
	return cleanPresignObjects(ctx, db, driver, uploadID, &state)
}

func cleanPresignObjects(ctx context.Context, db *gorm.DB, driver storage.Driver, uploadID string, state *model.UploadSession) error {
	session, err := loadPresignSession(db, uploadID)
	if err != nil && !errors.Is(err, ErrSessionNotFound) {
		return err
	}
	if session != nil && (state == nil || state.State != UploadReady) {
		// Old metadata can coexist with an already published share after an
		// upgrade. Never delete that share's object while reclaiming metadata.
		var published int64
		if err := db.Model(&model.FileCode{}).Where("upload_id = ?", uploadID).Count(&published).Error; err != nil {
			return err
		}
		if published == 0 {
			resolved, err := storage.Resolve(driver, session.StorageID)
			if err != nil {
				return err
			}
			if err := resolved.DeleteFile(ctx, storage.StoredFile{FilePath: filepath.Dir(session.SavePath), UUIDFileName: filepath.Base(session.SavePath)}); err != nil {
				return err
			}
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := ReleaseStorage(tx, "presign:"+uploadID); err != nil {
			return err
		}
		if err := tx.Where("upload_id = ?", uploadID).Delete(&model.PresignUploadSession{}).Error; err != nil {
			return err
		}
		if state != nil {
			return tx.Model(state).Update("cleanup_pending", false).Error
		}
		return nil
	})
}
