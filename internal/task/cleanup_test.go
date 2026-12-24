package task

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/internal/storage/local"

	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupTaskTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open sqlite in-memory db: %v", err)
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
		t.Fatalf("failed to auto migrate: %v", err)
	}

	return db
}

func TestPruneEmptyDirectories(t *testing.T) {
	tmpDir := t.TempDir()

	emptySubDir := filepath.Join(tmpDir, "level1", "level2", "empty")
	_ = os.MkdirAll(emptySubDir, 0755)

	nonEmptySubDir := filepath.Join(tmpDir, "keep", "files")
	_ = os.MkdirAll(nonEmptySubDir, 0755)
	_ = os.WriteFile(filepath.Join(nonEmptySubDir, "data.txt"), []byte("hello"), 0644)

	PruneEmptyDirectories(tmpDir)

	// emptySubDir 以及其所有父级空目录 level1, level2 应该全被清理
	if _, err := os.Stat(emptySubDir); !os.IsNotExist(err) {
		t.Errorf("expected empty subdirectory to be removed")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "level1")); !os.IsNotExist(err) {
		t.Errorf("expected parent empty directory level1 to be recursively removed")
	}

	// 包含文件的目录应该保留
	if _, err := os.Stat(filepath.Join(nonEmptySubDir, "data.txt")); err != nil {
		t.Errorf("expected non-empty directory to be retained")
	}
}

func TestCleanExpiredFiles(t *testing.T) {
	db := setupTaskTestDB(t)
	cfgMgr := config.NewConfigManager(config.DefaultDynamicConfig())
	tmpDir := t.TempDir()
	uploadRoot := filepath.Join(tmpDir, "uploads")
	tempRoot := filepath.Join(tmpDir, "temp")
	driver, _ := local.NewDriver(uploadRoot, tempRoot)

	ctx := context.Background()

	// 1. 创建已过期文件
	past := time.Now().In(service.CstLocation).Add(-10 * time.Minute)
	expiredFile := model.FileCode{
		Code:         "EXPIRE01",
		Prefix:       "expired",
		Suffix:       ".txt",
		UUIDFileName: "uuid-expired.txt",
		FilePath:     "share/data",
		Size:         10,
		ExpiredAt:    &past,
		ExpiredCount: -1,
		CreatedAt:    past.Add(-time.Hour),
	}
	db.Create(&expiredFile)
	expPath := filepath.Join(uploadRoot, "share/data", "uuid-expired.txt")
	_ = os.MkdirAll(filepath.Dir(expPath), 0755)
	_ = os.WriteFile(expPath, []byte("expired!!"), 0644)

	// 2. 创建有效文件
	future := time.Now().In(service.CstLocation).Add(24 * time.Hour)
	activeFile := model.FileCode{
		Code:         "ACTIVE01",
		Prefix:       "active",
		Suffix:       ".txt",
		UUIDFileName: "uuid-active.txt",
		FilePath:     "share/data",
		Size:         10,
		ExpiredAt:    &future,
		ExpiredCount: 5,
		CreatedAt:    time.Now().In(service.CstLocation),
	}
	db.Create(&activeFile)
	actPath := filepath.Join(uploadRoot, "share/data", "uuid-active.txt")
	_ = os.WriteFile(actPath, []byte("active!"), 0644)

	// 3. 执行清理
	CleanExpiredFiles(ctx, db, cfgMgr, driver, uploadRoot)

	// 验证已过期文件记录与物理文件被删除
	var checkExp model.FileCode
	if err := db.Where("code = ?", "EXPIRE01").First(&checkExp).Error; err != gorm.ErrRecordNotFound {
		t.Errorf("expired file record should have been deleted from DB")
	}
	if _, err := os.Stat(expPath); !os.IsNotExist(err) {
		t.Errorf("expired physical file should have been deleted from disk")
	}

	// 验证有效文件仍然存在
	var checkAct model.FileCode
	if err := db.Where("code = ?", "ACTIVE01").First(&checkAct).Error; err != nil {
		t.Errorf("active file record should remain in DB: %v", err)
	}
	if _, err := os.Stat(actPath); err != nil {
		t.Errorf("active physical file should remain on disk")
	}
}

func TestCleanIncompleteUploadsAndPresign(t *testing.T) {
	db := setupTaskTestDB(t)
	cfgMgr := config.NewConfigManager(config.DefaultDynamicConfig())
	tmpDir := t.TempDir()
	driver, _ := local.NewDriver(tmpDir, filepath.Join(tmpDir, "temp"))
	ctx := context.Background()

	// 1. 创建超期切片会话
	past := time.Now().In(service.CstLocation).Add(-48 * time.Hour)
	chunkSession := model.UploadChunk{
		UploadID:    "old_chunk_session_123",
		ChunkIndex:  -1,
		ChunkHash:   "dummy",
		TotalChunks: 5,
		FileSize:    1024,
		ChunkSize:   200,
		FileName:    "large.bin",
		SavePath:    "share/data/large.bin",
		CreatedAt:   past,
		Completed:   false,
	}
	db.Create(&chunkSession)
	db.Create(&model.StorageReservation{
		Token: "chunk:old_chunk_session_123",
		Size:  1024,
	})

	CleanIncompleteUploads(ctx, db, cfgMgr, driver)

	var checkChunk model.UploadChunk
	if err := db.Where("upload_id = ?", "old_chunk_session_123").First(&checkChunk).Error; err != gorm.ErrRecordNotFound {
		t.Errorf("old chunk session should have been deleted")
	}

	// 2. 创建过期预签名会话
	presignSession := model.PresignUploadSession{
		UploadID:  "old_presign_session_456",
		FileName:  "direct.bin",
		FileSize:  512,
		SavePath:  "share/data/direct.bin",
		Mode:      "direct",
		ExpiresAt: time.Now().In(service.CstLocation).Add(-10 * time.Minute),
	}
	db.Create(&presignSession)
	db.Create(&model.StorageReservation{
		Token: "presign:old_presign_session_456",
		Size:  512,
	})

	CleanExpiredPresignSessions(ctx, db, cfgMgr, driver)

	var checkPresign model.PresignUploadSession
	if err := db.Where("upload_id = ?", "old_presign_session_456").First(&checkPresign).Error; err != gorm.ErrRecordNotFound {
		t.Errorf("expired presign session should have been deleted")
	}
}
