package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage/local"
)

func TestDashboardStorageUsedMatchesCapacityBusinessUsedWithTextShares(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	cfg := *config.DefaultDynamicConfig()
	now := time.Now().UTC()
	exp := now.Add(time.Hour)
	textBody := "hello-quota-consistency"
	textShare := model.FileCode{
		Code:         "TXT01",
		Prefix:       "Text",
		Suffix:       ".txt",
		Size:         int64(len(textBody)),
		Text:         &textBody,
		ExpiredAt:    &exp,
		ExpiredCount: -1,
	}
	fileShare := model.FileCode{
		Code:         "BIN01",
		Prefix:       "demo",
		Suffix:       ".bin",
		UUIDFileName: "demo.bin",
		FilePath:     "share/data",
		Size:         1024,
		ExpiredAt:    &exp,
		ExpiredCount: -1,
	}
	localRef := model.FileCode{
		Code:         "NAS01",
		Prefix:       "nas",
		Suffix:       ".iso",
		UUIDFileName: "nas.iso",
		FilePath:     LocalRefMarker,
		Size:         999999,
		ExpiredAt:    &exp,
		ExpiredCount: -1,
	}
	for _, rec := range []*model.FileCode{&textShare, &fileShare, &localRef} {
		if err := db.Create(rec).Error; err != nil {
			t.Fatal(err)
		}
	}

	capacity, err := BuildCapacityOverview(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	wantUsed := textShare.Size + fileShare.Size
	if capacity.Business.Used != wantUsed {
		t.Fatalf("capacity business used = %d, want %d", capacity.Business.Used, wantUsed)
	}

	dashboard, err := BuildDashboard(db, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	if dashboard["storage_used"] != fmt.Sprint(wantUsed) {
		t.Fatalf("dashboard storage_used = %v, want %d", dashboard["storage_used"], wantUsed)
	}

	list, err := ListFiles(db, 1, 10, "", "", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	summary := list["summary"].(map[string]interface{})
	if summary["storage_used"] != wantUsed {
		t.Fatalf("file list summary.storage_used = %v, want %d", summary["storage_used"], wantUsed)
	}
}

func TestLocalStatStampDetectsInPlaceFileModification(t *testing.T) {
	root := t.TempDir()
	db, err := repository.InitDB(filepath.Join(root, "stat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	// Verify WAL mode and required indexes exist on newly initialized DB
	var journalMode string
	if err := db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error; err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", journalMode)
	}
	for _, col := range []string{"ExpiredAt", "CreatedAt", "UploadID"} {
		if !db.Migrator().HasIndex(&model.FileCode{}, col) {
			t.Fatalf("missing index on FileCode.%s", col)
		}
	}

	driver, err := local.NewDriver(root, filepath.Join(root, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "share", "data")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	physPath := filepath.Join(dataDir, "sample.bin")
	if err := os.WriteFile(physPath, []byte("original-bytes-1234"), 0644); err != nil {
		t.Fatal(err)
	}
	exp := time.Now().UTC().Add(time.Hour)
	fc := model.FileCode{
		Code:         "STAT1",
		Prefix:       "sample",
		Suffix:       ".bin",
		FilePath:     "share/data",
		UUIDFileName: "sample.bin",
		Size:         19,
		ExpiredAt:    &exp,
		ExpiredCount: -1,
	}
	if err := db.Create(&fc).Error; err != nil {
		t.Fatal(err)
	}

	read, err := OpenAdminDownload(context.Background(), db, driver, fc.ID, root)
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()

	buf := make([]byte, 8)
	if _, err := io.ReadFull(read.Payload.Stream, buf); err != nil {
		t.Fatal(err)
	}
	// Mutate file size on disk while stream is open; next Read must catch stamp mismatch
	if err := os.WriteFile(physPath, []byte("mutated-longer-bytes-123456"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := read.Payload.Stream.Read(buf); !errors.Is(err, ErrDownloadChanged) {
		t.Fatalf("expected ErrDownloadChanged after in-place modification, got %v", err)
	}
}
