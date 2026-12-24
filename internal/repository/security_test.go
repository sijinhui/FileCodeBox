package repository

import (
	"path/filepath"
	"testing"

	"filecodebox/internal/config"
	"filecodebox/pkg/token"
)

func TestSigningSecretUpgradeAndRestart(t *testing.T) {
	for _, old := range []string{"", "filecodebox_default_secret_key_change_me", "change_this_to_a_random_secret_string"} {
		t.Run(old, func(t *testing.T) {
			db, err := InitDB(filepath.Join(t.TempDir(), "security.db"))
			if err != nil {
				t.Fatal(err)
			}
			sqlDB, _ := db.DB()
			defer sqlDB.Close()
			cfg := config.DefaultDynamicConfig()
			cfg.JWTSecret = old
			if err := SaveDynamicConfig(db, cfg); err != nil {
				t.Fatal(err)
			}
			if err := EnsureJWTSecret(db, cfg, "change_this_to_a_random_secret_string"); err != nil {
				t.Fatal(err)
			}
			if token.IsPlaceholderSecret(cfg.JWTSecret) || len(cfg.JWTSecret) < 32 {
				t.Fatal("unsafe signing secret")
			}
			loaded, err := LoadDynamicConfig(db)
			if err != nil {
				t.Fatal(err)
			}
			if loaded.JWTSecret != cfg.JWTSecret {
				t.Fatal("signing secret was not persisted")
			}
			if err := EnsureJWTSecret(db, loaded, ""); err != nil {
				t.Fatal(err)
			}
			if loaded.JWTSecret != cfg.JWTSecret {
				t.Fatal("safe secret changed at restart")
			}
		})
	}
}

func TestSigningSecretWriteFailure(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "security.db"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	cfg, err := LoadDynamicConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TRIGGER reject_settings BEFORE UPDATE ON key_values BEGIN SELECT RAISE(ABORT, 'readonly settings'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := EnsureJWTSecret(db, cfg, ""); err == nil {
		t.Fatal("startup must fail if a new secret cannot be persisted")
	}
	if cfg.JWTSecret != "" {
		t.Fatal("unpersisted secret was published")
	}
}
