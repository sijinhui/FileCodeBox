package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func p1SchemaFixture(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := dropPickupRegistry(db); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		target interface{}
		fields []string
	}{
		{&model.FileCode{}, []string{"collection_id"}},
		{&model.UploadSession{}, []string{"collection_id", "management_hash"}},
	} {
		for _, field := range entry.fields {
			if err := db.Migrator().DropColumn(entry.target, field); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Migrator().DropTable(&model.CollectionMember{}, &model.Collection{}, &model.PickupReservation{}, &model.ShareManagement{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name IN ?", []string{managementSchemaVersion, pickupSchemaVersion, collectionSchemaVersion}).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	// Insert via SQL because the current Go model includes fields absent in P1.
	if err := db.Exec(`INSERT INTO file_codes(code,prefix,size,file_path,expired_count,created_at) VALUES ('12345','old',4,'original',-1,?)`, time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSecondaryMigrationBacksUpP1AndPreservesFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p1.sqlite")
	closeTestDB(t, p1SchemaFixture(t, path))
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var file model.FileCode
	if err := db.First(&file, "code = ?", "12345").Error; err != nil || file.CollectionID != "" || file.FilePath != "original" || file.Size != 4 {
		t.Fatalf("old file changed: %+v %v", file, err)
	}
	for _, name := range []string{managementSchemaVersion, pickupSchemaVersion, collectionSchemaVersion} {
		var migration SchemaMigration
		if err := db.First(&migration, "name = ?", name).Error; err != nil {
			t.Fatal(err)
		}
		backup, err := gorm.Open(sqlite.Open(migration.BackupPath), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if backup.Migrator().HasTable(&model.Collection{}) || backup.Migrator().HasTable(&model.PickupReservation{}) || backup.Migrator().HasColumn(&model.UploadSession{}, "management_hash") {
			t.Fatal("backup is not the pre-upgrade P1 database")
		}
		closeTestDB(t, backup)
	}
	var permissions int64
	if err := db.Model(&model.ShareManagement{}).Count(&permissions).Error; err != nil || permissions != 0 {
		t.Fatalf("old files gained management rights: %d %v", permissions, err)
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatalf("repeated startup created %d backups", len(backups))
	}
	if err := db.Create(&model.PickupReservation{Code: "12345", UploadID: "foreign", PublicationID: "foreign"}).Error; err == nil {
		t.Fatal("registry trigger missing after restart")
	}
}

func TestSecondaryMigrationFailureRestoresP1Schema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p1-fail.sqlite")
	db := p1SchemaFixture(t, path)
	if err := db.Exec(`CREATE TRIGGER reject_collection BEFORE INSERT ON schema_migrations WHEN NEW.name = 'collections-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, db)
	if _, err := InitDB(path); err == nil {
		t.Fatal("migration ignored injected failure")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasTable(&model.Collection{}) || db.Migrator().HasTable(&model.ShareManagement{}) || db.Migrator().HasColumn(&model.FileCode{}, "collection_id") {
		t.Fatal("partial schema survived rollback")
	}
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatal("migration lost backup")
	}
}

func TestMigrationFailureRestoresExistingPickupTriggers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trigger-fail.sqlite")
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.PickupReservation{Code: "45678", UploadID: "owner", PublicationID: "owner"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", collectionSchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TRIGGER reject_collection BEFORE INSERT ON schema_migrations WHEN NEW.name = 'collections-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, db)
	if _, err := InitDB(path); err == nil {
		t.Fatal("migration ignored failure")
	}
	db, err = gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if err := db.Create(&model.FileCode{Code: "45678", UploadID: "foreign"}).Error; err == nil {
		t.Fatal("failed migration lost existing namespace protection")
	}
}
