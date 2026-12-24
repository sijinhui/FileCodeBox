package repository

import (
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
)

func oldChunkConcurrencyFixture(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().UTC().Add(time.Hour)
	for index, size := range []int64{10, 7, 3} {
		id := []string{"active", "ready", "legacy"}[index]
		chunk := model.UploadChunk{UploadID: id, ChunkIndex: -1, FileName: id + ".txt", ChunkSize: 4,
			FileSize: size, TotalChunks: int((size + 3) / 4), SavePath: "files/" + id + ".txt", ExpiresAt: &future, Completed: index == 1}
		if err := db.Create(&chunk).Error; err != nil {
			t.Fatal(err)
		}
		if index != 2 {
			state := "uploading"
			if index == 1 {
				state = "ready"
			}
			session := model.UploadSession{UploadID: id, Kind: "chunk", State: state, CredentialHash: id,
				IdleExpiresAt: future, AbsoluteExpiresAt: future, RetainUntil: future, CleanupPending: index == 1}
			if err := db.Create(&session).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Migrator().DropColumn(&model.UploadSession{}, "max_parallelism"); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropColumn(&model.UploadChunk{}, "temp_reserved_bytes"); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("name = ?", chunkConcurrencySchemaVersion).Delete(&SchemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func TestChunkConcurrencyMigrationRestoresBudgetWithoutMintingCapabilities(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	closeTestDB(t, oldChunkConcurrencyFixture(t, path))
	db, err := InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	var migration SchemaMigration
	if err := db.First(&migration, "name = ?", chunkConcurrencySchemaVersion).Error; err != nil {
		t.Fatal(err)
	}
	backup, err := gorm.Open(sqlite.Open(migration.BackupPath), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if backup.Migrator().HasColumn(&model.UploadSession{}, "max_parallelism") || backup.Migrator().HasColumn(&model.UploadChunk{}, "temp_reserved_bytes") {
		t.Fatal("backup contains new columns")
	}
	closeTestDB(t, backup)
	for id, want := range map[string]int64{"active": 20, "ready": 7, "legacy": 6} {
		var chunk model.UploadChunk
		if err := db.First(&chunk, "upload_id = ?", id).Error; err != nil || chunk.TempReservedBytes != want || chunk.SavePath != "files/"+id+".txt" {
			t.Fatalf("budget/cleanup metadata %s: %+v %v", id, chunk, err)
		}
	}
	var states []model.UploadSession
	if err := db.Find(&states).Error; err != nil || len(states) != 2 {
		t.Fatal("migration minted a legacy capability")
	}
	for _, state := range states {
		if state.MaxParallelism != 1 {
			t.Fatal("old plan is not serial")
		}
	}
	if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", "active").Update("max_parallelism", 2).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.UploadChunk{}).Where("upload_id = ?", "active").Update("temp_reserved_bytes", 10).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, db)
	db, err = InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	var state model.UploadSession
	var chunk model.UploadChunk
	if err := db.First(&state, "upload_id = ?", "active").Error; err != nil || state.MaxParallelism != 2 {
		t.Fatal("restart changed a negotiated plan")
	}
	if err := db.First(&chunk, "upload_id = ?", "active").Error; err != nil || chunk.TempReservedBytes != 10 {
		t.Fatal("restart repeated budget migration")
	}
	backups, err := filepath.Glob(path + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatal("restart repeated backup")
	}
}

func TestChunkConcurrencyMigrationFailureRollsBackBothColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fail.sqlite")
	old := oldChunkConcurrencyFixture(t, path)
	if err := old.Exec(`CREATE TRIGGER reject_chunk_concurrency BEFORE INSERT ON schema_migrations WHEN NEW.name = 'chunk-concurrency-v1' BEGIN SELECT RAISE(ABORT,'injected migration failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, old)
	if _, err := InitDB(path); err == nil {
		t.Fatal("partial migration succeeded")
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestDB(t, db)
	if db.Migrator().HasColumn(&model.UploadSession{}, "max_parallelism") || db.Migrator().HasColumn(&model.UploadChunk{}, "temp_reserved_bytes") {
		t.Fatal("columns survived rollback")
	}
	var rows int64
	if err := db.Table("upload_chunks").Count(&rows).Error; err != nil || rows != 3 {
		t.Fatal("rollback changed original sessions")
	}
	if applied, err := migrationApplied(db, chunkConcurrencySchemaVersion); err != nil || applied {
		t.Fatal("failed migration marked applied")
	}
	backups, err := filepath.Glob(path + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatal("failed migration lost backup")
	}
}
