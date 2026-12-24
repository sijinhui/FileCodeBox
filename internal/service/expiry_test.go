package service

import (
	"testing"
	"time"

	"filecodebox/internal/model"
)

func TestExpiredCountShareCannotBeConsumedBeforeCleanup(t *testing.T) {
	db := setupTestDB(t)
	past := time.Now().UTC().Add(-time.Minute)
	file := model.FileCode{Code: "12345", ExpiredCount: 3, ExpiredAt: &past}
	if err := db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	if ConsumeFileUsage(db, file.ID) {
		t.Fatal("a count share was consumed after its deadline")
	}
	if _, err := GetCodeFileByCode(db, file.Code, true); err != ErrFileExpired {
		t.Fatalf("expired lookup succeeded before cleanup: %v", err)
	}
	if err := db.First(&file, file.ID).Error; err != nil || file.UsedCount != 0 || file.ExpiredCount != 3 {
		t.Fatalf("rejected consumption changed accounting: %+v %v", file, err)
	}
}
