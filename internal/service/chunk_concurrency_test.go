package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"

	"gorm.io/gorm"
)

type heldChunkWrites struct {
	storage.Driver
	started      chan int
	release      chan struct{}
	ignoreCancel bool
	active       atomic.Int32
	cleaned      atomic.Int32
}

func (d *heldChunkWrites) SaveChunk(ctx context.Context, id string, index int, data []byte, hash, path string) error {
	if index != 0 {
		d.active.Add(1)
		defer d.active.Add(-1)
		d.started <- index
		if d.ignoreCancel {
			<-d.release
			ctx = context.WithoutCancel(ctx)
		} else {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-d.release:
			}
		}
	}
	return d.Driver.SaveChunk(ctx, id, index, data, hash, path)
}

func (d *heldChunkWrites) CleanChunks(ctx context.Context, id, path string) error {
	if d.active.Load() != 0 {
		return errors.New("cleanup raced a writer")
	}
	d.cleaned.Add(1)
	return d.Driver.CleanChunks(ctx, id, path)
}

func awaitChunkWrite(t *testing.T, started <-chan int) int {
	t.Helper()
	select {
	case index := <-started:
		return index
	case <-time.After(3 * time.Second):
		t.Fatal("different chunk indices did not enter storage together")
		return -1
	}
}

func tempChunkBytes(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var size int64
	if err := db.Model(&model.UploadChunk{}).Where("chunk_index = -1").Select("COALESCE(SUM(temp_reserved_bytes), 0)").Scan(&size).Error; err != nil {
		t.Fatal(err)
	}
	return size
}

func TestChunkParallelWritesRespectNegotiationAndPreserveHash(t *testing.T) {
	for _, parallelism := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(parallelism), func(t *testing.T) {
			db, base, cfg := safeUploadFixture(t)
			cfg.ChunkParallelism = parallelism
			ctx := uploadTestContext(t)
			init, err := InitChunkUpload(ctx, db, cfg, "parallel.txt", 24, 4, "fingerprint")
			if err != nil || init.MaxParallelism != parallelism {
				t.Fatalf("negotiation: %+v %v", init, err)
			}
			driver := &heldChunkWrites{Driver: base, started: make(chan int, 4), release: make(chan struct{})}
			defer func() {
				select {
				case <-driver.release:
				default:
					close(driver.release)
				}
			}()
			if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("abcd")); err != nil {
				t.Fatal(err)
			}
			results := make(chan error, parallelism)
			for index := 1; index <= parallelism; index++ {
				go func(index int) {
					_, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, index, strings.NewReader("abcd"))
					results <- err
				}(index)
			}
			for range parallelism {
				awaitChunkWrite(t, driver.started)
			}
			if driver.active.Load() != int32(parallelism) {
				t.Fatal("same-file storage calls did not overlap")
			}
			// Both the duplicate index and an additional distinct index are
			// rejected before they can read or overwrite any confirmed data.
			for _, index := range []int{1, parallelism + 1} {
				if write, err := BeginChunkWrite(ctx, db, cfg, init.UploadID, index); !errors.Is(err, ErrUploadBusy) {
					if write != nil {
						write.Close()
					}
					t.Fatalf("excess admission index=%d: %v", index, err)
				}
			}
			if _, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day"); !errors.Is(err, ErrUploadBusy) {
				t.Fatalf("merged during a write: %v", err)
			}
			close(driver.release)
			for range parallelism {
				if err := <-results; err != nil {
					t.Fatal(err)
				}
			}
			for index := parallelism + 1; index < 6; index++ {
				if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, index, strings.NewReader("abcd")); err != nil {
					t.Fatal(err)
				}
			}
			if _, skipped, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("abcd")); err != nil || !skipped {
				t.Fatalf("same-index retry was not idempotent: %v %v", skipped, err)
			}
			if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("WXYZ")); !errors.Is(err, ErrUploadConflict) {
				t.Fatalf("changed bytes overwrote an index: %v", err)
			}
			code, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			file, err := GetCodeFileByCode(db, code, true)
			expected := sha256.Sum256([]byte(strings.Repeat("abcd", 6)))
			if err != nil || file.Size != 24 || file.FileHash != hex.EncodeToString(expected[:]) {
				t.Fatalf("parallel merge corrupted bytes: %+v %v", file, err)
			}
			if tempChunkBytes(t, db) != 0 {
				t.Fatal("successful cleanup retained temporary quota")
			}
		})
	}
}

