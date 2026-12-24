package service

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/memory"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/pkg/validator"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var (
	ErrSessionNotFound   = errors.New("上传会话不存在")
	ErrInvalidChunkIndex = errors.New("无效的分片索引")
	ErrChunkIncomplete   = errors.New("分片不完整")
	ErrChunkTooLarge     = errors.New("分片大小或片数超过限制")
)

const (
	DefaultChunkSize = 5 * 1024 * 1024
	MaxChunkSize     = 8 * 1024 * 1024
	MaxChunkCount    = 10000
)

type ConfirmedChunk struct {
	Index  int    `json:"index"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type UploadStatusResult struct {
	ReservedCode      string           `json:"reserved_code,omitempty"`
	PublicationID     string           `json:"publication_id,omitempty"`
	ProtocolVersion   int              `json:"protocol_version"`
	UploadID          string           `json:"upload_id"`
	State             string           `json:"state"`
	FileName          string           `json:"file_name,omitempty"`
	FileSize          int64            `json:"file_size,omitempty"`
	ChunkSize         int              `json:"chunk_size,omitempty"`
	TotalChunks       int              `json:"total_chunks,omitempty"`
	MaxParallelism    int              `json:"max_parallelism"`
	UploadedChunks    []int            `json:"uploaded_chunks"`
	ConfirmedChunks   []ConfirmedChunk `json:"confirmed_chunks"`
	Progress          float64          `json:"progress"`
	IdleExpiresAt     time.Time        `json:"idle_expires_at"`
	AbsoluteExpiresAt time.Time        `json:"absolute_expires_at"`
	RetainUntil       time.Time        `json:"retain_until"`
	CleanupPending    bool             `json:"cleanup_pending"`
	Code              string           `json:"code,omitempty"`
	Name              string           `json:"name,omitempty"`
	Existed           bool             `json:"existed"`
	ExpiredAt         *time.Time       `json:"expired_at"`
	ExpiredCount      int              `json:"expired_count"`
}

type InitChunkResult = UploadStatusResult

func chunkTTL(cfg config.DynamicConfig) int {
	if cfg.ChunkExpireHours <= 0 {
		return 24 * 3600
	}
	return min(cfg.ChunkExpireHours, 72) * 3600
}

// Kept for legacy cleanup only. Legacy uploads have no capability and cannot
// be resumed; their original lease and immutable backend still locate cleanup.
func chunkExpired(session *model.UploadChunk, cfg config.DynamicConfig) bool {
	hours := cfg.ChunkExpireHours
	if hours <= 0 {
		hours = 24
	}
	expiry := session.CreatedAt.Add(time.Duration(hours) * time.Hour)
	if session.ExpiresAt != nil {
		expiry = *session.ExpiresAt
	}
	return !expiry.After(time.Now().UTC())
}

func loadChunkSession(db *gorm.DB, uploadID string) (*model.UploadChunk, error) {
	var session model.UploadChunk
	if err := db.Where("upload_id = ? AND chunk_index = -1", uploadID).Take(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	return &session, nil
}

func chunkFileRules(cfg config.DynamicConfig, session *model.UploadChunk) error {
	if session.FileSize <= 0 || session.FileSize > cfg.UploadSize {
		return ErrUploadSizePolicy
	}
	if !validator.IsDeclaredTypeAllowed(session.FileName, cfg.AllowedFileTypes) {
		return validator.ErrDisallowedType
	}
	return nil
}

// InitChunkUpload treats the file hash as a fingerprint, never as authority.
// The client capability and canonical request must both match a retry.
func InitChunkUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, fileName string, fileSize int64, chunkSize int, fileHash string, publicNotes ...string) (*InitChunkResult, error) {
	identity, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize > MaxChunkSize || fileSize <= 0 || (fileSize-1)/int64(chunkSize)+1 > MaxChunkCount {
		return nil, ErrChunkTooLarge
	}
	if len(fileName) > 1024 || len(fileHash) > 128 {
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
	params, _ := json.Marshal([]interface{}{name, fileSize, chunkSize, fileHash})
	if managementHash != "" {
		params = append(params, []byte(managementHash)...)
	}
	hash := sha256.Sum256(appendPublicNote(params, note))
	initHash := hex.EncodeToString(hash[:])
	unlock := lockUploadInit(ctx, identity)
	defer unlock()
	var previous model.UploadSession
	err = db.Where("credential_hash = ?", identity).Take(&previous).Error
	if err == nil {
		if previous.Kind == "chunk" && previous.InitHash == "" && previous.State == UploadCancelled {
			return nil, ErrUploadCancelled
		}
		if previous.Kind != "chunk" || previous.InitHash != initHash {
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
		}
		return GetUploadStatus(ctx, db, previous.UploadID)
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
	if cfg.EnableChunk != 1 {
		return nil, ErrChunkDisabled
	}
	total := int((fileSize-1)/int64(chunkSize) + 1)
	uploadID := strings.ReplaceAll(uuid.NewString(), "-", "")
	_, _, _, _, savePath := BuildFilePath(name, uploadID, cfg.StoragePath)
	absolute := now.Add(UploadAbsoluteLifetime)
	expires := uploadDeadline(now, time.Duration(chunkTTL(cfg))*time.Second, absolute)
	session := model.UploadChunk{StorageID: cfg.StorageID, UploadID: uploadID, ChunkIndex: -1, TotalChunks: total,
		FileSize: fileSize, ChunkSize: chunkSize, ChunkHash: fileHash, FileName: name, SavePath: savePath, ExpiresAt: &expires,
		TempReservedBytes: 2 * fileSize}
	if err := chunkFileRules(cfg, &session); err != nil {
		return nil, err
	}
	state := model.UploadSession{PublicNote: note, ManagementHash: managementHash, UploadID: uploadID, Kind: "chunk", CredentialHash: identity, InitHash: initHash,
		State: UploadUploading, IdleExpiresAt: expires, AbsoluteExpiresAt: absolute,
		RetainUntil: absolute.Add(UploadResultRetention), MaxParallelism: 1}
	state.CollectionID, _ = ctx.Value(collectionKey{}).(string)
	if err := bindDeliverySession(ctx, db, cfg, &state); err != nil {
		return nil, err
	}
	session.ExpiresAt = &state.IdleExpiresAt
	if cfg.FileStorage == "local" {
		state.MaxParallelism = chunkParallelism(cfg.ChunkParallelism)
	}
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		if cfg.EnableChunk != 1 {
			return ErrChunkDisabled
		}
		if err := chunkFileRules(cfg, &session); err != nil {
			return err
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := lockQuota(tx, "chunk:"+uploadID); err != nil {
				return err
			}
			if err := bindDeliverySession(ctx, tx, cfg, &state); err != nil {
				return err
			}
			session.ExpiresAt = &state.IdleExpiresAt
			if err := captureDeliveryFilePolicy(ctx, tx, cfg, &state, name, fileSize); err != nil {
				return err
			}
			if err := reserveUploadStorage(ctx, tx, "chunk:"+uploadID, fileSize, chunkTTL(cfg), cfg.StorageLimit, &state); err != nil {
				return err
			}
			if err := reserveChunkTemp(tx, fileSize, cfg.ChunkTempLimit); err != nil {
				return err
			}
			if err := tx.Create(&session).Error; err != nil {
				return err
			}
			if cfg.FileStorage == "local" && state.ManagementHash != "" {
				if err := reservePickupCode(tx, &state, cfg.CodeGenerateType); err != nil {
					return err
				}
			}
			return tx.Create(&state).Error
		})
	})
	if err != nil {
		return nil, err
	}
	return chunkStatus(db, &state)
}

// CheckChunkUpload validates a request without admitting it. HTTP body readers
// must use BeginChunkWrite to hold resource and per-index admission throughout.
func CheckChunkUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, uploadID string, chunkIndex int) (int64, error) {
	_, _, _, size, err := checkChunkUpload(ctx, db, cfg, uploadID, chunkIndex)
	return size, err
}

func checkChunkUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, uploadID string, chunkIndex int) (*model.UploadSession, *model.UploadChunk, config.DynamicConfig, int64, error) {
	state, err := getUploadSession(ctx, db, uploadID, "chunk")
	if err != nil {
		return nil, nil, cfg, 0, err
	}
	if err := requireDeliverySession(ctx, db, state); err != nil {
		return nil, nil, cfg, 0, err
	}
	if err := requireActiveUpload(state); err != nil {
		return nil, nil, cfg, 0, err
	}
	if state.State != UploadUploading {
		return nil, nil, cfg, 0, ErrUploadBusy
	}
	session, err := loadChunkSession(db, uploadID)
	if err != nil {
		return nil, nil, cfg, 0, err
	}
	if chunkIndex < 0 || chunkIndex >= session.TotalChunks {
		return nil, nil, cfg, 0, ErrInvalidChunkIndex
	}
	if session.ChunkSize <= 0 || session.ChunkSize > MaxChunkSize || session.TotalChunks > MaxChunkCount || session.FileSize <= 0 ||
		(session.FileSize-1)/int64(session.ChunkSize)+1 != int64(session.TotalChunks) {
		return nil, nil, cfg, 0, ErrChunkTooLarge
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return nil, nil, cfg, 0, err
	}
	if err := chunkFileRules(cfg, session); err != nil {
		return nil, nil, cfg, 0, err
	}
	if err := checkDeliveryFilePolicy(db, cfg, state, "", nil); err != nil {
		return nil, nil, cfg, 0, err
	}
	if chunkIndex > 0 {
		var count int64
		if err := db.Model(&model.UploadChunk{}).Where("upload_id = ? AND chunk_index = 0 AND completed = ?", uploadID, true).Count(&count).Error; err != nil {
			return nil, nil, cfg, 0, err
		}
		if count != 1 {
			return nil, nil, cfg, 0, ErrFirstChunkRequired
		}
	}
	return state, session, cfg, min(int64(session.ChunkSize), session.FileSize-int64(chunkIndex)*int64(session.ChunkSize)), nil
}

func UploadChunk(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, uploadID string, chunkIndex int, chunkReader io.Reader) (string, bool, error) {
	write, err := BeginChunkWrite(ctx, db, cfg, uploadID, chunkIndex)
	if err != nil {
		return "", false, err
	}
	defer write.Close()
	return write.Upload(driver, chunkReader)
}

// Limit only drivers that require a complete byte slice. Local writes
// stage directly to disk and keep their negotiated parallelism.
var bufferedChunkSlot = make(chan struct{}, 1)

// Hash while staging outside the session mutex. The validated reader only
// returns EOF when the exact byte count and entire multipart body are valid.
func (w *ChunkWrite) Upload(driver storage.Driver, chunkReader io.Reader) (string, bool, error) {
	ctx, db, session, chunkIndex := w.ctx, w.db, w.session, w.index
	uploadID, expected := session.UploadID, w.expected
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	driver, err := storage.Resolve(driver, session.StorageID)
	if err != nil {
		return "", false, err
	}
	input := &validatedUpload{reader: bufio.NewReaderSize(chunkReader, 512), size: expected}
	var policyHead []byte
	if chunkIndex == 0 {
		head, err := input.reader.Peek(int(min(expected, 64)))
		if err == io.EOF {
			return "", false, ErrUploadSizeMismatch
		}
		if err != nil {
			return "", false, err
		}
		policyHead = append([]byte(nil), head...)
	}
	sum := sha256.New()
	var data []byte
	var staged storage.PendingChunk
	if stager, ok := driver.(storage.ChunkStager); ok {
		staged, err = stager.StageChunk(ctx, uploadID, chunkIndex, io.TeeReader(input, sum), session.SavePath)
		if err != nil {
			return "", false, err
		}
		defer staged.Close()
	} else {
		// Cloud drivers need the checksum and a replayable body before sending.
		if memory.Constrained() && w.cfg.FileStorage != "local" {
			select {
			case bufferedChunkSlot <- struct{}{}:
				defer func() { <-bufferedChunkSlot }()
			case <-ctx.Done():
				return "", false, ctx.Err()
			}
		}
		data = make([]byte, expected)
		if _, err := io.ReadFull(input, data); err != nil {
			return "", false, err
		}
		sum.Write(data)
	}
	if err := input.finish(); err != nil {
		return "", false, err
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	cfg, err := currentUploadConfig(ctx, w.cfg)
	if err != nil {
		return "", false, err
	}
	if err := chunkFileRules(cfg, session); err != nil {
		return "", false, err
	}
	if chunkIndex == 0 {
		if err := validator.ValidateFileMagic(session.FileName, "", policyHead, cfg.AllowedFileTypes); err != nil {
			return "", false, err
		}
	}

	// The permit excludes other writers of this index, while a durable check
	// here and at confirmation prevents cancellation from reviving a session.
	state, err := getUploadSession(ctx, db, uploadID, "chunk")
	if err != nil {
		return "", false, err
	}
	if err := requireActiveUpload(state); err != nil {
		return "", false, err
	}
	if err := checkDeliveryFilePolicy(db, cfg, state, "", policyHead); err != nil {
		return "", false, err
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	var existing model.UploadChunk
	err = db.Where("upload_id = ? AND chunk_index = ? AND completed = ?", uploadID, chunkIndex, true).Take(&existing).Error
	if err == nil {
		if digest != existing.ChunkHash {
			return "", false, ErrUploadConflict
		}
		// An idempotent retry never extends idle or absolute lifetime.
		return digest, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, err
	}
	if err := ReserveStorage(db, "chunk:"+uploadID, session.FileSize, chunkTTL(cfg), cfg.StorageLimit); err != nil {
		return "", false, err
	}
	if staged != nil {
		err = staged.Commit()
	} else {
		err = driver.SaveChunk(ctx, uploadID, chunkIndex, data, digest, session.SavePath)
	}
	if err != nil {
		return "", false, err
	}
	w.entry.mu.Lock()
	defer w.entry.mu.Unlock()
	state, err = getUploadSession(ctx, db, uploadID, "chunk")
	if err != nil {
		return "", false, err
	}
	if err := requireActiveUpload(state); err != nil {
		return "", false, err
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return "", false, err
	}
	if err := chunkFileRules(cfg, session); err != nil {
		return "", false, err
	}
	now := time.Now().UTC()
	if err := requireActiveUpload(state); err != nil {
		return "", false, err
	}
	expires := uploadDeadline(now, time.Duration(chunkTTL(cfg))*time.Second, state.AbsoluteExpiresAt)
	part := model.UploadChunk{StorageID: session.StorageID, UploadID: uploadID, ChunkIndex: chunkIndex, ChunkHash: digest,
		TotalChunks: session.TotalChunks, FileSize: session.FileSize, ChunkSize: session.ChunkSize,
		FileName: session.FileName, SavePath: session.SavePath, Completed: true}
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		if err := chunkFileRules(cfg, session); err != nil {
			return err
		}
		if chunkIndex == 0 {
			if err := validator.ValidateFileMagic(session.FileName, "", policyHead, cfg.AllowedFileTypes); err != nil {
				return err
			}
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := lockQuota(tx, "chunk:"+uploadID); err != nil {
				return err
			}
			if err := checkDeliveryFilePolicy(tx, cfg, state, "", policyHead); err != nil {
				return err
			}
			if chunkIndex == 0 {
				if err := rememberDeliveryFileHead(tx, state, policyHead); err != nil {
					return err
				}
			}
			if err := reserveStorage(tx, "chunk:"+uploadID, session.FileSize, chunkTTL(cfg), cfg.StorageLimit); err != nil {
				return err
			}
			update := tx.Model(&model.UploadSession{}).Where("id = ? AND state = ? AND idle_expires_at > ? AND absolute_expires_at > ?", state.ID, UploadUploading, now, now).
				Update("idle_expires_at", expires)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrUploadExpired
			}
			if err := tx.Create(&part).Error; err != nil {
				return err
			}
			return tx.Model(session).Update("expires_at", expires).Error
		})
	})
	return digest, false, err
}

func GetUploadStatus(ctx context.Context, db *gorm.DB, uploadID string) (*UploadStatusResult, error) {
	state, err := getUploadSession(ctx, db, uploadID, "chunk")
	if err != nil {
		return nil, err
	}
	return chunkStatus(db, state)
}

// LookupChunkUpload recovers an upload ID after initialization response loss.
// It is capability-only and remains available when ordinary upload is closed.
func LookupChunkUpload(ctx context.Context, db *gorm.DB) (*UploadStatusResult, error) {
	digest, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	unlock := lockUpload("init:" + digest)
	defer unlock()
	var state model.UploadSession
	if err := db.Where("credential_hash = ? AND kind = ?", digest, "chunk").Take(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if time.Since(issued) >= UploadInitWindow {
				return nil, ErrUploadExpired
			}
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	return GetUploadStatus(ctx, db, state.UploadID)
}

// CancelCurrentChunkUpload also covers initialization whose response was lost
// or whose request has not arrived yet. A durable tombstone prevents that same
// capability from creating a late upload after cancellation was acknowledged.
func CancelCurrentChunkUpload(ctx context.Context, db *gorm.DB, driver storage.Driver) (*UploadStatusResult, error) {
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
		state = model.UploadSession{UploadID: strings.ReplaceAll(uuid.NewString(), "-", ""), Kind: "chunk",
			CredentialHash: digest, State: UploadCancelled, IdleExpiresAt: now, AbsoluteExpiresAt: now,
			RetainUntil: now.Add(UploadResultRetention)}
		if err := db.Create(&state).Error; err != nil {
			return nil, err
		}
		return chunkStatus(db, &state)
	}
	if err != nil {
		return nil, err
	}
	if state.Kind != "chunk" {
		return nil, ErrUploadCredential
	}
	if err := CancelUpload(ctx, db, driver, state.UploadID); err != nil {
		return nil, err
	}
	return GetUploadStatus(ctx, db, state.UploadID)
}

type confirmedPart struct {
	ChunkIndex int
	ChunkHash  string
}

// A session can contain 10,000 parts. Avoid retaining a copy of the file
// name, storage path, session ID and timestamps for every row.
func confirmedParts(db *gorm.DB, id string) ([]confirmedPart, error) {
	var parts []confirmedPart
	err := db.Model(&model.UploadChunk{}).Select("chunk_index, chunk_hash").
		Where("upload_id = ? AND completed = ? AND chunk_index >= 0", id, true).
		Order("chunk_index").Find(&parts).Error
	return parts, err
}

func chunkStatus(db *gorm.DB, state *model.UploadSession) (*UploadStatusResult, error) {
	result := &UploadStatusResult{ProtocolVersion: UploadProtocolVersion, UploadID: state.UploadID,
		State: effectiveUploadState(state, time.Now().UTC()), MaxParallelism: chunkParallelism(state.MaxParallelism),
		UploadedChunks: []int{}, ConfirmedChunks: []ConfirmedChunk{}, IdleExpiresAt: state.IdleExpiresAt,
		AbsoluteExpiresAt: state.AbsoluteExpiresAt, RetainUntil: state.RetainUntil, CleanupPending: state.CleanupPending,
		Code: state.ResultCode, Name: state.ResultName, Existed: state.State == UploadReady}
	var reservation model.PickupReservation
	if err := db.Where("upload_id = ?", state.UploadID).Take(&reservation).Error; err == nil {
		result.ReservedCode, result.PublicationID = reservation.Code, reservation.PublicationID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if state.State == UploadReady {
		result.Progress = 100
		result.ExpiredAt, result.ExpiredCount = state.ResultExpiredAt, state.ResultExpiredCount
		return result, nil
	}
	session, err := loadChunkSession(db, state.UploadID)
	if errors.Is(err, ErrSessionNotFound) {
		if state.State == UploadCancelled || state.State == UploadExpired || state.State == UploadFailed {
			return result, nil
		}
		var current model.UploadSession
		if queryErr := db.First(&current, state.ID).Error; queryErr != nil {
			return nil, queryErr
		}
		if current.State != state.State {
			return chunkStatus(db, &current)
		}
	}
	if err != nil {
		return nil, err
	}
	result.FileName, result.FileSize, result.ChunkSize, result.TotalChunks = session.FileName, session.FileSize, session.ChunkSize, session.TotalChunks
	parts, err := confirmedParts(db, state.UploadID)
	if err != nil {
		return nil, err
	}
	result.UploadedChunks = make([]int, 0, len(parts))
	result.ConfirmedChunks = make([]ConfirmedChunk, 0, len(parts))
	var completedBytes int64
	for _, part := range parts {
		size := min(int64(session.ChunkSize), session.FileSize-int64(part.ChunkIndex)*int64(session.ChunkSize))
		result.UploadedChunks = append(result.UploadedChunks, part.ChunkIndex)
		result.ConfirmedChunks = append(result.ConfirmedChunks, ConfirmedChunk{Index: part.ChunkIndex, Size: size, SHA256: part.ChunkHash})
		completedBytes += size
	}
	if session.FileSize > 0 {
		result.Progress = float64(completedBytes) / float64(session.FileSize) * 100
	}
	return result, nil
}

// CancelUpload commits revocation first. A storage outage cannot allow later
// writes or publication; the retained metadata and reservation drive retries.
func CancelUpload(ctx context.Context, db *gorm.DB, driver storage.Driver, uploadID string) error {
	unlock := lockUpload("chunk:" + uploadID)
	defer unlock()
	state, err := getUploadSession(ctx, db, uploadID, "chunk")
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
			return err
		}
	}
	barrier, err := blockChunkWrites(db, uploadID, true)
	if err != nil {
		return err
	}
	defer barrier.close()
	if !barrier.wait(ctx) {
		return nil // revoked; cleanup_pending and both budgets remain held
	}
	if err := cleanChunkObjects(ctx, db, driver, uploadID, state); err != nil {
		slog.Warn(fmt.Sprintf("上传已终止，等待重试清理 upload_id=%s: %v", uploadID, err))
	}
	return nil
}

// CleanupChunkUpload is the scheduler entry point. It rechecks live deadlines
// under the same control lock used for completion and cancellation.
func CleanupChunkUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, uploadID string) error {
	unlock := lockUpload("chunk:" + uploadID)
	defer unlock()
	var state model.UploadSession
	err := db.Where("upload_id = ? AND kind = ?", uploadID, "chunk").Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		session, err := loadChunkSession(db, uploadID)
		if errors.Is(err, ErrSessionNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !session.Completed && !chunkExpired(session, cfg) {
			return nil
		}
		return cleanChunkObjects(ctx, db, driver, uploadID, nil)
	}
	if err != nil {
		return err
	}
	if state.State == UploadUploading || state.State == UploadVerifying {
		if effectiveUploadState(&state, time.Now().UTC()) != UploadExpired {
			return nil
		}
		if err := markUploadTerminal(db, &state, UploadExpired); err != nil {
			return err
		}
	}
	barrier, err := blockChunkWrites(db, uploadID, true)
	if err != nil {
		return err
	}
	defer barrier.close()
	if !barrier.wait(ctx) {
		return ErrUploadBusy
	}
	return cleanChunkObjects(ctx, db, driver, uploadID, &state)
}

func cleanChunkObjects(ctx context.Context, db *gorm.DB, driver storage.Driver, uploadID string, state *model.UploadSession) error {
	session, err := loadChunkSession(db, uploadID)
	if errors.Is(err, ErrSessionNotFound) && state != nil && !state.CleanupPending {
		return nil
	}
	if err != nil {
		return err
	}
	driver, err = storage.Resolve(driver, session.StorageID)
	if err != nil {
		return err
	}
	if !session.Completed && session.SavePath != "" {
		if err := driver.DeleteFile(ctx, storage.StoredFile{FilePath: filepath.Dir(session.SavePath), UUIDFileName: filepath.Base(session.SavePath)}); err != nil {
			return err
		}
	}
	if err := driver.CleanChunks(ctx, uploadID, session.SavePath); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := releaseCleanedChunkStorage(tx, state, "chunk:"+uploadID); err != nil {
			return err
		}
		if err := tx.Where("upload_id = ?", uploadID).Delete(&model.UploadChunk{}).Error; err != nil {
			return err
		}
		if state != nil {
			return tx.Model(&model.UploadSession{}).Where("id = ?", state.ID).Update("cleanup_pending", false).Error
		}
		return nil
	})
}

func CompleteChunkUpload(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, uploadID string, expireValue int, expireStyle string, publicNotes ...string) (string, string, error) {
	unlock := lockUpload("chunk:" + uploadID)
	defer unlock()
	ctx, stopDelivery := BeginDeliveryOperation(ctx, db)
	defer stopDelivery()
	state, err := getUploadSession(ctx, db, uploadID, "chunk")
	if err != nil {
		return "", "", err
	}
	if err := requireDeliverySession(ctx, db, state); err != nil {
		return "", "", err
	}
	if err := requireSamePublicNote(state.PublicNote, publicNotes); err != nil {
		return "", "", err
	}
	if state.State == UploadReady {
		return state.ResultCode, state.ResultName, nil
	}
	if err := requireActiveUpload(state); err != nil {
		return "", "", err
	}
	barrier, err := blockChunkWrites(db, uploadID, false)
	if err != nil {
		return "", "", err
	}
	defer barrier.close()
	session, err := loadChunkSession(db, uploadID)
	if err != nil {
		return "", "", err
	}
	cfg, err = currentUploadConfig(ctx, cfg)
	if err != nil {
		return "", "", err
	}
	if err := chunkFileRules(cfg, session); err != nil {
		return "", "", err
	}
	if err := checkDeliveryFilePolicy(db, cfg, state, "", nil); err != nil {
		return "", "", err
	}
	if expireValue <= 0 || !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
		return "", "", ErrUploadExpiryPolicy
	}
	if err := ReserveStorage(db, "chunk:"+uploadID, session.FileSize, chunkTTL(cfg), cfg.StorageLimit); err != nil {
		return "", "", err
	}
	parts, err := confirmedParts(db, uploadID)
	if err != nil {
		return "", "", err
	}
	if len(parts) != session.TotalChunks {
		return "", "", ErrChunkIncomplete
	}
	records := make(map[int]string, len(parts))
	for index, part := range parts {
		if index != part.ChunkIndex {
			return "", "", ErrChunkIncomplete
		}
		records[index] = part.ChunkHash
	}
	now := time.Now().UTC()
	retryMerge := state.State == UploadVerifying
	update := db.Model(&model.UploadSession{}).Where("id = ? AND state IN ? AND idle_expires_at > ? AND absolute_expires_at > ?", state.ID,
		[]string{UploadUploading, UploadVerifying}, now, now).Update("state", UploadVerifying)
	if update.Error != nil {
		return "", "", update.Error
	}
	if update.RowsAffected != 1 {
		return "", "", ErrUploadExpired
	}
	state.State = UploadVerifying
	driver, err = storage.Resolve(driver, session.StorageID)
	if err != nil {
		return "", "", err
	}
	stored := storage.StoredFile{FilePath: filepath.Dir(session.SavePath), UUIDFileName: filepath.Base(session.SavePath)}
	rollback := func(cause error) (string, string, error) {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return "", "", errors.Join(cause, driver.DeleteFile(cleanupCtx, stored))
	}
	// A prior failed merge may have left an unpublished output. Remove it
	// before allocating a replacement so fragments + outputs stay within 2x.
	if retryMerge {
		if err := driver.DeleteFile(ctx, stored); err != nil {
			return "", "", err
		}
	}
	_, wholeHash, err := driver.MergeChunks(ctx, uploadID, session.TotalChunks, session.ChunkSize, session.SavePath, records)
	if err != nil {
		return rollback(fmt.Errorf("合并分片失败: %w", err))
	}
	// An initially permissive type policy may have tightened while uploading.
	// Read only a bounded header from the merged object, including cloud stores.
	object, err := OpenDownload(ctx, driver, &model.FileCode{StorageID: session.StorageID,
		FilePath: stored.FilePath, UUIDFileName: stored.UUIDFileName}, "")
	if err != nil {
		return rollback(err)
	}
	header := make([]byte, 64)
	n, readErr := io.ReadFull(object.Stream, header)
	closeErr := object.Close()
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return rollback(readErr)
	}
	if closeErr != nil {
		return rollback(closeErr)
	}
	if object.ContentSize != session.FileSize {
		return rollback(ErrUploadSizeMismatch)
	}
	// Recheck live authorization and policy under the commit guard after the
	// last object I/O. Long storage reads never hold the configuration lock.
	suffix := filepath.Ext(stored.UUIDFileName)
	file := model.FileCode{StorageID: session.StorageID, Prefix: strings.TrimSuffix(stored.UUIDFileName, suffix), Suffix: suffix,
		UUIDFileName: stored.UUIDFileName, FilePath: stored.FilePath, Size: session.FileSize, FileHash: wholeHash, HashSource: ServerSHA256Source, PublicNote: state.PublicNote, IsChunked: true, UploadID: uploadID}
	err = withUploadCommitPolicy(ctx, cfg, func(cfg config.DynamicConfig) error {
		if err := chunkFileRules(cfg, session); err != nil {
			return err
		}
		if !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
			return ErrUploadExpiryPolicy
		}
		if err := validator.ValidateFileMagic(session.FileName, "", header[:n], cfg.AllowedFileTypes); err != nil {
			return err
		}
		expiredAt, expiredCount, usedCount, code, err := GetExpireInfo(db, expireValue, expireStyle, cfg.MaxSaveSeconds, cfg.CodeGenerateType)
		if err != nil {
			return err
		}
		file.Code, file.ExpiredAt, file.ExpiredCount, file.UsedCount = code, expiredAt, expiredCount, usedCount
		return commitReservedFile(db, "chunk:"+uploadID, cfg.StorageLimit, &file, func(tx *gorm.DB) error {
			if err := sealDeliveryFilePolicy(tx, cfg, state, session.FileName, file.Size, "", header[:n]); err != nil {
				return err
			}
			now := time.Now().UTC()
			result := tx.Model(&model.UploadSession{}).Where("id = ? AND state = ? AND idle_expires_at > ? AND absolute_expires_at > ?", state.ID, UploadVerifying, now, now).
				Updates(map[string]interface{}{"state": UploadReady, "result_code": file.Code, "result_name": session.FileName,
					"result_expired_at": expiredAt, "result_expired_count": expiredCount,
					"cleanup_pending": true, "retain_until": now.Add(UploadResultRetention)})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrUploadExpired
			}
			return tx.Model(session).Updates(map[string]interface{}{"completed": true, "temp_reserved_bytes": session.FileSize}).Error
		})
	})
	if err != nil {
		return rollback(err)
	}
	state.State, state.CleanupPending = UploadReady, true
	notifyUploadPublished(ctx)
	if err := cleanChunkObjects(ctx, db, driver, uploadID, state); err != nil {
		slog.Warn(fmt.Sprintf("分享已提交，等待重试分片清理 upload_id=%s: %v", uploadID, err))
	}
	return file.Code, session.FileName, nil
}
