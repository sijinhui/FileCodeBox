package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/internal/transfer"
	"gorm.io/gorm"
)

type fileGateKey struct {
	database *sql.DB
	id       uint
}
type fileGate struct {
	mu          sync.Mutex
	refs        int
	readers     map[*FileRead]context.CancelFunc
	collections map[*CollectionRead]context.CancelFunc
}

var fileGates = struct {
	sync.Mutex
	entries map[fileGateKey]*fileGate
}{entries: make(map[fileGateKey]*fileGate)}
var downloadSlots = make(chan struct{}, 16)

func acquireFileGate(db *gorm.DB, id uint) (*fileGate, func()) {
	database, _ := db.DB()
	key := fileGateKey{database: database, id: id}
	fileGates.Lock()
	gate := fileGates.entries[key]
	if gate == nil {
		gate = &fileGate{readers: make(map[*FileRead]context.CancelFunc), collections: make(map[*CollectionRead]context.CancelFunc)}
		fileGates.entries[key] = gate
	}
	gate.refs++
	fileGates.Unlock()
	return gate, func() {
		fileGates.Lock()
		gate.refs--
		if gate.refs == 0 {
			delete(fileGates.entries, key)
		}
		fileGates.Unlock()
	}
}

// FileRead keeps cleanup from deleting an open object, and bounds how long a
// started transfer may outlive natural expiration. Revocation cancels its I/O.
type FileRead struct {
	File                       model.FileCode
	Payload                    *storage.StoredDownload
	Access                     *DownloadAccess
	Context                    context.Context
	Deadline                   time.Time
	db                         *gorm.DB
	gate                       *fileGate
	startedAt                  time.Time
	fileVersion, objectVersion string
	checkVersion               func() error
	cancel                     context.CancelFunc
	releaseGate                func()
	once                       sync.Once
	stop                       func() bool
	collection                 *CollectionRead
}

func (read *FileRead) release() {
	read.once.Do(func() {
		if read.stop != nil {
			read.stop()
		}
		read.cancel()
		read.gate.mu.Lock()
		delete(read.gate.readers, read)
		read.gate.mu.Unlock()
		<-downloadSlots
		read.releaseGate()
	})
}
func (read *FileRead) Close() error {
	var err error
	if read.Payload != nil {
		err = read.Payload.Close()
	}
	read.release()
	return err
}

func OpenClaimDownload(ctx context.Context, db *gorm.DB, driver storage.Driver, code, credential, localRoot string) (*FileRead, error) {
	access, err := GetDownloadClaim(ctx, db, code, credential)
	if err != nil {
		return nil, err
	}
	return openFileRead(ctx, db, driver, access.File.ID, access, localRoot)
}

func OpenAdminDownload(ctx context.Context, db *gorm.DB, driver storage.Driver, fileID uint, localRoot string) (*FileRead, error) {
	return openFileRead(ctx, db, driver, fileID, nil, localRoot)
}

