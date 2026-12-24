package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage/local"
	"filecodebox/internal/transfer"
	"gorm.io/gorm"
)

func publishedCollectionFixture(t *testing.T) (*gorm.DB, *local.Driver, config.DynamicConfig, *CollectionStatus, string) {
	t.Helper()
	db, driver, cfg := safeUploadFixture(t)
	manager := "m1." + strings.Repeat("d", 64)
	ctx := WithManagementCredential(uploadTestContext(t), manager)
	input := collectionInput(t)
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	for i := range input.Files {
		finishCollectionMember(t, ctx, db, driver, cfg, input, collection, i)
	}
	collection, err = PublishCollection(ctx, db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return db, driver, cfg, collection, manager
}

func expireCollectionFixture(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Second)
	if err := db.Model(&model.Collection{}).Where("id = ?", id).Update("expired_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.FileCode{}).Where("collection_id = ?", id).Update("expired_at", past).Error; err != nil {
		t.Fatal(err)
	}
}

func TestPhase2CollectionProtectsUnopenedMembersThroughNaturalCleanup(t *testing.T) {
	db, driver, _, collection, _ := publishedCollectionFixture(t)
	ctx := context.Background()
	read, err := OpenCollectionRead(ctx, db, driver, collection.Code, collection.ID, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	expireCollectionFixture(t, db, collection.ID)
	if err := CleanupCollections(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCollectionRead(ctx, db, driver, collection.Code, collection.ID, "", 2); err == nil {
		t.Fatal("new ZIP admitted after expiry")
	}
	for _, member := range collection.Members {
		if _, err := CreateDownloadClaim(ctx, db, member.Code, "", collection.ID); err == nil {
			t.Fatal("new member claim admitted after expiry")
		}
		file, err := read.OpenMember(driver, member.Position, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Activate(); err != nil {
			file.Close()
			t.Fatal(err)
		}
		body, err := io.ReadAll(file.Payload.Stream)
		file.Close()
		if err != nil || string(body) != "data" {
			t.Fatalf("protected member failed: %q %v", body, err)
		}
	}
	var state model.Collection
	if err := db.First(&state, "id = ?", collection.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !state.CleanupPending || state.UsedCount != 2 {
		t.Fatalf("lost protection or late activation count: %+v", state)
	}
	read.Close()
	if err := CleanupCollections(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	var count int64
	db.Model(&model.FileCode{}).Where("collection_id = ?", collection.ID).Count(&count)
	if count != 0 {
		t.Fatal("protection leaked after close")
	}
	if err := terminateCollection(ctx, db, driver, collection.ID, "revoked"); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&state, "id = ?", collection.ID).Error; err != nil {
		t.Fatal(err)
	}
	if state.UsedCount != 2 {
		t.Fatal("revocation after natural cleanup erased recorded usage")
	}
}

func TestPhase2ExpiredCollectionCanStillBeActivelyRevoked(t *testing.T) {
	db, driver, _, collection, manager := publishedCollectionFixture(t)
	read, err := OpenCollectionRead(context.Background(), db, driver, collection.Code, collection.ID, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	expireCollectionFixture(t, db, collection.ID)
	if err := CleanupCollections(context.Background(), db, driver); err != nil {
		t.Fatal(err)
	}
	status, err := RevokeManagedCollection(context.Background(), db, driver, manager)
	if err != nil || status.State != "revoked" || status.CleanupPending {
		t.Fatalf("revoke expired ZIP: %+v %v", status, err)
	}
	if read.Context.Err() == nil {
		t.Fatal("active revocation did not cancel whole ZIP")
	}
	if _, err := read.OpenMember(driver, 1, ""); err == nil {
		t.Fatal("revoked authority opened later member")
	}
}

func TestPhase2CollectionAdmissionVersionAndDynamicConcurrency(t *testing.T) {
	db, driver, _, collection, _ := publishedCollectionFixture(t)
	ctx := context.Background()
	first, err := OpenCollectionRead(ctx, db, driver, collection.Code, collection.ID, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if _, err := OpenCollectionRead(ctx, db, driver, collection.Code, collection.ID, "", 1); !errors.Is(err, ErrDownloadBusy) {
		t.Fatalf("ignored cap: %v", err)
	}
	second, err := OpenCollectionRead(ctx, db, driver, collection.Code, collection.ID, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := OpenCollectionRead(ctx, db, driver, collection.Code, collection.ID, "", 1); !errors.Is(err, ErrDownloadBusy) {
		t.Fatal("lowering cap admitted another ZIP")
	}
	if first.Context.Err() != nil || second.Context.Err() != nil {
		t.Fatal("lowering cap killed existing request")
	}
	var member model.FileCode
	if err := db.Where("code = ?", collection.Members[1].Code).Take(&member).Error; err != nil {
		t.Fatal(err)
	}
	if err := driver.SaveFile(ctx, strings.NewReader("edit"), member.GetRelativePath(), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if _, err := first.OpenMember(driver, 1, ""); !errors.Is(err, ErrDownloadChanged) {
		t.Fatalf("changed unopened source accepted: %v", err)
	}
}

func TestPhase2DownloadUsesOuterDeadlineAndAdaptiveBuffer(t *testing.T) {
	f := newClaimFixture(t)
	claim := f.claim(t)
	tx := transfer.New(context.Background(), 3*time.Hour, time.Minute)
	defer tx.Close()
	read, err := OpenClaimDownload(tx.Context, f.db, f.driver, f.file.Code, claim.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if !read.Deadline.Equal(tx.Deadline) {
		t.Fatal("inner transfer shortened configured total deadline")
	}
	for size, want := range map[int64]int{0: 32 << 10, (1 << 20) - 1: 32 << 10, 1 << 20: 64 << 10, 16 << 20: 128 << 10, 128 << 20: 256 << 10, 10 << 30: 256 << 10} {
		if got := ZipBufferSize([]CollectionMemberStatus{{CollectionMember: model.CollectionMember{Size: size}}}); got != want {
			t.Fatalf("size %d buffer %d want %d", size, got, want)
		}
	}
}

func TestPhase2CollectionSizePolicyAndInvalidAdminConfig(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("c", 64))
	input := collectionInput(t)
	cfg.CollectionMaxBytes = 7
	if _, err := InitCollection(ctx, db, cfg, driver, input); !errors.Is(err, ErrCollectionPolicy) {
		t.Fatal("init exceeded collection cap", err)
	}
	cfg.CollectionMaxBytes = 8
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	for i := range input.Files {
		finishCollectionMember(t, ctx, db, driver, cfg, input, collection, i)
	}
	cfg.CollectionMaxBytes = 7
	if _, err := PublishCollection(ctx, db, cfg); !errors.Is(err, ErrCollectionPolicy) {
		t.Fatal("publish ignored tightened cap", err)
	}
	manager := config.NewConfigManager(nil)
	for key, value := range map[string]interface{}{"download_timeout_seconds": 0, "download_idle_seconds": 3601, "download_rate_bytes": 1023, "collection_zip_concurrency": 17, "collection_max_bytes": -1} {
		if err := UpdateAdminConfig(db, manager, map[string]interface{}{key: value}); err == nil {
			t.Fatalf("accepted %s=%v", key, value)
		}
	}
	if err := UpdateAdminConfig(db, manager, map[string]interface{}{"download_rate_bytes": "1024", "download_timeout_seconds": 86400}); err != nil {
		t.Fatal(err)
	}
	if manager.Get().DownloadRateBytes != 1024 {
		t.Fatal("valid policy not published")
	}
}
