package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type claimFixture struct {
	db         *gorm.DB
	driver     *local.Driver
	file       model.FileCode
	root, path string
}

func newClaimFixture(t *testing.T) *claimFixture {
	t.Helper()
	f := &claimFixture{root: t.TempDir()}
	f.path = filepath.Join(f.root, "claim.sqlite")
	var err error
	f.db, err = repository.InitDB(f.path)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Logger = logger.Default.LogMode(logger.Silent)
	t.Cleanup(func() { sql, _ := f.db.DB(); _ = sql.Close() })
	f.driver, err = local.NewDriver(filepath.Join(f.root, "objects"), filepath.Join(f.root, "parts"))
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().UTC().Add(time.Hour)
	f.file = model.FileCode{Code: "CLAIM", Prefix: "claim", Suffix: ".txt", UUIDFileName: "claim.txt", Size: 10, ExpiredCount: 1, ExpiredAt: &expiry}
	if err := f.db.Create(&f.file).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.driver.SaveFile(context.Background(), strings.NewReader("0123456789"), "claim.txt", "text/plain"); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *claimFixture) claim(t *testing.T) *DownloadAccess {
	t.Helper()
	access, err := CreateDownloadClaim(context.Background(), f.db, f.file.Code, "")
	if err != nil {
		t.Fatal(err)
	}
	return access
}
func (f *claimFixture) open(t *testing.T, access *DownloadAccess) *FileRead {
	t.Helper()
	read, err := OpenClaimDownload(context.Background(), f.db, f.driver, f.file.Code, access.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = read.Close() })
	return read
}
func (f *claimFixture) usage(t *testing.T, used, remaining int) {
	t.Helper()
	var file model.FileCode
	if err := f.db.First(&file, f.file.ID).Error; err != nil {
		t.Fatal(err)
	}
	if file.UsedCount != used || file.ExpiredCount != remaining {
		t.Fatalf("usage=%d remaining=%d, want %d/%d", file.UsedCount, file.ExpiredCount, used, remaining)
	}
}

func TestDownloadClaimOwnershipFixedExpiryAndPendingLimits(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	first := f.claim(t)
	replay, err := CreateDownloadClaim(ctx, f.db, f.file.Code, first.Token)
	if err != nil || replay.Claim.ID != first.Claim.ID || !replay.Claim.ExpiresAt.Equal(first.Claim.ExpiresAt) {
		t.Fatalf("claim renewed or changed: %+v %v", replay, err)
	}
	if first.Claim.TokenHash == first.Token || strings.Contains(first.Claim.TokenHash, "c1.") {
		t.Fatal("raw secret persisted")
	}
	f.usage(t, 0, 1)
	other := f.file
	other.ID = 0
	other.Code = "OTHER"
	if err := f.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := CreateDownloadClaim(ctx, f.db, other.Code, first.Token); !errors.Is(err, ErrDownloadCredential) {
		t.Fatalf("foreign claim accepted: %v", err)
	}
	if _, err := GetDownloadClaim(ctx, f.db, other.Code, first.Token); !errors.Is(err, ErrDownloadCredential) {
		t.Fatalf("foreign lookup accepted: %v", err)
	}
	stale := fmt.Sprintf("c1.%d.%s", time.Now().Add(-16*time.Minute).UnixMilli(), strings.Repeat("a", 64))
	if _, err := CreateDownloadClaim(ctx, f.db, f.file.Code, stale); !errors.Is(err, ErrDownloadExpired) {
		t.Fatalf("stale token recreated: %v", err)
	}
	for i := 1; i < MaxFileDownloadClaims; i++ {
		f.claim(t)
	}
	if _, err := CreateDownloadClaim(ctx, f.db, f.file.Code, ""); !errors.Is(err, ErrDownloadBusy) {
		t.Fatalf("unbounded pending claims: %v", err)
	}
	if _, err := CreateDownloadClaim(ctx, f.db, f.file.Code, first.Token); err != nil {
		t.Fatalf("cap blocked idempotent lookup: %v", err)
	}
	f.usage(t, 0, 1)
}

