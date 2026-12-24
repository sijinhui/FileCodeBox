package task

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"
)

type unavailableDelete struct {
	storage.Driver
	fail bool
}

func (d *unavailableDelete) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	if d.fail {
		return errors.New("injected storage outage")
	}
	return d.Driver.DeleteFile(ctx, file)
}

func TestFormUploadFailedCommitAndDeleteRemainsRecoverable(t *testing.T) {
	root := t.TempDir()
	db, err := repository.InitDB(filepath.Join(root, "database.db"))
	if err != nil {
		t.Fatal(err)
	}
	connection, _ := db.DB()
	defer connection.Close()
	base, err := local.NewDriver(filepath.Join(root, "uploads"), filepath.Join(root, "temp"))
	if err != nil {
		t.Fatal(err)
	}
	driver := &unavailableDelete{Driver: base, fail: true}
	cfg := config.NewConfigManager(config.DefaultDynamicConfig())
	if err := db.Exec(`CREATE TRIGGER reject_form_commit BEFORE INSERT ON file_codes
		BEGIN SELECT RAISE(ABORT, 'injected database failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, _, err = service.CreateFileShare(ctx, db, cfg.Get(), driver, "form.txt", strings.NewReader("payload"), 7, "text/plain", 1, "day")
	if err == nil || !strings.Contains(err.Error(), "injected database failure") || !strings.Contains(err.Error(), "injected storage outage") {
		t.Fatalf("failed upload did not report commit and rollback errors: %v", err)
	}
	var session model.PresignUploadSession
	if err := db.Where("mode = ?", "form").Take(&session).Error; err != nil {
		t.Fatal("lost cleanup location:", err)
	}
	if exists, err := base.FileExists(ctx, session.SavePath); err != nil || !exists {
		t.Fatalf("fixture did not leave the saved object: %v", err)
	}
	usage, err := service.GetStorageUsage(db, 100)
	if err != nil || usage.Used != 0 || usage.Reserved != 7 {
		t.Fatalf("lost reservation for pending cleanup: %+v %v", usage, err)
	}
	CleanExpiredPresignSessions(ctx, db, cfg, driver)
	var count int64
	if err := db.Model(&model.PresignUploadSession{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal("failed cleanup deleted the retry record")
	}
	driver.fail = false
	CleanExpiredPresignSessions(ctx, db, cfg, driver)
	if exists, err := base.FileExists(ctx, session.SavePath); err != nil || exists {
		t.Fatalf("recovered cleanup left object: %v", err)
	}
	if err := db.Model(&model.PresignUploadSession{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("successful cleanup kept stale session")
	}
	usage, err = service.GetStorageUsage(db, 100)
	if err != nil || usage.Used != 0 || usage.Reserved != 0 {
		t.Fatalf("successful cleanup did not release quota: %+v %v", usage, err)
	}
}
