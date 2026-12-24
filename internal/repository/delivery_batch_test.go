package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func TestDeliveryBatchMigrationBackupEmptyReceiptsAndRollback(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "rollback"}[reject], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "batch.sqlite")
			db, err := InitDB(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&model.DeliveryCode{Secret: "original", Remark: "old", MaxCount: 2, Enabled: true, AuthVersion: 1, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Migrator().DropTable(&model.DeliveryBatch{}); err != nil {
				t.Fatal(err)
			}
			if err := db.Where("name = ?", deliveryBatchSchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
				t.Fatal(err)
			}
			if reject {
				if err := db.Exec(`CREATE TRIGGER reject_batches BEFORE INSERT ON schema_migrations WHEN NEW.name = 'delivery-batches-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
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
				if db.Migrator().HasTable(&model.DeliveryBatch{}) {
					t.Fatal("partial receipt schema survived")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var count int64
				if err := db.Model(&model.DeliveryBatch{}).Count(&count).Error; err != nil || count != 0 {
					t.Fatal("fabricated old batch receipts")
				}
				closeTestDB(t, db)
				db, err = InitDB(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			var code model.DeliveryCode
			if err := db.First(&code).Error; err != nil || code.Secret != "original" || code.MaxCount != 2 {
				t.Fatal("migration changed old authority")
			}
			closeTestDB(t, db)
			backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
			if len(backups) != 1 {
				t.Fatal("missing or repeated backup")
			}
		})
	}
}