func openFileRead(ctx context.Context, db *gorm.DB, driver storage.Driver, fileID uint, access *DownloadAccess, localRoot string) (*FileRead, error) {
	collection, _ := ctx.Value(collectionReadKey{}).(*CollectionRead)
	select {
	case downloadSlots <- struct{}{}:
	default:
		return nil, ErrDownloadBusy
	}
	gate, release := acquireFileGate(db, fileID)
	var cancel context.CancelFunc
	if transfer.FromContext(ctx) == nil {
		ctx, cancel = context.WithTimeout(ctx, DownloadTransferLifetime)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	deadline, _ := ctx.Deadline()
	read := &FileRead{db: db, gate: gate, Access: access, Context: ctx, Deadline: deadline, startedAt: time.Now().UTC(), cancel: cancel, releaseGate: release, collection: collection}
	gate.mu.Lock()
	err := db.WithContext(ctx).First(&read.File, fileID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrFileNotFound
	}
	if err == nil {
		if collection != nil {
			err = collection.validate(db, &read.File)
		} else {
			err = requireCollectionDownload(db, &read.File)
		}
	}
	if err == nil && read.File.RevokedAt != nil {
		err = ErrFileRevoked
	}
	if err == nil && len(gate.readers) >= 4 {
		err = ErrDownloadBusy
	}
	if err == nil && access != nil {
		err = db.WithContext(ctx).First(&access.Claim, access.Claim.ID).Error
		access.File = read.File
		if err == nil {
			err = validateDownloadAccess(access, read.startedAt)
		}
	}
	if err != nil {
		gate.mu.Unlock()
		cancel()
		release()
		<-downloadSlots
		return nil, err
	}
	read.fileVersion = downloadFileVersion(&read.File)
	gate.readers[read] = cancel
	gate.mu.Unlock()

	payload, err := OpenDownload(ctx, driver, &read.File, localRoot)
	if err != nil {
		read.release()
		return nil, err
	}
	read.Payload = payload
	var info os.FileInfo
	sourceFile, local := payload.Stream.(*os.File)
	if local {
		info, err = sourceFile.Stat()
		if err != nil {
			read.Close()
			return nil, err
		}
	}
	snapshot := *payload
	snapshot.Headers = maps.Clone(payload.Headers)
	read.objectVersion = storedObjectVersion(read.fileVersion, &snapshot, info)
	if collection != nil && read.objectVersion != collection.members[fileID].objectVersion {
		read.Close()
		return nil, ErrDownloadChanged
	}
	if local {
		expectedStamp, err := currentFdStatStamp(sourceFile)
		if err != nil {
			expectedStamp = extractLocalStatStamp(info)
		}
		read.checkVersion = func() error {
			currentStamp, err := currentFdStatStamp(sourceFile)
			if err != nil {
				currentInfo, statErr := sourceFile.Stat()
				if statErr != nil {
					return statErr
				}
				currentStamp = extractLocalStatStamp(currentInfo)
			}
			if currentStamp != expectedStamp {
				return ErrDownloadChanged
			}
			return nil
		}
	}
	gate.mu.Lock()
	var current model.FileCode
	err = db.WithContext(ctx).First(&current, fileID).Error
	if err == nil && current.RevokedAt != nil {
		err = ErrFileRevoked
	}
	if err == nil && downloadFileVersion(&current) != read.fileVersion {
		err = ErrDownloadChanged
	}
	if err == nil && access != nil {
		var claim model.DownloadClaim
		err = db.WithContext(ctx).First(&claim, access.Claim.ID).Error
		if err == nil && claim.ObjectVersion != "" && claim.ObjectVersion != read.objectVersion {
			err = ErrDownloadChanged
		}
		if err == nil && claim.ObjectVersion == "" {
			result := db.WithContext(ctx).Model(&model.DownloadClaim{}).Where("id = ? AND object_version = ?", claim.ID, "").Update("object_version", read.objectVersion)
			err = result.Error
			if err == nil && result.RowsAffected != 1 {
				err = ErrDownloadChanged
			}
		}
	}
	gate.mu.Unlock()
	if err != nil {
		read.Close()
		return nil, err
	}
	payload.Headers = maps.Clone(payload.Headers)
	if payload.Headers == nil {
		payload.Headers = make(map[string]string)
	}
	for key := range payload.Headers {
		if strings.EqualFold(key, "ETag") {
			delete(payload.Headers, key)
		}
	}
	// Keep upstream headers for ordinary response handling; the public ETag is
	// bound to this claim's content snapshot, not a recyclable five-digit code.
	payload.Headers["ETag"] = `"` + read.objectVersion + `"`
	guard := &guardedDownloadReader{source: payload.Stream, ctx: ctx, check: read.checkVersion, release: read.release}
	if seeker, ok := payload.Stream.(io.Seeker); ok {
		payload.Stream = &guardedDownloadSeeker{guardedDownloadReader: guard, seeker: seeker}
	} else {
		payload.Stream = guard
	}
	read.stop = context.AfterFunc(ctx, func() { _ = guard.closeSource() })
	return read, nil
}

type localStatStamp struct {
	size        int64
	modTimeNano int64
	hasSys      bool
	dev         uint64
	ino         uint64
	ctimeSec    int64
	ctimeNsec   int64
}

func storedObjectVersion(fileVersion string, payload *storage.StoredDownload, info os.FileInfo) string {
	var etag string
	for key, value := range payload.Headers {
		if strings.EqualFold(key, "ETag") {
			etag = value
			break
		}
	}
	h := sha256.New()
	var scratch [64]byte
	writeStr := func(s string) {
		b := strconv.AppendInt(scratch[:0], int64(len(s)), 10)
		b = append(b, ':')
		_, _ = h.Write(b)
		_, _ = io.WriteString(h, s)
		_, _ = h.Write([]byte{'|'})
	}
	writeInt := func(v int64) {
		b := strconv.AppendInt(scratch[:0], v, 10)
		b = append(b, '|')
		_, _ = h.Write(b)
	}
	writeUint := func(v uint64) {
		b := strconv.AppendUint(scratch[:0], v, 10)
		b = append(b, '|')
		_, _ = h.Write(b)
	}
	writeStr(fileVersion)
	writeInt(payload.ContentSize)
	writeInt(payload.ModTime.UTC().UnixNano())
	writeStr(etag)
	if info != nil {
		stamp := extractLocalStatStamp(info)
		writeInt(stamp.size)
		writeInt(stamp.modTimeNano)
		if stamp.hasSys {
			writeUint(stamp.dev)
			writeUint(stamp.ino)
			writeInt(stamp.ctimeSec)
			writeInt(stamp.ctimeNsec)
		}
	}
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

type guardedDownloadReader struct {
	source   io.ReadCloser
	ctx      context.Context
	check    func() error
	release  func()
	once     sync.Once
	closeErr error
}

func (r *guardedDownloadReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.check != nil {
		if err := r.check(); err != nil {
			return 0, err
		}
	}
	n, err := r.source.Read(buffer)
	if contextErr := r.ctx.Err(); contextErr != nil {
		return 0, contextErr
	}
	if r.check != nil {
		if checkErr := r.check(); checkErr != nil {
			return 0, checkErr
		}
	}
	return n, err
}
func (r *guardedDownloadReader) closeSource() error {
	r.once.Do(func() { r.closeErr = r.source.Close() })
	return r.closeErr
}
func (r *guardedDownloadReader) Close() error { err := r.closeSource(); r.release(); return err }

type guardedDownloadSeeker struct {
	*guardedDownloadReader
	seeker io.Seeker
}

func (r *guardedDownloadSeeker) Seek(offset int64, whence int) (int64, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.check != nil {
		if err := r.check(); err != nil {
			return 0, err
		}
	}
	return r.seeker.Seek(offset, whence)
}
