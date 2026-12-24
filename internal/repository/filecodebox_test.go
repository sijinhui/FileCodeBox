package repository

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/pkg/hash"
)

// 2.10.1 stores snake_case settings (migration 007) and adds three indexes
// (008) to the previous table layout. Keep a fixture from the Python writer
// to catch changes to timestamp and password encoding across implementations.
func TestMigrateFileCodeBox2101(t *testing.T) {
	name := filepath.Join(t.TempDir(), "filecodebox.db")
	old := legacyFixture(t, name)
	for _, statement := range []string{
		"CREATE INDEX idx_filecodes_expired_at ON filecodes (expired_at)",
		"CREATE INDEX idx_filecodes_created_at ON filecodes (created_at)",
		"CREATE INDEX idx_uploadchunk_upload_chunk ON uploadchunk (upload_id, chunk_index)",
		"UPDATE filecodes SET created_at='2026-12-24 08:30:23.862034+08:00' WHERE id=42",
	} {
		if err := old.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	settings, err := json.Marshal(map[string]any{
		"themes_select": "themes/glass", "mcp_require_token": 1,
		"themes_choices": []any{}, "upload_size": 10485760, "admin_token": "scrypt$16384$8$1$5a85592d6fc9c11eb91c793cb9d509bc$3472952e69862d52971ce6808139e1e09be024aea395ad822dfcd751595b5bb2bafabebba0ba6c6926929f89021f273d0fa4462ccba363b54eed5c82f81fd07d",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Exec("UPDATE keyvalue SET value=? WHERE key='settings'", string(settings)).Error; err != nil {
		t.Fatal(err)
	}
	closeTestDB(t, old)
	for range 2 {
		db, err := InitDB(name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadDynamicConfig(db)
		if err != nil {
			t.Fatal(err)
		}
		if err := EnsureJWTSecret(db, cfg, ""); err != nil {
			t.Fatal(err)
		}
		if !hash.VerifyPassword("migration-fixture", cfg.AdminToken) || cfg.ThemesSelect != "themes/glass" || cfg.MCPRequireToken != 1 {
			t.Fatal("lost credentials, theme, or MCP policy")
		}
		var file model.FileCode
		if err := db.First(&file, 42).Error; err != nil {
			t.Fatal(err)
		}
		if !file.CreatedAt.Equal(time.Date(2026, 12, 24, 0, 30, 23, 862034000, time.UTC)) {
			t.Fatalf("timestamp changed: %s", file.CreatedAt)
		}
		closeTestDB(t, db)
	}
	backups, err := filepath.Glob(name + ".before-go-*.sqlite")
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups: %v (%v)", backups, err)
	}
}
