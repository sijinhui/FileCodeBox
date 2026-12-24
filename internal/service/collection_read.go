package service

import (
	"context"
	"os"
	"sync"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/internal/transfer"
	"gorm.io/gorm"
)

type collectionReadKey struct{}

type collectionMemberRead struct {
	file          model.FileCode
	version       string
	objectVersion string
	gate          *fileGate
	release       func()
}

// CollectionRead protects all members without retaining their descriptors.
// Only this in-memory authority can admit later members after natural expiry.
type CollectionRead struct {
	Context        context.Context
	Collection     *CollectionStatus
	db             *gorm.DB
	members        map[uint]collectionMemberRead
	byPosition     map[int]uint
	activated      map[uint]bool
	opened         map[uint]bool
	mu             sync.Mutex
	cancel         context.CancelFunc
	stopGates      func() bool
	releaseGates   sync.Once
	releaseZipSlot sync.Once
}

var zipAdmission = struct {
	sync.Mutex
	active int
}{}

func OpenCollectionRead(ctx context.Context, db *gorm.DB, driver storage.Driver, code, publicationID, localRoot string, limit int) (*CollectionRead, error) {
	zipAdmission.Lock()
	if zipAdmission.active >= limit {
		zipAdmission.Unlock()
		return nil, ErrDownloadBusy
	}
	zipAdmission.active++
	zipAdmission.Unlock()
	var cancel context.CancelFunc
	if transfer.FromContext(ctx) == nil {
		ctx, cancel = context.WithTimeout(ctx, DownloadTransferLifetime)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	read := &CollectionRead{db: db, members: make(map[uint]collectionMemberRead), byPosition: make(map[int]uint), activated: make(map[uint]bool), opened: make(map[uint]bool), cancel: cancel}
	read.Context = context.WithValue(ctx, collectionReadKey{}, read)
	failed := true
	defer func() {
		if failed {
			read.Close()
		}
	}()
	var collectionRow model.Collection
	lookup := db.WithContext(ctx).Select("id").Where("code = ?", code)
	if publicationID != "" {
		lookup = lookup.Where("id = ?", publicationID)
	}
	if err := lookup.Take(&collectionRow).Error; err != nil {
		return nil, ErrFileNotFound
	}
	unlock := lockUpload("collection:" + collectionRow.ID)
	defer unlock()
	// Read under the coordinator used by publish, revoke and cleanup.
	collection, err := PublicCollection(db, code, collectionRow.ID)
	if err != nil {
		return nil, err
	}
	if collection.State != UploadReady {
		return nil, ErrCollectionNotReady
	}
	read.Collection = collection
	if len(collection.Members) < 2 || len(collection.Members) > MaxCollectionFiles {
		return nil, ErrCollectionNotReady
	}
	var memberFiles []model.FileCode
	if err := db.WithContext(ctx).Where("collection_id = ?", collection.ID).Find(&memberFiles).Error; err != nil {
		return nil, err
	}
	filesByCode := make(map[string]uint, len(memberFiles))
	for i := range memberFiles {
		filesByCode[memberFiles[i].Code] = memberFiles[i].ID
	}
	for _, member := range collection.Members {
		fileID, ok := filesByCode[member.Code]
		if !ok || fileID == 0 {
			return nil, ErrFileNotFound
		}
		var file model.FileCode
		gate, release := acquireFileGate(db, fileID)
		gate.mu.Lock()
		err = db.WithContext(ctx).First(&file, fileID).Error
		if err == nil && (file.RevokedAt != nil || file.IsExpired(time.Now().UTC())) {
			err = ErrFileExpired
		}
		if err == nil && (file.CollectionID != collection.ID || file.Size != member.Size) {
			err = ErrDownloadChanged
		}
		var objectVersion string
		if err == nil {
			// Stat each Local member at admission, close immediately, and bind
			// later opens to this physical version without scanning its bytes.
			var payload *storage.StoredDownload
			payload, err = OpenDownload(ctx, driver, &file, localRoot)
			if err == nil {
				if source, ok := payload.Stream.(*os.File); ok {
					var info os.FileInfo
					info, err = source.Stat()
					if err == nil {
						objectVersion = storedObjectVersion(downloadFileVersion(&file), payload, info)
					}
				} else {
					err = ErrCollectionPolicy
				}
				closeErr := payload.Close()
				if err == nil {
					err = closeErr
				}
			}
		}
		if err == nil {
			read.members[file.ID] = collectionMemberRead{file: file, version: downloadFileVersion(&file), objectVersion: objectVersion, gate: gate, release: release}
			read.byPosition[member.Position] = file.ID
			gate.collections[read] = cancel
		}
		gate.mu.Unlock()
		if err != nil {
			release()
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	read.stopGates = context.AfterFunc(ctx, read.releaseMemberGates)
	failed = false
	return read, nil
}

func (r *CollectionRead) validate(tx *gorm.DB, file *model.FileCode) error {
	if err := r.Context.Err(); err != nil {
		return err
	}
	member, ok := r.members[file.ID]
	if !ok || file.CollectionID != r.Collection.ID || downloadFileVersion(file) != member.version {
		return ErrDownloadChanged
	}
	if file.RevokedAt != nil {
		return ErrFileRevoked
	}
	var collection model.Collection
	if err := tx.First(&collection, "id = ?", r.Collection.ID).Error; err != nil {
		return err
	}
	if collection.State != UploadReady && collection.State != UploadExpired {
		return ErrFileRevoked
	}
	return nil
}

func (r *CollectionRead) activate(tx *gorm.DB, file *model.FileCode) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activated[file.ID] {
		return nil
	}
	result := tx.Model(&model.FileCode{}).Where("id = ? AND collection_id = ? AND revoked_at IS NULL", file.ID, r.Collection.ID).
		Update("used_count", gorm.Expr("used_count + 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrFileRevoked
	}
	if err := tx.Model(&model.Collection{}).Where("id = ? AND state = ?", r.Collection.ID, UploadExpired).
		Update("used_count", gorm.Expr("used_count + 1")).Error; err != nil {
		return err
	}
	file.UsedCount++
	return nil
}

func (r *CollectionRead) OpenMember(driver storage.Driver, position int, localRoot string) (*FileRead, error) {
	id, ok := r.byPosition[position]
	if !ok {
		return nil, ErrFileNotFound
	}
	r.mu.Lock()
	if r.opened[id] {
		r.mu.Unlock()
		return nil, ErrDownloadCredential
	}
	r.opened[id] = true
	r.mu.Unlock()
	return openFileRead(r.Context, r.db, driver, id, nil, localRoot)
}

func (r *CollectionRead) releaseMemberGates() {
	r.releaseGates.Do(func() {
		for _, member := range r.members {
			member.gate.mu.Lock()
			delete(member.gate.collections, r)
			member.gate.mu.Unlock()
			member.release()
		}
	})
}

func (r *CollectionRead) release() {
	r.releaseMemberGates()
	r.releaseZipSlot.Do(func() {
		zipAdmission.Lock()
		zipAdmission.active--
		zipAdmission.Unlock()
	})
}

func (r *CollectionRead) Close() {
	if r.stopGates != nil {
		r.stopGates()
	}
	r.cancel()
	r.release()
}

func ZipBufferSize(members []CollectionMemberStatus) int {
	var largest int64
	for _, member := range members {
		largest = max(largest, member.Size)
	}
	switch {
	case largest >= 128<<20:
		return 256 << 10
	case largest >= 16<<20:
		return 128 << 10
	case largest >= 1<<20:
		return 64 << 10
	default:
		return 32 << 10
	}
}
