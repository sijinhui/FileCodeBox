package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage/local"

	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func setupTestDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open memory sqlite: %v", err)
	}

	err = db.AutoMigrate(
		&model.FileCode{}, &model.ShareManagement{}, &model.PickupReservation{}, &model.Collection{}, &model.CollectionMember{},
		&model.DownloadClaim{},
		&model.UploadChunk{},
		&model.UploadSession{},
		&model.KeyValue{},
		&model.PresignUploadSession{},
		&model.StorageReservation{},
	)
	if err != nil {
		t.Fatalf("failed to migrate tables: %v", err)
	}
	return db
}

func TestTextShareLifecycle(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	ctx := context.Background()

	// 1. 成功创建文本分享
	code, err := CreateTextShare(ctx, db, cfg, "Hello, FileCodeBox!", 2, "count")
	if err != nil {
		t.Fatalf("CreateTextShare failed: %v", err)
	}
	if len(code) != 5 {
		t.Fatalf("expected 5-char code, got %s", code)
	}

	// 2. 根据取件码查询
	fc, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatalf("GetCodeFileByCode failed: %v", err)
	}
	if fc.Text == nil || *fc.Text != "Hello, FileCodeBox!" {
		t.Fatalf("expected text content match, got %v", fc.Text)
	}
	if fc.ExpiredCount != 2 {
		t.Fatalf("expected expired_count 2, got %d", fc.ExpiredCount)
	}

	// 3. 消费第一次
	if ok := ConsumeFileUsage(db, fc.ID); !ok {
		t.Fatal("first ConsumeFileUsage expected true")
	}
	fc1, _ := GetCodeFileByCode(db, code, true)
	if fc1.ExpiredCount != 1 || fc1.UsedCount != 1 {
		t.Fatalf("expected count=1, used=1, got count=%d, used=%d", fc1.ExpiredCount, fc1.UsedCount)
	}

	// 4. 消费第二次 (耗尽)
	if ok := ConsumeFileUsage(db, fc.ID); !ok {
		t.Fatal("second ConsumeFileUsage expected true")
	}
	fc2, _ := GetCodeFileByCode(db, code, false)
	if fc2.ExpiredCount != 0 || fc2.UsedCount != 2 {
		t.Fatalf("expected count=0, used=2, got count=%d, used=%d", fc2.ExpiredCount, fc2.UsedCount)
	}

	// 5. 第三次查询判定为已过期
	_, err = GetCodeFileByCode(db, code, true)
	if err != ErrFileExpired {
		t.Fatalf("expected ErrFileExpired, got %v", err)
	}

	// 6. 再次扣减失败
	if ok := ConsumeFileUsage(db, fc.ID); ok {
		t.Fatal("third ConsumeFileUsage expected false")
	}
}

func TestTextShareTooLarge(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	ctx := context.Background()

	largeText := strings.Repeat("A", 223*1024)
	_, err := CreateTextShare(ctx, db, cfg, largeText, 1, "day")
	if err != ErrTextTooLarge {
		t.Fatalf("expected ErrTextTooLarge, got %v", err)
	}
}

func TestMaxSaveSecondsEnforcement(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	cfg.MaxSaveSeconds = 3600 // 最大允许保存 1 小时
	ctx := context.Background()

	// 尝试保存 2 天，应被拦截拒绝
	_, err := CreateTextShare(ctx, db, cfg, "short message", 2, "day")
	if err == nil {
		t.Fatal("expected error exceeding max save time")
	}
	if !strings.Contains(err.Error(), "限制最长时间为 1小时") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestGetExpireInfoOverflowAndCountFallback(t *testing.T) {
	db := setupTestDB(t)

	// Overflow values that previously wrapped int64 time.Duration negative or small positive
	for _, value := range []int{106752, 213504, 1 << 30} {
		if _, _, _, _, err := GetExpireInfo(db, value, "day", 0, "secret"); !errors.Is(err, ErrMaxSaveExceed) {
			t.Fatalf("day=%d expected ErrMaxSaveExceed, got %v", value, err)
		}
		if _, _, _, _, err := GetExpireInfo(db, value, "hour", 3600, "secret"); !errors.Is(err, ErrMaxSaveExceed) {
			t.Fatalf("hour=%d expected ErrMaxSaveExceed, got %v", value, err)
		}
	}

	// Non-positive values must be rejected for timed and count styles
	for _, tc := range []struct {
		style string
		value int
	}{
		{"day", 0},
		{"day", -1},
		{"hour", 0},
		{"minute", -5},
		{"count", 0},
		{"count", -1},
	} {
		if _, _, _, _, err := GetExpireInfo(db, tc.value, tc.style, 0, "secret"); !errors.Is(err, ErrUploadExpiryPolicy) {
			t.Fatalf("%s=%d expected ErrUploadExpiryPolicy, got %v", tc.style, tc.value, err)
		}
	}

	// Count shares must remain usable when max_save_seconds < 86400 (clamped to max_save_seconds)
	now := time.Now().UTC()
	expAt, expCount, usedCount, code, err := GetExpireInfo(db, 3, "count", 3600, "secret")
	if err != nil {
		t.Fatalf("count share with max_save_seconds=3600 failed: %v", err)
	}
	if expAt == nil || expCount != 3 || usedCount != 0 || code == "" {
		t.Fatalf("unexpected count share info: expAt=%v expCount=%d used=%d code=%q", expAt, expCount, usedCount, code)
	}
	if delta := expAt.Sub(now); delta <= 0 || delta > time.Hour+5*time.Second {
		t.Fatalf("expected count share deadline <= 1h, got delta=%v", delta)
	}

	// Forever remains valid even with expireValue=0
	expAt, expCount, _, _, err = GetExpireInfo(db, 0, "forever", 3600, "secret")
	if err != nil || expAt != nil || expCount != -1 {
		t.Fatalf("forever share failed: expAt=%v expCount=%d err=%v", expAt, expCount, err)
	}
}

func TestBuildSelectDetail(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	ctx := context.Background()
	driver, err := local.NewDriver(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// 文本分享：detail 中 download_url 应为 nil
	code, err := CreateTextShare(ctx, db, cfg, "Text Note", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	fc, _ := GetCodeFileByCode(db, code, true)
	detail, err := BuildSelectDetail(ctx, fc, driver, "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if detail["download_url"] != nil {
		t.Fatalf("expected nil download_url for text, got %v", detail["download_url"])
	}
	if detail["text"] != "Text Note" {
		t.Fatalf("expected text value 'Text Note', got %v", detail["text"])
	}
}
