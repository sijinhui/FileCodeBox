package repository

import (
	_ "embed"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

//go:embed testdata/python_v271.sql
var pythonV271Schema string

func legacyFixture(t *testing.T, file string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(file), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(pythonV271Schema).Error; err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO filecodes(id,code,prefix,suffix,text,size,created_at,expired_at,expired_count) VALUES (42,'OLD42','Text','.txt','旧文本',9,'2030-01-02 08:00:00','2030-01-03T08:00:00+08:00',-1)`,
		`INSERT INTO keyvalue(key,value,created_at) VALUES ('settings','{"admin_token":"legacy-password","name":"旧站点","uploadSize":67108864,"trustedProxies":"127.0.0.1,10.0.0.0/8","opendal_scheme":"fs","opendal_fs_root":"/legacy/files"}','2030-01-02 08:00:00')`,
		`INSERT INTO uploadchunk(upload_id,chunk_index,chunk_hash,total_chunks,file_size,chunk_size,created_at,file_name,completed,save_path) VALUES ('legacy-chunk',-1,'fingerprint',1,4,4,'2030-01-02T08:00:00+08:00','a.txt',0,'share/chunk/a.txt')`,
		`INSERT INTO presignuploadsession(upload_id,file_name,file_size,save_path,mode,created_at,expires_at) VALUES ('legacy-direct','a.txt',4,'share/direct/a.txt','direct','2030-01-02 08:00:00','2030-01-02 09:00:00')`,
		`INSERT INTO storagereservation(token,size,expires_at) VALUES ('presign:legacy-direct',4,'2030-01-02 09:00:00+08:00')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func closeTestDB(t *testing.T, db *gorm.DB) {
	t.Helper()
	connection, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationPythonSchemaAndBackup(t *testing.T) {
	file := filepath.Join(t.TempDir(), "python.db")
	old := legacyFixture(t, file)
	closeTestDB(t, old)
	db, err := InitDB(file)
	if err != nil {
		t.Fatal(err)
	}
	var share model.FileCode
	if err := db.First(&share, 42).Error; err != nil {
		t.Fatal(err)
	}
	if share.Text == nil || *share.Text != "旧文本" || share.CreatedAt != time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC) || !share.ExpiredAt.Equal(time.Date(2030, 1, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("changed share or instant: %+v", share)
	}
	cfg, err := LoadDynamicConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "旧站点" || cfg.AdminToken != "legacy-password" || cfg.UploadSize != 67108864 || len(cfg.TrustedProxies) != 2 || string(cfg.LegacyStorageOptions["opendal_fs_root"]) != `"/legacy/files"` {
		t.Fatal("lost Python settings")
	}
	for table, want := range map[interface{}]int64{&model.UploadChunk{}: 1, &model.PresignUploadSession{}: 1, &model.StorageReservation{}: 2} {
		var count int64
		if err := db.Model(table).Count(&count).Error; err != nil || count != want {
			t.Fatalf("missing session/reservation: %T, %d, %v", table, count, err)
		}
	}
	var migration SchemaMigration
	if err := db.Take(&migration, "name = ?", portSchemaVersion).Error; err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(migration.BackupPath)
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatalf("backup missing or readable by other users: %v", err)
	}
	backup, err := gorm.Open(sqlite.Open(migration.BackupPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Migrator().HasTable("file_codes") {
		t.Fatal("backup must precede migration")
	}
	var count int64
	if err := backup.Table("filecodes").Count(&count).Error; err != nil || count != 1 {
		t.Fatal("backup cannot restore original data")
	}
	closeTestDB(t, backup)
	closeTestDB(t, db)
	// 重启不能重复复制 Python 表或再平移八小时。
	db, err = InitDB(file)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	var again model.FileCode
	if err := db.First(&again, 42).Error; err != nil || !again.CreatedAt.Equal(share.CreatedAt) {
		t.Fatalf("non-idempotent restart: %v", err)
	}
	backups, err := filepath.Glob(file + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatalf("unexpected repeated backups: %v", backups)
	}
}

func TestMigrationFailureRollsBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "invalid.db")
	old := legacyFixture(t, file)
	if err := old.Exec("UPDATE filecodes SET created_at = 'invalid-time'").Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, old)
	if _, err := InitDB(file); err == nil {
		t.Fatal("invalid time should stop migration")
	}
	db, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasTable("file_codes") || db.Migrator().HasTable("schema_migrations") {
		t.Fatal("partial migration was committed")
	}
	var body string
	if err := db.Raw("SELECT text FROM filecodes WHERE id = 42").Scan(&body).Error; err != nil || body != "旧文本" {
		t.Fatal("original data changed")
	}
}

func TestMigrationConcurrentStartup(t *testing.T) {
	file := filepath.Join(t.TempDir(), "concurrent.db")
	old := legacyFixture(t, file)
	closeTestDB(t, old)
	var group sync.WaitGroup
	errors := make(chan error, 2)
	start := make(chan struct{})
	for range 2 {
		group.Go(func() {
			<-start
			db, err := InitDB(file)
			if err == nil {
				connection, _ := db.DB()
				err = connection.Close()
			}
			errors <- err
		})
	}
	close(start)
	group.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestMigrationRefusesConflictingGoData(t *testing.T) {
	for _, kind := range []string{"share", "custom-settings", "initialized-settings", "empty-defaults"} {
		t.Run(kind, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "conflict.db")
			old := legacyFixture(t, file)
			if err := old.AutoMigrate(&model.FileCode{}, &model.KeyValue{}); err != nil {
				t.Fatal(err)
			}
			settings := config.DefaultDynamicConfig()
			switch kind {
			case "share":
				if err := old.Create(&model.FileCode{Code: "GOFILE", Prefix: "keep", ExpiredCount: -1}).Error; err != nil {
					t.Fatal(err)
				}
			case "custom-settings":
				settings.Name = "must keep this uninitialized setting"
			case "initialized-settings":
				settings.AdminToken = "scrypt$existing-account"
			}
			if err := SaveDynamicConfig(old, settings); err != nil {
				t.Fatal(err)
			}
			closeTestDB(t, old)
			db, err := InitDB(file)
			if kind == "empty-defaults" {
				if err != nil {
					t.Fatal(err)
				}
				defer closeTestDB(t, db)
				cfg, err := LoadDynamicConfig(db)
				if err != nil || cfg.Name != "旧站点" {
					t.Fatalf("empty Go defaults prevented recovery: %+v %v", cfg, err)
				}
				return
			}
			if err == nil {
				closeTestDB(t, db)
				t.Fatal("conflicting Go data was silently overwritten")
			}
			db, err = gorm.Open(sqlite.Open(file), &gorm.Config{})
			if err != nil {
				t.Fatal(err)
			}
			defer closeTestDB(t, db)
			var count int64
			if err := db.Table("filecodes").Count(&count).Error; err != nil || count != 1 {
				t.Fatal("Python source data changed")
			}
			cfg, err := LoadDynamicConfig(db)
			if err != nil || cfg.Name != settings.Name || cfg.AdminToken != settings.AdminToken {
				t.Fatal("existing Go configuration changed")
			}
			if db.Migrator().HasTable(&SchemaMigration{}) {
				t.Fatal("refused migration recorded a version")
			}
		})
	}
}
