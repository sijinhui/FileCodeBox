package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func oldDeliveryFixture(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	// This fixture models a schema predating the pickup registry. Its triggers
	// must not participate in GORM's temporary table rebuilds below.
	if err := dropPickupRegistry(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.FileCode{Code: "12345", Prefix: "old", Size: 4, FilePath: "original", ExpiredCount: -1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.StorageReservation{Token: "chunk:old", Size: 4, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		target interface{}
		fields []string
	}{
		{&model.FileCode{}, []string{"delivery_id"}},
		{&model.UploadSession{}, []string{"delivery_id", "delivery_version"}},
		{&model.StorageReservation{}, []string{"delivery_id", "delivery_version", "delivery_deadline", "delivery_active"}},
	} {
		for _, field := range entry.fields {
			if err := db.Migrator().DropColumn(entry.target, field); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Migrator().DropTable(&model.DeliveryCode{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", deliverySchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func TestDeliveryMigrationBacksUpAndPreservesUnassociatedData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	closeTestDB(t, oldDeliveryFixture(t, path))
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var migration SchemaMigration
	if err := db.First(&migration, "name = ?", deliverySchemaVersion).Error; err != nil {
		t.Fatal(err)
	}
	backup, err := gorm.Open(sqlite.Open(migration.BackupPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Migrator().HasTable(&model.DeliveryCode{}) || backup.Migrator().HasColumn(&model.FileCode{}, "delivery_id") {
		t.Fatal("backup contains new schema")
	}
	closeTestDB(t, backup)
	var file model.FileCode
	if err := db.First(&file, "code = ?", "12345").Error; err != nil || file.DeliveryID != nil || file.FilePath != "original" {
		t.Fatalf("old file changed: %+v %v", file, err)
	}
	var codes int64
	db.Model(&model.DeliveryCode{}).Count(&codes)
	if codes != 0 {
		t.Fatal("migration minted a permit for old files")
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatal("migration repeated on restart")
	}
}

func TestDeliveryMigrationFailureRollsBackSchemaAndRetainsBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fail.sqlite")
	db := oldDeliveryFixture(t, path)
	if err := db.Exec(`CREATE TRIGGER reject_delivery BEFORE INSERT ON schema_migrations WHEN NEW.name = 'delivery-codes-v1' BEGIN SELECT RAISE(ABORT,'injected migration failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, db)
	if _, err := InitDB(path); err == nil {
		t.Fatal("migration ignored failure")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasTable(&model.DeliveryCode{}) || db.Migrator().HasColumn(&model.FileCode{}, "delivery_id") {
		t.Fatal("partial schema survived rollback")
	}
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatal("migration lost backup")
	}
}
