package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func oldUploadV2Fixture(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db := oldGoUploadFixture(t, path)
	if err := db.AutoMigrate(&model.UploadSession{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropIndex(&model.FileCode{}, "idx_file_codes_revoked_at"); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropColumn(&model.FileCode{}, "revoked_at"); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&SchemaMigration{Name: uploadSchemaVersion, Origin: "go", AppliedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDownloadClaimMigrationBacksUpUploadV2AndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upload-v2.sqlite")
	closeTestDB(t, oldUploadV2Fixture(t, path))
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var migration SchemaMigration
	if err := db.First(&migration, "name = ?", claimSchemaVersion).Error; err != nil {
		t.Fatal(err)
	}
	backup, err := gorm.Open(sqlite.Open(migration.BackupPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Migrator().HasTable(&model.DownloadClaim{}) || backup.Migrator().HasColumn(&model.FileCode{}, "revoked_at") {
		t.Fatal("claim backup made after migration")
	}
	closeTestDB(t, backup)
	if !db.Migrator().HasTable(&model.DownloadClaim{}) || !db.Migrator().HasColumn(&model.FileCode{}, "revoked_at") {
		t.Fatal("claim schema missing")
	}
	var file model.FileCode
	if err := db.First(&file, "code = ?", "OLD-CODE").Error; err != nil || file.RevokedAt != nil || file.StorageID != "old-backend" {
		t.Fatalf("share changed during upgrade: %+v %v", file, err)
	}
	var claims int64
	if err := db.Model(&model.DownloadClaim{}).Count(&claims).Error; err != nil || claims != 0 {
		t.Fatal("migration minted claims")
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	backups, err := filepath.Glob(path + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatalf("restart repeated migration: %v %v", backups, err)
	}
}

func TestDownloadClaimMigrationRollsBackColumnAndTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fail-claim.sqlite")
	old := oldUploadV2Fixture(t, path)
	if err := old.Exec(`CREATE TRIGGER reject_claim_migration BEFORE INSERT ON schema_migrations WHEN NEW.name = 'download-claims-v1' BEGIN SELECT RAISE(ABORT,'injected claim migration failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, old)
	if _, err := InitDB(path); err == nil {
		t.Fatal("partial claim migration accepted")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasTable(&model.DownloadClaim{}) || db.Migrator().HasColumn(&model.FileCode{}, "revoked_at") {
		t.Fatal("claim schema survived rollback")
	}
	if applied, err := migrationApplied(db, claimSchemaVersion); err != nil || applied {
		t.Fatal("failed migration marked applied")
	}
	var original int64
	if err := db.Table("file_codes").Where("code = ? AND storage_id = ?", "OLD-CODE", "old-backend").Count(&original).Error; err != nil || original != 1 {
		t.Fatal("original share lost")
	}
	backups, err := filepath.Glob(path + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatal("rollback lost original backup")
	}
}
