package repository

import (
	"path/filepath"
	"strings"
	"testing"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func publicationFixture(t *testing.T, path string, reject bool) {
	t.Helper()
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if err := dropPickupRegistry(db); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		target interface{}
		fields []string
	}{
		{&model.FileCode{}, []string{"public_note", "hash_source"}},
		{&model.UploadSession{}, []string{"public_note"}},
		{&model.Collection{}, []string{"public_note"}},
	} {
		for _, field := range item.fields {
			if err := db.Migrator().DropColumn(item.target, field); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := InstallPickupRegistry(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", publicationMetadataSchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO file_codes(code,prefix,size,file_hash,expired_count) VALUES ('12345','old',4,?,-1)`, strings.Repeat("a", 64)).Error; err != nil {
		t.Fatal(err)
	}
	if reject {
		if err := db.Exec(`CREATE TRIGGER reject_publication BEFORE INSERT ON schema_migrations WHEN NEW.name = 'publication-metadata-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestPublicationMigrationBackupDefaultsAndIdempotence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publication.sqlite")
	publicationFixture(t, path, false)
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var file model.FileCode
	if err := db.First(&file, "code = ?", "12345").Error; err != nil || file.FileHash != strings.Repeat("a", 64) || file.HashSource != "" || file.PublicNote != "" {
		t.Fatalf("old metadata changed: %+v %v", file, err)
	}
	var marker SchemaMigration
	if err := db.First(&marker, "name = ?", publicationMetadataSchemaVersion).Error; err != nil {
		t.Fatal(err)
	}
	backup, err := gorm.Open(sqlite.Open(marker.BackupPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Migrator().HasColumn(&model.FileCode{}, "hash_source") || backup.Migrator().HasColumn(&model.Collection{}, "public_note") {
		t.Fatal("backup is not original schema")
	}
	closeTestDB(t, backup)
	var count int64
	if err := db.Model(&model.ShareManagement{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("migration granted management permission")
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, db)
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatalf("expected single backup, got %d", len(backups))
	}
}

func TestPublicationMigrationFailureRestoresSchemaAndRegistry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "publication-fail.sqlite")
	publicationFixture(t, path, true)
	if _, err := InitDB(path); err == nil {
		t.Fatal("injected migration failure ignored")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasColumn(&model.FileCode{}, "hash_source") || db.Migrator().HasColumn(&model.UploadSession{}, "public_note") || db.Migrator().HasColumn(&model.Collection{}, "public_note") {
		t.Fatal("partial upgrade survived rollback")
	}
	var oldHash string
	if err := db.Raw("SELECT file_hash FROM file_codes WHERE code = '12345'").Scan(&oldHash).Error; err != nil || oldHash != strings.Repeat("a", 64) {
		t.Fatal("rollback changed old hash")
	}
	if err := db.Create(&model.PickupReservation{Code: "12345", UploadID: "foreign", PublicationID: "foreign"}).Error; err == nil {
		t.Fatal("rollback lost namespace registry")
	}
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatal("rollback lost backup")
	}
}