func TestChunkRevocationWaitsForWritersAndNeverResurrects(t *testing.T) {
	for _, terminal := range []string{UploadCancelled, UploadExpired} {
		t.Run(terminal, func(t *testing.T) {
			db, base, cfg := safeUploadFixture(t)
			ctx := uploadTestContext(t)
			init, err := InitChunkUpload(ctx, db, cfg, "late.txt", 8, 4, "fingerprint")
			if err != nil {
				t.Fatal(err)
			}
			driver := &heldChunkWrites{Driver: base, started: make(chan int, 1), release: make(chan struct{}), ignoreCancel: true}
			defer func() {
				select {
				case <-driver.release:
				default:
					close(driver.release)
				}
			}()
			if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("abcd")); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				_, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("efgh"))
				result <- err
			}()
			awaitChunkWrite(t, driver.started)
			short, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
			defer cancel()
			if terminal == UploadCancelled {
				if err := CancelUpload(short, db, driver, init.UploadID); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", init.UploadID).Update("idle_expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
					t.Fatal(err)
				}
				if err := CleanupChunkUpload(short, db, cfg, driver, init.UploadID); !errors.Is(err, ErrUploadBusy) {
					t.Fatal(err)
				}
			}
			status, err := GetUploadStatus(ctx, db, init.UploadID)
			if err != nil || status.State != terminal || !status.CleanupPending || driver.cleaned.Load() != 0 || tempChunkBytes(t, db) != 16 {
				t.Fatalf("revocation freed an active writer's objects: %+v %v", status, err)
			}
			usage, err := GetStorageUsage(db, 0)
			if err != nil || usage.Reserved != 8 {
				t.Fatalf("lost quota: %+v %v", usage, err)
			}
			close(driver.release)
			if err := <-result; err == nil {
				t.Fatal("late writer confirmed a revoked part")
			}
			status, err = GetUploadStatus(ctx, db, init.UploadID)
			if err != nil || len(status.ConfirmedChunks) != 1 || status.State != terminal {
				t.Fatal("late write resurrected progress")
			}
			if err := CleanupChunkUpload(ctx, db, cfg, driver, init.UploadID); err != nil {
				t.Fatal(err)
			}
			if tempChunkBytes(t, db) != 0 || driver.cleaned.Load() != 1 {
				t.Fatal("drained writer was not cleaned")
			}
		})
	}
}

func TestChunkProcessAdmissionCountsRequestsAndBytes(t *testing.T) {
	for _, size := range []int{4, MaxChunkSize} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			db, _, cfg := safeUploadFixture(t)
			var permits []*ChunkWrite
			defer func() {
				for _, permit := range permits {
					permit.Close()
				}
			}()
			maximum := min(MaxChunkRequests, MaxChunkBufferBytes/(size+1))
			for index := 0; index <= maximum; index++ {
				ctx := uploadTestContext(t)
				init, err := InitChunkUpload(ctx, db, cfg, "budget.txt", int64(size), size, fmt.Sprint(index))
				if err != nil {
					t.Fatal(err)
				}
				permit, err := BeginChunkWrite(ctx, db, cfg, init.UploadID, 0)
				if index < maximum {
					if err != nil {
						t.Fatal(err)
					}
					permits = append(permits, permit)
				} else if !errors.Is(err, ErrUploadBusy) {
					if permit != nil {
						permit.Close()
					}
					t.Fatalf("process admission exceeded %d: %v", maximum, err)
				}
			}
		})
	}
	chunkBuffers.Lock()
	defer chunkBuffers.Unlock()
	if chunkBuffers.requests != 0 || chunkBuffers.bytes != 0 {
		t.Fatal("failed admissions leaked memory permits")
	}
	chunkCoordinators.Lock()
	defer chunkCoordinators.Unlock()
	if len(chunkCoordinators.entries) != 0 {
		t.Fatal("idle coordinator map leaked session entries")
	}
}