func TestTextClaimSurvivesStorageBindingAndRejectsContentChange(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	body := "0123456789"
	if err := f.db.Model(&f.file).Update("text", body).Error; err != nil {
		t.Fatal(err)
	}
	access := f.claim(t)
	read := f.open(t, access)
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	read.Close()
	// Backend startup binds previously empty IDs, including database texts.
	if err := f.db.Model(&f.file).Update("storage_id", "legacy-backend").Error; err != nil {
		t.Fatal(err)
	}
	replayed := f.open(t, access)
	if err := replayed.Activate(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(replayed.Payload.Stream)
	if err != nil || string(got) != body {
		t.Fatalf("text replay: %q %v", got, err)
	}
	replayed.Close()
	f.usage(t, 1, 0)
	if err := f.db.Model(&f.file).Update("text", "abcdefghij").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := GetDownloadClaim(ctx, f.db, f.file.Code, access.Token); !errors.Is(err, ErrDownloadChanged) {
		t.Fatalf("changed text accepted: %v", err)
	}

	physical := newClaimFixture(t)
	fileAccess := physical.claim(t)
	if err := physical.db.Model(&physical.file).Update("storage_id", "other-backend").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := GetDownloadClaim(ctx, physical.db, physical.file.Code, fileAccess.Token); !errors.Is(err, ErrDownloadChanged) {
		t.Fatalf("changed physical backend accepted: %v", err)
	}
}

func TestDownloadConcurrentActivationConsumesOnceAndSurvivesRestart(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	access := f.claim(t)
	pending := f.claim(t)
	var reads []*FileRead
	for i := 0; i < 4; i++ {
		reads = append(reads, f.open(t, access))
	}
	if read, err := OpenClaimDownload(ctx, f.db, f.driver, f.file.Code, access.Token, ""); !errors.Is(err, ErrDownloadBusy) {
		if read != nil {
			read.Close()
		}
		t.Fatalf("per-file bound ignored: %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, len(reads))
	var wg sync.WaitGroup
	for _, read := range reads {
		wg.Add(1)
		go func(read *FileRead) { defer wg.Done(); <-start; results <- read.Activate() }(read)
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	f.usage(t, 1, 0)
	if _, err := GetDownloadClaim(ctx, f.db, f.file.Code, pending.Token); !errors.Is(err, ErrFileExpired) {
		t.Fatalf("pending claim bypassed last use: %v", err)
	}
	if _, err := CreateDownloadClaim(ctx, f.db, f.file.Code, ""); !errors.Is(err, ErrFileExpired) {
		t.Fatalf("new claimant bypassed last use: %v", err)
	}
	etag := reads[0].Payload.Headers["ETag"]
	for _, read := range reads {
		if err := read.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := CleanupExpiredFile(ctx, f.db, f.driver, f.file.ID); !errors.Is(err, ErrDownloadBusy) {
		t.Fatalf("last use removed before claim deadline: %v", err)
	}
	sql, _ := f.db.DB()
	if err := sql.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.db, err = repository.InitDB(f.path)
	if err != nil {
		t.Fatal(err)
	}
	resumed := f.open(t, access)
	if err := resumed.Activate(); err != nil {
		t.Fatal(err)
	}
	if resumed.Payload.Headers["ETag"] != etag {
		t.Fatal("restart changed content version")
	}
	if body, err := io.ReadAll(resumed.Payload.Stream); err != nil || string(body) != "0123456789" {
		t.Fatalf("restart lost body: %q %v", body, err)
	}
	f.usage(t, 1, 0)
	_ = resumed.Close()
	past := time.Now().UTC().Add(-time.Second)
	if err := f.db.Model(&model.DownloadClaim{}).Where("file_id = ?", f.file.ID).Update("expires_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := GetDownloadClaim(ctx, f.db, f.file.Code, access.Token); !errors.Is(err, ErrDownloadExpired) {
		t.Fatalf("expired claim resumed: %v", err)
	}
	if err := CleanupExpiredFile(ctx, f.db, f.driver, f.file.ID); err != nil {
		t.Fatal(err)
	}
	if exists, err := f.driver.FileExists(ctx, "claim.txt"); err != nil || exists {
		t.Fatal("expired protected object leaked")
	}
}

func TestDownloadActivationRollbackDoesNotSpendCount(t *testing.T) {
	f := newClaimFixture(t)
	access := f.claim(t)
	read := f.open(t, access)
	if err := f.db.Exec(`CREATE TRIGGER fail_activation BEFORE UPDATE OF activated_at ON download_claims BEGIN SELECT RAISE(ABORT,'injected activation failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := read.Activate(); err == nil {
		t.Fatal("injected failure ignored")
	}
	f.usage(t, 0, 1)
	if err := f.db.Exec("DROP TRIGGER fail_activation").Error; err != nil {
		t.Fatal(err)
	}
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	f.usage(t, 1, 0)
}

type failedClaimStorage struct {
	storage.Driver
	failOpen, failDelete bool
}

func (d *failedClaimStorage) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	if d.failOpen {
		return nil, errors.New("injected storage outage")
	}
	return d.Driver.GetFileResponse(ctx, file)
}
func (d *failedClaimStorage) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	if d.failDelete {
		return errors.New("injected delete outage")
	}
	return d.Driver.DeleteFile(ctx, file)
}
func TestDownloadStorageFailuresKeepCountAndRevocationKeepsQuota(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	access := f.claim(t)
	failed := &failedClaimStorage{Driver: f.driver, failOpen: true, failDelete: true}
	if _, err := OpenClaimDownload(ctx, f.db, failed, f.file.Code, access.Token, ""); err == nil {
		t.Fatal("storage outage ignored")
	}
	f.usage(t, 0, 1)
	if err := RemoveStoredFile(ctx, f.db, failed, &f.file); err == nil {
		t.Fatal("delete outage ignored")
	}
	var file model.FileCode
	if err := f.db.First(&file, f.file.ID).Error; err != nil || file.RevokedAt == nil {
		t.Fatal("failed delete reopened share")
	}
	if _, err := OpenClaimDownload(ctx, f.db, f.driver, f.file.Code, access.Token, ""); !errors.Is(err, ErrFileRevoked) {
		t.Fatalf("revoked claim still accepted: %v", err)
	}
	if ConsumeFileUsage(f.db, file.ID) {
		t.Fatal("old consumption bypassed revocation")
	}
	usage, err := GetStorageUsage(f.db, 0)
	if err != nil || usage.Used != 10 {
		t.Fatalf("failed delete released quota: %+v %v", usage, err)
	}
	if err := CleanupExpiredFile(ctx, f.db, f.driver, file.ID); err != nil {
		t.Fatal(err)
	}
	usage, err = GetStorageUsage(f.db, 0)
	if err != nil || usage.Used != 0 {
		t.Fatalf("successful delete retained quota: %+v %v", usage, err)
	}
}

func TestDownloadNaturalCleanupWaitsButRevocationCancelsReader(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	access := f.claim(t)
	read := f.open(t, access)
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Second)
	if err := f.db.Model(&f.file).Update("expired_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if err := CleanupExpiredFile(ctx, f.db, f.driver, f.file.ID); !errors.Is(err, ErrDownloadBusy) {
		t.Fatalf("natural cleanup interrupted active read: %v", err)
	}
	if body, err := io.ReadAll(read.Payload.Stream); err != nil || len(body) != 10 {
		t.Fatalf("admitted read lost body: %q %v", body, err)
	}
	done := make(chan error, 1)
	go func() { done <- RemoveStoredFile(ctx, f.db, f.driver, &f.file) }()
	select {
	case <-read.Context.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("revocation did not cancel reader")
	}
	if n, err := read.Payload.Stream.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatal("revoked reader continued")
	}
	if err := read.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup did not finish after release")
	}
}

func TestDownloadNASVersionChangesCannotMixBytesAndDeleteKeepsSource(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	source := filepath.Join(f.root, "source.txt")
	if err := os.WriteFile(source, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Model(&f.file).Updates(map[string]interface{}{"file_path": LocalRefMarker, "uuid_file_name": "source.txt"}).Error; err != nil {
		t.Fatal(err)
	}
	access := f.claim(t)
	read, err := OpenClaimDownload(ctx, f.db, f.driver, f.file.Code, access.Token, f.root)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	// Advance wall clock past the filesystem's coarse ctime tick (~1-4ms on ext4)
	// so an in-place rewrite with restored mtime produces a distinct ctime.
	time.Sleep(15 * time.Millisecond)
	if err := os.WriteFile(source, []byte("ABCDEFGHIJ"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(source, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if n, err := read.Payload.Stream.Read(make([]byte, 10)); n != 0 || !errors.Is(err, ErrDownloadChanged) {
		t.Fatalf("NAS rewrite mixed versions: n=%d err=%v", n, err)
	}
	_ = read.Close()
	if _, err := OpenClaimDownload(ctx, f.db, f.driver, f.file.Code, access.Token, f.root); !errors.Is(err, ErrDownloadChanged) {
		t.Fatalf("NAS changed object resumed: %v", err)
	}
	if err := RemoveStoredFile(ctx, f.db, f.driver, &f.file); err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(source); err != nil || string(body) != "ABCDEFGHIJ" {
		t.Fatalf("NAS source deleted: %q %v", body, err)
	}
}

func TestDownloadAdminReadProtectsCleanupWithoutConsuming(t *testing.T) {
	f := newClaimFixture(t)
	ctx := context.Background()
	if err := f.db.Model(&f.file).Update("expired_count", 0).Error; err != nil {
		t.Fatal(err)
	}
	read, err := OpenAdminDownload(ctx, f.db, f.driver, f.file.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	f.usage(t, 0, 0)
	if err := CleanupExpiredFile(ctx, f.db, f.driver, f.file.ID); !errors.Is(err, ErrDownloadBusy) {
		t.Fatalf("admin read unprotected: %v", err)
	}
	_ = read.Close()
	if err := CleanupExpiredFile(ctx, f.db, f.driver, f.file.ID); err != nil {
		t.Fatal(err)
	}
}
