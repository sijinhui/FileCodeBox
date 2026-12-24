package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/pkg/hash"
	"filecodebox/pkg/token"
	"filecodebox/pkg/validator"
)

func TestNaturalFileExpiryMarksPickupReservationExpired(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	manager := "m1." + strings.Repeat("e", 64)
	ctx := WithManagementCredential(uploadTestContext(t), manager)
	init, err := InitChunkUpload(ctx, db, cfg, "expiring.txt", 4, 4, "hash-exp")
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
	var file model.FileCode
	if err := db.Where("code = ?", code).Take(&file).Error; err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Minute)
	if err := db.Model(&file).Update("expired_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if err := CleanupExpiredFile(context.Background(), db, driver, file.ID); err != nil {
		t.Fatal(err)
	}
	status, err := PublicPickupStatus(db, code, init.PublicationID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != UploadExpired {
		t.Fatalf("expected pickup reservation state %q after natural expiry, got %q", UploadExpired, status.State)
	}
	managed, err := ManagedShare(db, manager)
	if err != nil {
		t.Fatal(err)
	}
	if managed.State != UploadExpired {
		t.Fatalf("expected share management state %q, got %q", UploadExpired, managed.State)
	}
}

func TestInitChunkUploadPreservesPlusAndPercentInFileName(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	rawName := "C++_guide%20v1.txt"
	init, err := InitChunkUpload(ctx, db, cfg, rawName, 4, 4, "hash-plus")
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
	file, err := GetCodeFileByCode(db, code, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := file.Prefix + file.Suffix; got != rawName {
		t.Fatalf("filename corrupted by query unescape: got %q, want %q", got, rawName)
	}
}

func TestPublishNonDeliveryCollectionRevalidatesFileTypeEvidence(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	manager := "m1." + strings.Repeat("c", 64)
	ctx := WithManagementCredential(uploadTestContext(t), manager)
	cap1 := uploadTestContext(t).Value(uploadCredentialKey{}).(string)
	cap2 := uploadTestContext(t).Value(uploadCredentialKey{}).(string)
	pngHeader := "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 16)
	input := CollectionInput{
		ExpireValue: 1,
		ExpireStyle: "day",
		Files: []CollectionFileInput{
			{Name: "disguised.txt", Size: int64(len(pngHeader)), Fingerprint: "png-as-txt", Capability: cap1},
			{Name: "normal.txt", Size: 4, Fingerprint: "plain-txt", Capability: cap2},
		},
	}
	col, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	for i, payload := range []string{pngHeader, "data"} {
		capTok := input.Files[i].Capability
		memberCtx := WithManagementCredential(WithUploadCredential(ctx, capTok), "")
		member := col.Members[i]
		if member.Kind == "presign" {
			if _, err := CommitProxyUpload(memberCtx, db, cfg, driver, &model.PresignUploadSession{UploadID: member.UploadID}, strings.NewReader(payload), int64(len(payload)), "text/plain"); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, _, err := UploadChunk(memberCtx, db, cfg, driver, member.UploadID, 0, strings.NewReader(payload)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := CompleteChunkUpload(memberCtx, db, cfg, driver, member.UploadID, 1, "day"); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Tighten system AllowedFileTypes after member upload but before collection publish.
	cfg.AllowedFileTypes = []string{".txt"}
	_, err = PublishCollection(ctx, db, cfg)
	if !errors.Is(err, validator.ErrDisallowedType) {
		t.Fatalf("expected validator.ErrDisallowedType for disguised PNG bytes, got %v", err)
	}
}

func TestAdminFileMetadataBatchUpdateAndCodeSync(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	exp := time.Now().UTC().Add(time.Hour)
	file := model.FileCode{
		Code:         "OLD01",
		Prefix:       "doc",
		Suffix:       ".txt",
		ExpiredAt:    &exp,
		ExpiredCount: 1,
	}
	if err := db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	mgmt := model.ShareManagement{
		TokenHash:    strings.Repeat("f", 64),
		FileID:       file.ID,
		Code:         "OLD01",
		Name:         "doc.txt",
		State:        UploadReady,
		ExpiredAt:    &exp,
		ExpiredCount: 1,
	}
	if err := db.Create(&mgmt).Error; err != nil {
		t.Fatal(err)
	}

	// 1. UpdateFileMetadata with noteSet=true, note=nil clears existing note while keeping tags.
	initialNote := "important note"
	if _, err := UpdateFileMetadata(db, file.ID, &initialNote, []string{"ops", "prod"}, true, true); err != nil {
		t.Fatal(err)
	}
	cleared, err := UpdateFileMetadata(db, file.ID, nil, nil, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Note != "" || len(cleared.Tags) != 2 {
		t.Fatalf("expected cleared note and preserved tags, got %+v", cleared)
	}

	// 2. BatchUpdateFiles with clearExpiredAt=true and explicit expiredCount=5 preserves count=5.
	targetCount := 5
	if _, err := BatchUpdateFiles(db, []uint{file.ID}, nil, &targetCount, true); err != nil {
		t.Fatal(err)
	}
	var reloaded model.FileCode
	if err := db.First(&reloaded, file.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.ExpiredAt != nil || reloaded.ExpiredCount != 5 {
		t.Fatalf("expected ExpiredAt=nil and ExpiredCount=5, got %v / %d", reloaded.ExpiredAt, reloaded.ExpiredCount)
	}

	// 3. BatchUpdateFiles rejects > MaxAdminBatchIDs.
	oversized := make([]uint, MaxAdminBatchIDs+1)
	for i := range oversized {
		oversized[i] = uint(i + 1)
	}
	if _, err := BatchUpdateFiles(db, oversized, nil, &targetCount, false); err == nil {
		t.Fatal("expected oversized batch IDs to be rejected")
	}

	// 4. UpdateFile code change validates whitespace and syncs ShareManagement.Code.
	badCode := "BAD CODE"
	if err := UpdateFile(db, file.ID, &badCode, nil, nil, nil, nil); err == nil {
		t.Fatal("expected code with whitespace to be rejected")
	}
	newCode := "NEW99"
	if err := UpdateFile(db, file.ID, &newCode, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	var updatedMgmt model.ShareManagement
	if err := db.Where("token_hash = ?", mgmt.TokenHash).First(&updatedMgmt).Error; err != nil {
		t.Fatal(err)
	}
	if updatedMgmt.Code != "NEW99" {
		t.Fatalf("expected ShareManagement.Code synced to NEW99, got %q", updatedMgmt.Code)
	}
}

func TestAdminPasswordPrefixAndTokenGuardIsolation(t *testing.T) {
	db := setupAdminTestDB(t)
	initialCfg := config.DefaultDynamicConfig()
	initialHash, err := hash.HashPassword("InitialPass123")
	if err != nil {
		t.Fatal(err)
	}
	initialCfg.AdminToken = initialHash
	initialCfg.JWTSecret = "stable-shared-jwt-secret-key"
	cfgMgr := config.NewConfigManager(initialCfg)

	oldAdminJWT, _, err := token.CreateAdminToken(initialCfg.JWTSecret, 3600, initialCfg.AdminToken)
	if err != nil {
		t.Fatal(err)
	}
	selectTok := token.GetSelectToken("12345", initialCfg.JWTSecret, 0)

	// Plaintext password starting with "scrypt$" must still be hashed, not stored verbatim.
	trickyPassword := "scrypt$MyCustomPlainPassword1!"
	if err := UpdateAdminConfig(db, cfgMgr, map[string]interface{}{
		"admin_token": trickyPassword,
	}); err != nil {
		t.Fatal(err)
	}
	after := cfgMgr.Get()
	if after.AdminToken == trickyPassword || !hash.IsPasswordHashed(after.AdminToken) {
		t.Fatalf("expected tricky password starting with scrypt$ to be hashed, got %q", after.AdminToken)
	}
	if !hash.VerifyPassword(trickyPassword, after.AdminToken) {
		t.Fatal("hashed tricky password failed verification")
	}
	if after.JWTSecret != "stable-shared-jwt-secret-key" {
		t.Fatalf("expected shared JWTSecret not to rotate on admin password change, got %q", after.JWTSecret)
	}
	if !token.VerifySelectToken(selectTok, "12345", after.JWTSecret) {
		t.Fatal("select token broke after admin password update")
	}
	if _, err := token.VerifyAdminToken(oldAdminJWT, after.JWTSecret, after.AdminToken); err == nil {
		t.Fatal("expected old admin JWT to be invalidated by TokenGuard after password change")
	}
	newAdminJWT, _, err := token.CreateAdminToken(after.JWTSecret, 3600, after.AdminToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := token.VerifyAdminToken(newAdminJWT, after.JWTSecret, after.AdminToken); err != nil {
		t.Fatalf("new admin JWT failed verification: %v", err)
	}
}

func TestDeleteLocalFileBlocksActiveLocalRefShare(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	localRoot := t.TempDir()
	physFile := filepath.Join(localRoot, "archive.tar")
	if err := os.WriteFile(physFile, []byte("nas-file-payload"), 0644); err != nil {
		t.Fatal(err)
	}
	shared, err := ShareLocalFile(db, localRoot, "archive.tar", 1, "day", *config.DefaultDynamicConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteLocalFile(localRoot, "archive.tar", db); err == nil {
		t.Fatal("expected DeleteLocalFile to reject file referenced by active local-ref share")
	}
	if _, err := os.Stat(physFile); err != nil {
		t.Fatalf("physical NAS file should remain untouched: %v", err)
	}
	shareID := shared["id"].(uint)
	if err := db.Delete(&model.FileCode{}, shareID).Error; err != nil {
		t.Fatal(err)
	}
	if err := DeleteLocalFile(localRoot, "archive.tar", db); err != nil {
		t.Fatalf("expected DeleteLocalFile to succeed after share removal: %v", err)
	}
}

func TestDashboardSysUptimeNormalizesFormatsToUnixMillis(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	cfg := *config.DefaultDynamicConfig()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	expectedTime := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	expectedMillis := expectedTime.UnixMilli()

	for _, raw := range []string{
		`"2026-12-19T10:00:00Z"`,
		`2026-12-19T10:00:00Z`,
		`1797674400`,
		`1797674400000`,
	} {
		db.Where("`key` = ?", "sys_start").Delete(&model.KeyValue{})
		if err := db.Create(&model.KeyValue{Key: "sys_start", Value: raw}).Error; err != nil {
			t.Fatal(err)
		}
		dash, err := BuildDashboard(db, cfg, now)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := dash["sys_uptime"].(int64)
		if !ok || got != expectedMillis {
			t.Fatalf("raw sys_start=%s: got sys_uptime=%v (%T), want %d", raw, dash["sys_uptime"], dash["sys_uptime"], expectedMillis)
		}
	}
}
