package service

import (
	"context"
	"crypto/rand"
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
)

func uploadTestContext(t *testing.T) context.Context {
	t.Helper()
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	return WithUploadCredential(context.Background(), fmt.Sprintf("v2.%d.%x", time.Now().UnixMilli(), secret))
}

func TestChunkCapabilityIsolationAndInitializationReplay(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	a, b := uploadTestContext(t), uploadTestContext(t)
	first, err := InitChunkUpload(a, db, cfg, "same.txt", 6, 4, "same-fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	other, err := InitChunkUpload(b, db, cfg, "same.txt", 6, 4, "same-fingerprint")
	if err != nil || other.UploadID == first.UploadID {
		t.Fatalf("fingerprint shared a capability across visitors: %+v %v", other, err)
	}
	if _, _, err := UploadChunk(a, db, cfg, driver, first.UploadID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatal(err)
	}
	replay, err := InitChunkUpload(a, db, cfg, "same.txt", 6, 4, "same-fingerprint")
	want := sha256.Sum256([]byte("abcd"))
	if err != nil || replay.UploadID != first.UploadID || replay.ChunkSize != 4 || replay.TotalChunks != 2 ||
		len(replay.ConfirmedChunks) != 1 || replay.ConfirmedChunks[0].Size != 4 || replay.ConfirmedChunks[0].SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("lost init reply cannot be recovered precisely: %+v %v", replay, err)
	}
	if _, err := InitChunkUpload(a, db, cfg, "changed.txt", 6, 4, "same-fingerprint"); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("changed parameters reused a capability: %v", err)
	}
	for _, ctx := range []context.Context{context.Background(), b} {
		wantErr := ErrUploadCredential
		if ctx == context.Background() {
			wantErr = ErrUploadUpgradeRequired
		}
		if _, err := GetUploadStatus(ctx, db, first.UploadID); !errors.Is(err, wantErr) {
			t.Errorf("unauthorized status: %v", err)
		}
		if _, _, err := UploadChunk(ctx, db, cfg, driver, first.UploadID, 1, strings.NewReader("ef")); !errors.Is(err, wantErr) {
			t.Errorf("unauthorized write: %v", err)
		}
		if _, _, err := CompleteChunkUpload(ctx, db, cfg, driver, first.UploadID, 1, "day"); !errors.Is(err, wantErr) {
			t.Errorf("unauthorized publication: %v", err)
		}
		if err := CancelUpload(ctx, db, driver, first.UploadID); !errors.Is(err, wantErr) {
			t.Errorf("unauthorized cancellation: %v", err)
		}
	}
}

