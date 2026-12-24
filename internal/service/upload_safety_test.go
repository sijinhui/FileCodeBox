package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"

	"gorm.io/gorm"
)

func safeUploadFixture(t *testing.T) (*gorm.DB, *local.Driver, config.DynamicConfig) {
	t.Helper()
	root := t.TempDir()
	db, err := repository.InitDB(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { sqlDB.Close() })
	driver, err := local.NewDriver(filepath.Join(root, "uploads"), filepath.Join(root, "chunks"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := *config.DefaultDynamicConfig()
	cfg.EnableChunk = 1
	return db, driver, cfg
}

func TestQuotaAcrossDatabaseConnections(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "quota.db")
	var connections []*gorm.DB
	for range 2 {
		db, err := repository.InitDB(dsn)
		if err != nil {
			t.Fatal(err)
		}
		sqlDB, _ := db.DB()
		t.Cleanup(func() { sqlDB.Close() })
		connections = append(connections, db)
	}
	var accepted atomic.Int32
	var wait sync.WaitGroup
	start := make(chan struct{})
	for index := range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			err := ReserveStorage(connections[index%2], fmt.Sprintf("upload-%d", index), 8, 3600, 16)
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ErrStorageQuotaExceeded) {
				t.Error(err)
			}
		}()
	}
	close(start)
	wait.Wait()
	usage, err := GetStorageUsage(connections[0], 16)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.Load() != 2 || usage.Reserved != 16 {
		t.Fatalf("accepted=%d usage=%+v", accepted.Load(), usage)
	}
}

func TestProxyRejectsMisreportedReaderLength(t *testing.T) {
	for _, declared := range []int64{0, 64, 128} {
		t.Run(fmt.Sprint(declared), func(t *testing.T) {
			db, driver, cfg := safeUploadFixture(t)
			cfg.StorageLimit = 256
			ctx := uploadTestContext(t)
			init, err := InitPresignUpload(ctx, db, cfg, driver, "payload.txt", declared, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
			if err != nil {
				t.Fatal(err)
			}
			// actualSize 参数本身也不可信，驱动读取的字节数必须相符。
			_, err = CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader(strings.Repeat("x", 100)), declared, "text/plain")
			if !errors.Is(err, ErrUploadSizeMismatch) {
				t.Fatalf("expected size mismatch, got %v", err)
			}
			exists, err := driver.FileExists(context.Background(), session.SavePath)
			if err != nil || exists {
				t.Fatalf("failed upload left object: exists=%v error=%v", exists, err)
			}
			usage, err := GetStorageUsage(db, cfg.StorageLimit)
			if err != nil || usage.Used != 0 {
				t.Fatalf("failed upload created share: %+v %v", usage, err)
			}
		})
	}
}

func TestChunkRollbackRetainsRetryableParts(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.UploadSize = 9
	cfg.StorageLimit = 9
	ctx := uploadTestContext(t)
	data := []byte("123456789")
	init, err := InitChunkUpload(ctx, db, cfg, "payload.txt", 9, 8, "metadata-fallback-fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, bytes.NewReader(data[:7])); err == nil {
		t.Fatal("short non-final chunk accepted")
	}
	for index, part := range [][]byte{data[:8], data[8:]} {
		if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, index, bytes.NewReader(part)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("CREATE TRIGGER reject_share BEFORE INSERT ON file_codes BEGIN SELECT RAISE(ABORT, 'reject commit'); END").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day"); err == nil {
		t.Fatal("failed DB commit reported success")
	}
	var session model.UploadChunk
	if err := db.Where("upload_id = ? AND chunk_index = -1", init.UploadID).First(&session).Error; err != nil {
		t.Fatal(err)
	}
	exists, err := driver.FileExists(ctx, session.SavePath)
	if err != nil || exists {
		t.Fatalf("rollback left merged object: %v %v", exists, err)
	}
	status, err := GetUploadStatus(ctx, db, init.UploadID)
	if err != nil || len(status.UploadedChunks) != 2 {
		t.Fatalf("retryable parts lost: %+v %v", status, err)
	}
	if err := db.Exec("DROP TRIGGER reject_share").Error; err != nil {
		t.Fatal(err)
	}
	code, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	file, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(data)
	if file.FileHash != hex.EncodeToString(want[:]) {
		t.Fatal("server did not retain full content hash")
	}
	usage, err := GetStorageUsage(db, 9)
	if err != nil || usage.Used != 9 || usage.Reserved != 0 {
		t.Fatalf("non-atomic reservation transfer: %+v %v", usage, err)
	}
}

type failCleanupDriver struct {
	storage.Driver
	fail bool
}

func (d *failCleanupDriver) CleanChunks(ctx context.Context, id, path string) error {
	if d.fail {
		return errors.New("storage unavailable")
	}
	return d.Driver.CleanChunks(ctx, id, path)
}

func TestCommittedChunkCleanupDoesNotDeleteShare(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	driver := &failCleanupDriver{Driver: base, fail: true}
	ctx := uploadTestContext(t)
	init, err := InitChunkUpload(ctx, db, cfg, "payload.txt", 4, 4, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	code, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	var session model.UploadChunk
	if err := db.Where("upload_id = ? AND chunk_index = -1", init.UploadID).First(&session).Error; err != nil {
		t.Fatal(err)
	}
	if !session.Completed {
		t.Fatal("committed cleanup lost its terminal state")
	}
	driver.fail = false
	if err := CleanupChunkUpload(ctx, db, cfg, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	file, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatal(err)
	}
	exists, err := base.FileExists(ctx, file.GetRelativePath())
	if err != nil || !exists {
		t.Fatal("cleanup removed committed share")
	}
}

func TestReservationRenewalRechecksLimitAndExtendsExpiry(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	if err := ReserveStorage(db, "renew", 8, 1, 16); err != nil {
		t.Fatal(err)
	}
	if err := ReserveStorage(db, "renew", 8, 3600, 4); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("lowered limit ignored: %v", err)
	}
	if err := ReserveStorage(db, "renew", 8, 3600, 16); err != nil {
		t.Fatal(err)
	}
	var reservation model.StorageReservation
	if err := db.Where("token = ?", "renew").First(&reservation).Error; err != nil {
		t.Fatal(err)
	}
	if reservation.ExpiresAt.Before(time.Now().Add(59 * time.Minute)) {
		t.Fatal("lease was not renewed")
	}
}
