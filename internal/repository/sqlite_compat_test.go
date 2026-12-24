//go:build sqlite_native && sqlite_compat

package repository_test

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/repository"

	legacySQLite "github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Import both implementations only in this explicitly selected test. A native
// release must not link modernc through a test helper or UDF registration.
func TestSQLiteDriverSwitchAndRollback(t *testing.T) {
	for _, python := range []bool{false, true} {
		name := "existing-go"
		if python {
			name = "python-migration"
		}
		t.Run(name, func(t *testing.T) {
			dsn := filepath.Join(t.TempDir(), "switch.db")
			closeDB := func(db *gorm.DB) {
				t.Helper()
				pool, err := db.DB()
				if err != nil {
					t.Fatal(err)
				}
				if err := pool.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if !python {
				initial, err := repository.InitDB(dsn)
				if err != nil {
					t.Fatal(err)
				}
				closeDB(initial)
			}
			legacy, err := gorm.Open(legacySQLite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			created := time.Date(2026, 10, 8, 4, 0, 0, 0, time.UTC)
			oldText := "ÄBC"
			if python {
				if err := legacy.Exec(legacySchema).Error; err != nil {
					t.Fatal(err)
				}
				if err := legacy.Exec(`INSERT INTO filecodes(code,text,created_at) VALUES ('SWITCH','ÄBC','2026-10-08 12:00:00')`).Error; err != nil {
					t.Fatal(err)
				}
			} else {
				if err := legacy.Create(&model.FileCode{Code: "SWITCH", Text: &oldText, CreatedAt: created, ExpiredCount: -1}).Error; err != nil {
					t.Fatal(err)
				}
			}
			closeDB(legacy)
			native, err := repository.InitDB(dsn)
			if err != nil {
				t.Fatal(err)
			}
			var first model.FileCode
			if err := native.First(&first, "code = ?", "SWITCH").Error; err != nil {
				t.Fatal(err)
			}
			if !first.CreatedAt.Equal(created) || first.Text == nil || *first.Text != oldText || first.ExpiredAt != nil {
				t.Fatalf("native read changed old data: %+v", first)
			}
			expires := time.Date(2031, 2, 3, 12, 34, 56, 123000000, time.FixedZone("CST", 8*3600))
			newText := "written-native"
			if err := native.Create(&model.FileCode{Code: "NATIVE", Text: &newText, CreatedAt: created, ExpiredAt: &expires, ExpiredCount: -1}).Error; err != nil {
				t.Fatal(err)
			}
			if python {
				var migration repository.SchemaMigration
				if err := native.Where("backup_path <> ''").First(&migration).Error; err != nil {
					t.Fatal(err)
				}
				backup, err := gorm.Open(legacySQLite.Open(migration.BackupPath), &gorm.Config{})
				if err != nil || !backup.Migrator().HasTable("filecodes") {
					t.Fatalf("legacy driver cannot read migration backup: %v", err)
				}
				closeDB(backup)
			}
			closeDB(native)
			legacy, err = gorm.Open(legacySQLite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			var written model.FileCode
			if err := legacy.First(&written, "code = ?", "NATIVE").Error; err != nil {
				t.Fatal(err)
			}
			if !written.CreatedAt.Equal(created) || written.ExpiredAt == nil || !written.ExpiredAt.Equal(expires) {
				t.Fatalf("old driver cannot read native timestamps: %+v", written)
			}
			rollbackText := "written-after-rollback"
			written.Text = &rollbackText
			if err := legacy.Save(&written).Error; err != nil {
				t.Fatal(err)
			}
			closeDB(legacy)
			native, err = repository.InitDB(dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer closeDB(native)
			var reread model.FileCode
			if err := native.First(&reread, "code = ?", "NATIVE").Error; err != nil || reread.Text == nil || *reread.Text != rollbackText {
				t.Fatalf("second native startup: %+v, %v", reread, err)
			}
		})
	}
}