func TestChunkIdempotentRetriesDoNotRenewLeaseOrOverwrite(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	init, err := InitChunkUpload(ctx, db, cfg, "lease.txt", 6, 4, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("ef")); !errors.Is(err, ErrFirstChunkRequired) {
		t.Fatalf("non-first part bypassed type admission: %v", err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().UTC().Add(30 * time.Minute)
	if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", init.UploadID).Update("idle_expires_at", deadline).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := GetUploadStatus(ctx, db, init.UploadID); err != nil {
		t.Fatal(err)
	}
	if _, err := InitChunkUpload(ctx, db, cfg, "lease.txt", 6, 4, "fingerprint"); err != nil {
		t.Fatal(err)
	}
	if _, skipped, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("abcd")); err != nil || !skipped {
		t.Fatalf("identical part was not idempotent: %v", err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("WXYZ")); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("different bytes overwrote a confirmed part: %v", err)
	}
	status, err := GetUploadStatus(ctx, db, init.UploadID)
	if err != nil || !status.IdleExpiresAt.Equal(deadline) || !status.AbsoluteExpiresAt.Equal(init.AbsoluteExpiresAt) {
		t.Fatalf("poll/retry extended a lease: %+v %v", status, err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("ef")); err != nil {
		t.Fatal(err)
	}
	code, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	file, err := GetCodeFileByCode(db, code, true)
	want := sha256.Sum256([]byte("abcdef"))
	if err != nil || file.FileHash != hex.EncodeToString(want[:]) {
		t.Fatalf("conflicting retry changed the final bytes: %+v %v", file, err)
	}
}

func TestChunkCompletionResultSurvivesCleanupAndRestart(t *testing.T) {
	root := t.TempDir()
	dsn := filepath.Join(root, "db.sqlite")
	db, err := repository.InitDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	driver, err := local.NewDriver(root+"/files", root+"/chunks")
	if err != nil {
		t.Fatal(err)
	}
	cfg := *config.DefaultDynamicConfig()
	cfg.EnableChunk = 1
	ctx := uploadTestContext(t)
	var published atomic.Int32
	ctx = WithUploadPublished(ctx, func() { published.Add(1) })
	init, err := InitChunkUpload(ctx, db, cfg, "result.txt", 4, 4, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	code, name, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	original, err := GetCodeFileByCode(db, code, false)
	if err != nil {
		t.Fatal(err)
	}
	connection, _ := db.DB()
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = repository.InitDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	connection, _ = db.DB()
	defer connection.Close()
	again, againName, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 2, "day")
	if err != nil || again != code || againName != name || published.Load() != 1 {
		t.Fatalf("completion replay published twice: %q %q %v calls=%d", again, againName, err, published.Load())
	}
	replayed, err := InitChunkUpload(ctx, db, cfg, "result.txt", 4, 4, "fingerprint")
	if err != nil || replayed.State != UploadReady || replayed.Code != code {
		t.Fatalf("init replay lost a completed result: %+v %v", replayed, err)
	}
	if replayed.ExpiredAt == nil || !replayed.ExpiredAt.Equal(*original.ExpiredAt) || replayed.ExpiredCount != original.ExpiredCount {
		t.Fatal("result replay lost the original expiry metadata")
	}
	if err := CancelUpload(ctx, db, driver, init.UploadID); !errors.Is(err, ErrUploadCompleted) {
		t.Fatalf("cancel undid committed publication: %v", err)
	}
	var files, chunks int64
	db.Model(&model.FileCode{}).Count(&files)
	db.Model(&model.UploadChunk{}).Count(&chunks)
	current, err := GetCodeFileByCode(db, code, false)
	if err != nil || files != 1 || chunks != 0 || !current.ExpiredAt.Equal(*original.ExpiredAt) {
		t.Fatalf("replay recreated objects or extended expiry: files=%d chunks=%d file=%+v %v", files, chunks, current, err)
	}
	old := WithUploadCredential(context.Background(), fmt.Sprintf("v2.%d.%s", time.Now().Add(-UploadInitWindow-time.Minute).UnixMilli(), strings.Repeat("b", 64)))
	if _, err := InitChunkUpload(old, db, cfg, "result.txt", 4, 4, "fingerprint"); !errors.Is(err, ErrUploadExpired) {
		t.Fatalf("an expired unknown key silently created another upload: %v", err)
	}
}

func TestChunkCancelRevokesBeforeFailedCleanup(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	driver := &failCleanupDriver{Driver: base, fail: true}
	ctx := uploadTestContext(t)
	init, err := InitChunkUpload(ctx, db, cfg, "cancel.txt", 4, 4, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if err := CancelUpload(ctx, db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	status, err := GetUploadStatus(ctx, db, init.UploadID)
	if err != nil || status.State != UploadCancelled || !status.CleanupPending {
		t.Fatalf("storage outage lost committed cancellation: %+v %v", status, err)
	}
	usage, err := GetStorageUsage(db, 4)
	if err != nil || usage.Reserved != 4 {
		t.Fatalf("cancellation released uncleared data: %+v %v", usage, err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data")); !errors.Is(err, ErrUploadCancelled) {
		t.Fatalf("cancelled session accepted a retry: %v", err)
	}
	if _, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day"); !errors.Is(err, ErrUploadCancelled) {
		t.Fatalf("cancelled session published: %v", err)
	}
	driver.fail = false
	if err := CancelUpload(ctx, db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	status, err = GetUploadStatus(ctx, db, init.UploadID)
	if err != nil || status.CleanupPending {
		t.Fatalf("retry did not finish physical cleanup: %+v %v", status, err)
	}
}

type heldChunkMerge struct {
	storage.Driver
	started, release chan struct{}
}

func (d *heldChunkMerge) MergeChunks(ctx context.Context, id string, total, size int, path string, records map[int]string) (string, string, error) {
	close(d.started)
	<-d.release
	return d.Driver.MergeChunks(ctx, id, total, size, path, records)
}

func TestChunkPublicationAndCancellationChooseOneResult(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	driver := &heldChunkMerge{Driver: base, started: make(chan struct{}), release: make(chan struct{})}
	ctx := uploadTestContext(t)
	init, err := InitChunkUpload(ctx, db, cfg, "race.txt", 4, 4, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var completeErr, cancelErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _, completeErr = CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	}()
	<-driver.started
	status, err := GetUploadStatus(ctx, db, init.UploadID)
	if err != nil || status.State != UploadVerifying {
		t.Fatalf("merge state was not persisted: %+v %v", status, err)
	}
	wg.Add(1)
	go func() { defer wg.Done(); cancelErr = CancelUpload(ctx, db, driver, init.UploadID) }()
	close(driver.release)
	wg.Wait()
	if completeErr != nil || !errors.Is(cancelErr, ErrUploadCompleted) {
		t.Fatalf("publication/cancellation conflict: complete=%v cancel=%v", completeErr, cancelErr)
	}
}

type policyChangeOnOpen struct {
	storage.Driver
	change func()
}

func (d *policyChangeOnOpen) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	result, err := d.Driver.GetFileResponse(ctx, file)
	d.change()
	return result, err
}

func TestChunkPublicationRechecksPolicyAfterFinalObjectRead(t *testing.T) {
	for _, rule := range []string{"authorization", "type", "quota"} {
		t.Run(rule, func(t *testing.T) {
			db, base, cfg := safeUploadFixture(t)
			ctx := WithUploadPolicy(uploadTestContext(t), func() (config.DynamicConfig, error) {
				if cfg.OpenUpload != 1 {
					return cfg, ErrUploadForbidden
				}
				return cfg, nil
			})
			init, err := InitChunkUpload(ctx, db, cfg, "policy.txt", 4, 4, "fingerprint")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := UploadChunk(ctx, db, cfg, base, init.UploadID, 0, strings.NewReader("data")); err != nil {
				t.Fatal(err)
			}
			driver := &policyChangeOnOpen{Driver: base, change: func() {
				switch rule {
				case "authorization":
					cfg.OpenUpload = 0
				case "type":
					cfg.AllowedFileTypes = []string{"png"}
				case "quota":
					cfg.StorageLimit = 1
				}
			}}
			if _, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day"); err == nil {
				t.Fatal("published using policy from before the final I/O")
			}
			var files int64
			if err := db.Model(&model.FileCode{}).Count(&files).Error; err != nil || files != 0 {
				t.Fatal("policy denial committed a share")
			}
			usage, err := GetStorageUsage(db, 0)
			if err != nil || usage.Reserved != 4 {
				t.Fatal("failed publication released the remaining chunk capacity")
			}
		})
	}
}

func TestChunkProgressCannotExtendAbsoluteDeadline(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	init, err := InitChunkUpload(ctx, db, cfg, "deadline.txt", 6, 4, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	absolute := time.Now().UTC().Add(10 * time.Minute)
	if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", init.UploadID).
		Updates(map[string]interface{}{"idle_expires_at": absolute.Add(-time.Minute), "absolute_expires_at": absolute}).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatal(err)
	}
	status, err := GetUploadStatus(ctx, db, init.UploadID)
	if err != nil || !status.IdleExpiresAt.Equal(absolute) || !status.AbsoluteExpiresAt.Equal(absolute) {
		t.Fatal("progress extended the absolute upload lifetime")
	}
	if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", init.UploadID).Update("absolute_expires_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("ef")); !errors.Is(err, ErrUploadExpired) {
		t.Fatalf("absolute deadline accepted a late part: %v", err)
	}
}
