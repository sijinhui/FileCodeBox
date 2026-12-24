package repository_test

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/service"
	"filecodebox/internal/storage/backend"

	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

//go:embed testdata/python_v271.sql
var legacySchema string

// 验证旧已发布文件继续可读；无凭证的旧分片冻结并保留原后端清理路径。
func TestPythonFilesAndChunksSurviveMigrationAndRestart(t *testing.T) {
	root := t.TempDir()
	dsn := filepath.Join(root, "filecodebox.db")
	old, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Exec(legacySchema).Error; err != nil {
		t.Fatal(err)
	}
	created := time.Now().In(service.CstLocation).Format("2006-01-02 15:04:05")
	if err := old.Exec(`INSERT INTO keyvalue(key,value) VALUES ('settings',
		'{"name":"Python fixture","file_storage":"local","enable_chunk":1}')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := old.Exec(`INSERT INTO filecodes(code,prefix,suffix,uuid_file_name,file_path,size,expired_count,created_at)
		VALUES ('PYFILE','legacy','.txt','legacy.txt','share/data/original',11,-1,?)`, created).Error; err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		name = filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("share/data/original/legacy.txt", "Python file")
	firstHash := sha256.Sum256([]byte("abcd"))
	for _, id := range []string{"python-resume", "python-cancel"} {
		for index, hash := range map[int]string{-1: "browser-fingerprint", 0: hex.EncodeToString(firstHash[:])} {
			if err := old.Exec(`INSERT INTO uploadchunk(upload_id,chunk_index,chunk_hash,total_chunks,file_size,
				chunk_size,created_at,file_name,completed,save_path) VALUES (?,?,?,2,6,4,?,'legacy.bin',?,?)`,
				id, index, hash, created, index >= 0, "share/data/"+id+"/legacy.bin").Error; err != nil {
				t.Fatal(err)
			}
		}
		write("share/data/"+id+"/chunks/"+id+"/0.part", "abcd")
	}
	connection, _ := old.DB()
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	static := config.DefaultStaticConfig()
	static.Storage.Local.RootPath = filepath.Join(root, "new-go-uploads")
	static.Storage.Local.TempPath = filepath.Join(root, "new-go-temp")
	var db *gorm.DB
	var manager *backend.Manager
	var cfg *config.ConfigManager
	start := func() {
		t.Helper()
		db, err = repository.InitDB(dsn)
		if err != nil {
			t.Fatal(err)
		}
		settings, err := repository.LoadDynamicConfig(db)
		if err != nil {
			t.Fatal(err)
		}
		cfg = config.NewConfigManager(settings)
		manager, err = backend.NewManager(db, cfg, static, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	stop := func() {
		t.Helper()
		if err := manager.Close(); err != nil {
			t.Fatal(err)
		}
		connection, _ := db.DB()
		if err := connection.Close(); err != nil {
			t.Fatal(err)
		}
	}
	start()
	ctx := context.Background()
	checkDownload := func(code, want string) *model.FileCode {
		t.Helper()
		file, err := service.GetCodeFileByCode(db, code, true)
		if err != nil {
			t.Fatal(err)
		}
		object, err := service.OpenDownload(ctx, manager, file, "")
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(object.Stream)
		closeErr := object.Close()
		if readErr != nil || closeErr != nil || string(body) != want {
			t.Fatalf("download %s: %q, %v, %v", code, body, readErr, closeErr)
		}
		return file
	}
	file := checkDownload("PYFILE", "Python file")
	legacyID := file.StorageID
	if legacyID == "" || legacyID == cfg.Get().StorageID {
		t.Fatal("legacy data must keep its Python root")
	}
	stop()
	start()
	defer stop()
	checkDownload("PYFILE", "Python file")
	if _, err := service.GetUploadStatus(ctx, db, "python-resume"); err != service.ErrUploadUpgradeRequired {
		t.Fatalf("legacy session granted status without a capability: %v", err)
	}
	if _, _, err := service.UploadChunk(ctx, db, cfg.Get(), manager, "python-resume", 1, strings.NewReader("ef")); err != service.ErrUploadUpgradeRequired {
		t.Fatalf("legacy session allowed an unowned write: %v", err)
	}
	if _, _, err := service.CompleteChunkUpload(ctx, db, cfg.Get(), manager, "python-resume", 1, "day"); err != service.ErrUploadUpgradeRequired {
		t.Fatalf("legacy session allowed publication: %v", err)
	}
	for _, id := range []string{"python-resume", "python-cancel"} {
		if err := service.CleanupChunkUpload(ctx, db, cfg.Get(), manager, id); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, "share/data", id, "chunks", id, "0.part")); err != nil {
			t.Fatalf("legacy chunk removed before its original deadline: %v", err)
		}
		if err := db.Model(&model.UploadChunk{}).Where("upload_id = ?", id).Update("expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
		if err := service.CleanupChunkUpload(ctx, db, cfg.Get(), manager, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"python-resume", "python-cancel"} {
		if _, err := os.Stat(filepath.Join(root, "share/data", id, "chunks", id)); !os.IsNotExist(err) {
			t.Fatalf("legacy chunks were not cleaned: %s %v", id, err)
		}
	}
	// 原 Python 表保留用于离线核对，不随 Go 的提交/清理删除。
	var count int64
	if err := db.Table("uploadchunk").Count(&count).Error; err != nil || count != 4 {
		t.Fatalf("source tables changed: %d %v", count, err)
	}
	stop()
	start()
	checkDownload("PYFILE", "Python file")
}
