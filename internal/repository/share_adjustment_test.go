package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func oldShareAdjustmentFixture(t *testing.T, path string, reject bool) {
	t.Helper()
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	original := time.Now().UTC().Add(48 * time.Hour)
	shorter := original.Add(-time.Hour)
	file := model.FileCode{Code: "12345", ExpiredAt: &shorter, ExpiredCount: 3, UsedCount: 1}
	if err := db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ShareManagement{TokenHash: "old", FileID: file.ID, Code: file.Code, State: "ready", ExpiredAt: &original, ExpiredCount: 8}).Error; err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"admin_deadline", "admin_total_limit", "adjustment_blocked"} {
		if err := db.Migrator().DropColumn(&model.ShareManagement{}, column); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("name = ?", shareAdjustmentSchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if reject {
		if err := db.Exec(`CREATE TRIGGER reject_adjustment BEFORE INSERT ON schema_migrations WHEN NEW.name = 'share-adjustment-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func TestShareAdjustmentMigrationPreservesExistingAdminLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "adjust.sqlite")
	oldShareAdjustmentFixture(t, path, false)
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var grant model.ShareManagement
	if err := db.First(&grant, "token_hash = ?", "old").Error; err != nil || grant.AdminDeadline == nil || grant.AdminTotalLimit == nil || *grant.AdminTotalLimit != 4 || grant.AdjustmentBlocked {
		t.Fatalf("lost existing restrictions: %+v %v", grant, err)
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, db)
	backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
	if len(backups) != 1 {
		t.Fatal("migration not idempotent")
	}
}

func TestShareAdjustmentMigrationFailureRestoresOriginalAuthority(t *testing.T) {
	path := filepath.Join(t.TempDir(), "adjust-fail.sqlite")
	oldShareAdjustmentFixture(t, path, true)
	if _, err := InitDB(path); err == nil {
		t.Fatal("ignored migration failure")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasColumn(&model.ShareManagement{}, "admin_total_limit") {
		t.Fatal("partial schema survived")
	}
	var count int64
	if err := db.Model(&model.ShareManagement{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal("rollback lost management authority")
	}
}
