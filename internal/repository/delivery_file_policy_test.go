package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func TestDeliveryFilePolicyMigrationDefaultsBackupAndRollback(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "rollback"}[reject], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file-policy.sqlite")
			db, err := InitDB(path)
			if err != nil {
				t.Fatal(err)
			}
			code := model.DeliveryCode{Secret: "original", MaxCount: 3, Enabled: true, AuthVersion: 1, ExpiresAt: time.Now().Add(time.Hour)}
			if err := db.Create(&code).Error; err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			state := model.UploadSession{UploadID: "old-upload", Kind: "presign", CredentialHash: "existing-capability", InitHash: "existing-init", State: "uploading", DeliveryID: &code.ID, DeliveryVersion: 1, IdleExpiresAt: now.Add(time.Hour), AbsoluteExpiresAt: now.Add(time.Hour), RetainUntil: now.Add(24 * time.Hour)}
			if err := db.Create(&state).Error; err != nil {
				t.Fatal(err)
			}
			for _, column := range []string{"max_file_size", "allowed_file_types"} {
				if err := db.Migrator().DropColumn(&model.DeliveryCode{}, column); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Migrator().DropColumn(&model.UploadSession{}, "file_policy_snapshot"); err != nil {
				t.Fatal(err)
			}
			if err := db.Where("name = ?", deliveryFilePolicySchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
				t.Fatal(err)
			}
			if reject {
				if err := db.Exec(`CREATE TRIGGER reject_file_policy BEFORE INSERT ON schema_migrations WHEN NEW.name = 'delivery-file-policy-v1' BEGIN SELECT RAISE(ABORT,'injected failure'); END`).Error; err != nil {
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
				if db.Migrator().HasColumn(&model.DeliveryCode{}, "max_file_size") || db.Migrator().HasColumn(&model.UploadSession{}, "file_policy_snapshot") {
					t.Fatal("failed migration retained partial columns")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var got model.DeliveryCode
				var upload model.UploadSession
				if err := db.First(&got, code.ID).Error; err != nil || got.MaxFileSize != 0 || len(got.AllowedFileTypes) != 0 {
					t.Fatalf("old code did not inherit defaults: %+v %v", got, err)
				}
				if err := db.First(&upload, state.ID).Error; err != nil || upload.FilePolicySnapshot != "" || upload.State != "uploading" {
					t.Fatal("fabricated initialization evidence or changed state")
				}
				closeTestDB(t, db)
				db, err = InitDB(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			var secret string
			if err := db.Table("delivery_codes").Select("secret").Where("id = ?", code.ID).Scan(&secret).Error; err != nil || secret != "original" {
				t.Fatal("changed original authority")
			}
			closeTestDB(t, db)
			backups, _ := filepath.Glob(path + ".before-go-*.sqlite")
			if len(backups) != 1 {
				t.Fatal("missing or repeated migration backup")
			}
		})
	}
}