func TestChunkTempReservationIsAtomicAndOutlivesPublishedQuota(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	cfg.StorageLimit, cfg.ChunkTempLimit = 0, 8
	var accepted atomic.Int32
	var wg sync.WaitGroup
	var owner context.Context
	var id string
	var ownerMu sync.Mutex
	for range 6 {
		ctx := uploadTestContext(t)
		wg.Add(1)
		go func() {
			defer wg.Done()
			init, err := InitChunkUpload(ctx, db, cfg, "quota.txt", 4, 4, "same")
			if err == nil {
				accepted.Add(1)
				ownerMu.Lock()
				owner, id = ctx, init.UploadID
				ownerMu.Unlock()
			} else if !errors.Is(err, ErrChunkTempQuota) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 || tempChunkBytes(t, db) != 8 {
		t.Fatal("unlimited business quota bypassed temp budget")
	}
	driver := &failCleanupDriver{Driver: base, fail: true}
	if _, _, err := UploadChunk(owner, db, cfg, driver, id, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CompleteChunkUpload(owner, db, cfg, driver, id, 1, "day"); err != nil {
		t.Fatal(err)
	}
	usage, err := GetStorageUsage(db, 0)
	if err != nil || usage.Used != 4 || usage.Reserved != 0 || tempChunkBytes(t, db) != 4 {
		t.Fatalf("publication released uncleaned fragments: %+v %v", usage, err)
	}
	if _, err := InitChunkUpload(uploadTestContext(t), db, cfg, "next.txt", 3, 3, "next"); !errors.Is(err, ErrChunkTempQuota) {
		t.Fatal("pending cleanup was ignored")
	}
	driver.fail = false
	if err := CleanupChunkUpload(owner, db, cfg, driver, id); err != nil {
		t.Fatal(err)
	}
	if _, err := InitChunkUpload(uploadTestContext(t), db, cfg, "next.txt", 4, 4, "next"); err != nil {
		t.Fatal(err)
	}
}

func TestChunkNegotiationKeepsExistingPlansAndSerialClouds(t *testing.T) {
	db, _, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	first, err := InitChunkUpload(ctx, db, cfg, "plan.txt", 4, 4, "same")
	if err != nil || first.MaxParallelism != 4 {
		t.Fatalf("default negotiation: %+v %v", first, err)
	}
	cfg.ChunkParallelism = 1
	replay, err := InitChunkUpload(ctx, db, cfg, "plan.txt", 4, 4, "same")
	if err != nil || replay.MaxParallelism != 4 {
		t.Fatal("changed setting silently changed an existing plan")
	}
	for _, driver := range []string{"local", "s3", "webdav", "onedrive"} {
		cfg.FileStorage = driver
		cfg.ChunkParallelism = 4
		if driver == "local" {
			cfg.ChunkParallelism = 2
		}
		plan, err := InitChunkUpload(uploadTestContext(t), db, cfg, "plan.txt", 4, 4, "same")
		want := 1
		if driver == "local" {
			want = 2
		}
		if err != nil || plan.MaxParallelism != want {
			t.Fatalf("%s negotiation: %+v %v", driver, plan, err)
		}
	}
}

func TestChunkSettingsRejectDisabledTempLimitsAndUnboundedConcurrency(t *testing.T) {
	db, _, cfg := safeUploadFixture(t)
	manager := config.NewConfigManager(&cfg)
	if err := UpdateAdminConfig(db, manager, map[string]interface{}{"chunk_parallelism": 2, "chunk_temp_limit": 32 * 1024 * 1024}); err != nil {
		t.Fatal(err)
	}
	for _, patch := range []map[string]interface{}{
		{"chunk_parallelism": 0}, {"chunk_parallelism": 3}, {"chunk_parallelism": 8},
		{"chunk_temp_limit": 0}, {"chunk_temp_limit": -1}, {"chunk_temp_limit": 1.5},
	} {
		if err := UpdateAdminConfig(db, manager, patch); err == nil {
			t.Fatalf("invalid budget accepted: %+v", patch)
		}
		current := manager.Get()
		if current.ChunkParallelism != 2 || current.ChunkTempLimit != 32*1024*1024 {
			t.Fatal("rejected update changed live limits")
		}
	}
}
