package repository

import (
	"path/filepath"
	"testing"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func TestShareEventsMigrationEmptyHistoryAndRollback(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "rollback"}[reject], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.sqlite")
			db, err := InitDB(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&model.FileCode{Code: "OLD", UsedCount: 8}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Migrator().DropTable(&model.ShareEvent{}); err != nil {
				t.Fatal(err)
			}
			if err := db.Where("name = ?", shareEventsSchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
				t.Fatal(err)
			}
			if reject {
				if err := db.Exec(`CREATE TRIGGER reject_events BEFORE INSERT ON schema_migrations WHEN NEW.name = 'share-events-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
					t.Fatal(err)
				}
			}
			closeTestDB(t, db)
			db, err = InitDB(path)
			if reject {
				if err == nil {
					closeTestDB(t, db)
					t.Fatal("ignored migration failure")
				}
				db, err = gorm.Open(sqlite.Open(path), &gorm.Config{})
				if err != nil {
					t.Fatal(err)
				}
				if db.Migrator().HasTable(&model.ShareEvent{}) {
					t.Fatal("partial table survived rollback")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var count int64
				if err := db.Model(&model.ShareEvent{}).Count(&count).Error; err != nil || count != 0 {
					t.Fatal("fabricated old history")
				}
				closeTestDB(t, db)
				db, err = InitDB(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			var file model.FileCode
			if err := db.First(&file, "code = ?", "OLD").Error; err != nil || file.UsedCount != 8 {
				t.Fatal("migration changed usage")
			}
			closeTestDB(t, db)
			backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
			if len(backups) != 1 {
				t.Fatal("backup missing or not idempotent")
			}
		})
	}
}
