package sqlitedb_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"filecodebox/internal/sqlitedb"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openDB(t *testing.T, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlitedb.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	return db
}

func TestEveryConnectionPreservesSQLiteContract(t *testing.T) {
	db := openDB(t, filepath.Join(t.TempDir(), "connections.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(1)")
	pool, _ := db.DB()
	pool.SetMaxIdleConns(0)
	ctx := context.Background()
	for attempt := 0; attempt < 3; attempt++ {
		conn, err := pool.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var timeout, foreignKeys int
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatal(err)
		}
		if timeout != 5000 || foreignKeys != 1 {
			t.Fatalf("connection %d: busy_timeout=%d foreign_keys=%d", attempt, timeout, foreignKeys)
		}
		var lower, null, number, blob string
		const input = "ÄBC Ελληνικά 中文 ИСТОРИЯ"
		if err := conn.QueryRowContext(ctx, "SELECT fcb_lower(?), fcb_lower(NULL), fcb_lower(123), fcb_lower(x'4142')", input).
			Scan(&lower, &null, &number, &blob); err != nil {
			t.Fatal(err)
		}
		if lower != strings.ToLower(input) || null != "" || number != "" || blob != "" {
			t.Fatalf("connection %d: unexpected UDF values %q %q %q %q", attempt, lower, null, number, blob)
		}
		if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS search_values (value TEXT)"); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS lower_values ON search_values(fcb_lower(value))"); err != nil {
			t.Fatalf("fcb_lower must be deterministic: %v", err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var version string
	if err := db.Raw("SELECT sqlite_version()").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	var options []string
	if err := db.Raw("PRAGMA compile_options").Scan(&options).Error; err != nil {
		t.Fatal(err)
	}
	t.Logf("implementation=%s sqlite=%s compile_options=%s", sqlitedb.Implementation, version, strings.Join(options, ","))
}

func TestSQLiteTransactionsAndURI(t *testing.T) {
	dsn := "file:" + filepath.ToSlash(filepath.Join(t.TempDir(), "uri database.db")) + "?mode=rwc&_time_format=sqlite&_txlock=immediate"
	db := openDB(t, dsn)
	if err := db.Exec("CREATE TABLE unique_values (value TEXT UNIQUE)").Error; err != nil {
		t.Fatal(err)
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("INSERT INTO unique_values VALUES ('repeat')").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO unique_values VALUES ('repeat')").Error
	})
	if err == nil {
		t.Fatal("unique constraint did not abort transaction")
	}
	var count int64
	if err := db.Table("unique_values").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("transaction did not roll back: count=%d err=%v", count, err)
	}
}

type hookRecord struct {
	ID     uint
	Name   string
	Events []string `gorm:"-"`
}

func (r *hookRecord) BeforeSave(*gorm.DB) error {
	r.Events = append(r.Events, "BeforeSave")
	return nil
}
func (r *hookRecord) BeforeCreate(*gorm.DB) error {
	r.Events = append(r.Events, "BeforeCreate")
	return nil
}
func (r *hookRecord) BeforeUpdate(*gorm.DB) error {
	r.Events = append(r.Events, "BeforeUpdate")
	return nil
}
func (r *hookRecord) BeforeDelete(*gorm.DB) error {
	r.Events = append(r.Events, "BeforeDelete")
	return nil
}
func (r *hookRecord) AfterSave(*gorm.DB) error { r.Events = append(r.Events, "AfterSave"); return nil }
func (r *hookRecord) AfterCreate(*gorm.DB) error {
	r.Events = append(r.Events, "AfterCreate")
	return nil
}
func (r *hookRecord) AfterUpdate(*gorm.DB) error {
	r.Events = append(r.Events, "AfterUpdate")
	return nil
}
func (r *hookRecord) AfterDelete(*gorm.DB) error {
	r.Events = append(r.Events, "AfterDelete")
	return nil
}
func (r *hookRecord) AfterFind(*gorm.DB) error { r.Events = append(r.Events, "AfterFind"); return nil }

func TestGORMHookLifecycle(t *testing.T) {
	db := openDB(t, ":memory:")
	if err := db.AutoMigrate(&hookRecord{}); err != nil {
		t.Fatal(err)
	}
	row := hookRecord{Name: "before"}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(row.Events, ","); got != "BeforeSave,BeforeCreate,AfterCreate,AfterSave" {
		t.Fatalf("create hooks: %s", got)
	}
	row.Name, row.Events = "after", nil
	if err := db.Save(&row).Error; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(row.Events, ","); got != "BeforeSave,BeforeUpdate,AfterUpdate,AfterSave" {
		t.Fatalf("update hooks: %s", got)
	}
	var loaded hookRecord
	if err := db.First(&loaded, row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(loaded.Events, ","); got != "AfterFind" || loaded.Name != "after" {
		t.Fatalf("find hooks: %s, name=%s", got, loaded.Name)
	}
	row.Events = nil
	if err := db.Delete(&row).Error; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(row.Events, ","); got != "BeforeDelete,AfterDelete" {
		t.Fatalf("delete hooks: %s", got)
	}
}
