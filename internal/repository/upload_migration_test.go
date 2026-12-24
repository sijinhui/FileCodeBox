package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func oldGoUploadFixture(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}, &model.FileCode{}, &model.UploadChunk{}, &model.PresignUploadSession{}, &model.StorageReservation{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{portSchemaVersion, utcSchemaVersion} {
		if err := db.Create(&SchemaMigration{Name: name, Origin: "go", AppliedAt: time.Now().UTC()}).Error; err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().UTC().Add(-time.Hour)
	chunk := model.UploadChunk{UploadID: "legacy-go", ChunkIndex: -1, FileName: "old.txt", FileSize: 4, ChunkSize: 4,
		TotalChunks: 1, SavePath: "share/old.txt", StorageID: "old-backend", ExpiresAt: &past}
	if err := db.Create(&chunk).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"legacy-presign", "published-presign"} {
		p := model.PresignUploadSession{UploadID: id, FileName: "old.txt", FileSize: 6, SavePath: "share/" + id + ".txt", StorageID: "old-backend", ExpiresAt: past, Mode: "proxy"}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&model.FileCode{Code: "OLD-CODE", UploadID: "published-presign", Size: 6, StorageID: "old-backend", FilePath: "share", UUIDFileName: "published-presign.txt", ExpiredCount: -1}).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func TestUploadMigrationBacksUpExistingGoAndRestoresQuotaWithoutOwners(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old-go.sqlite")
	old := oldGoUploadFixture(t, path)
	closeTestDB(t, old)
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var migration SchemaMigration
	if err := db.First(&migration, "name = ?", uploadSchemaVersion).Error; err != nil {
		t.Fatal(err)
	}
	backup, err := gorm.Open(sqlite.Open(migration.BackupPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Migrator().HasTable(&model.UploadSession{}) {
		t.Fatal("backup was taken after extending the schema")
	}
	var oldReservations int64
	if err := backup.Model(&model.StorageReservation{}).Count(&oldReservations).Error; err != nil || oldReservations != 0 {
		t.Fatal("backup did not preserve original quota state")
	}
	closeTestDB(t, backup)
	var reservations []model.StorageReservation
	if err := db.Order("token").Find(&reservations).Error; err != nil {
		t.Fatal(err)
	}
	if len(reservations) != 2 || reservations[0].Token != "chunk:legacy-go" || reservations[0].Size != 4 || reservations[1].Token != "presign:legacy-presign" || reservations[1].Size != 6 {
		t.Fatalf("incorrect restored reservations: %+v", reservations)
	}
	var owners int64
	if err := db.Model(&model.UploadSession{}).Count(&owners).Error; err != nil || owners != 0 {
		t.Fatal("migration minted capabilities for unowned uploads")
	}
	var oldChunk model.UploadChunk
	if err := db.First(&oldChunk, "upload_id = ?", "legacy-go").Error; err != nil || oldChunk.StorageID != "old-backend" || oldChunk.ExpiresAt.After(time.Now()) {
		t.Fatal("legacy cleanup location or original expiry changed")
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	var count int64
	if err := db.Model(&model.StorageReservation{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatal("restart duplicated quota")
	}
	backups, err := filepath.Glob(path + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatalf("restart changed backup set: %v %v", backups, err)
	}
	var published model.FileCode
	if err := db.First(&published, "code = ?", "OLD-CODE").Error; err != nil || published.StorageID != "old-backend" || published.Size != 6 {
		t.Fatal("migration changed published share")
	}
}

func TestUploadMigrationRollsBackOnQuotaRestoreFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "failure.sqlite")
	old := oldGoUploadFixture(t, path)
	if err := old.Exec(`CREATE TRIGGER block_restore BEFORE INSERT ON storage_reservations BEGIN SELECT RAISE(ABORT, 'injected quota restore failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, old)
	if _, err := InitDB(path); err == nil {
		t.Fatal("partial migration succeeded")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasTable(&model.UploadSession{}) {
		t.Fatal("extension survived rolled-back migration")
	}
	if applied, err := migrationApplied(db, uploadSchemaVersion); err != nil || applied {
		t.Fatal("failed migration was marked applied")
	}
	var chunk model.UploadChunk
	if err := db.First(&chunk, "upload_id = ?", "legacy-go").Error; err != nil || chunk.FileSize != 4 {
		t.Fatal("original session was damaged")
	}
	backups, err := filepath.Glob(path + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatal("failed migration lost its pre-upgrade backup")
	}
}
