package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/internal/storage/local"
)

func TestExpiredUploadQuotaWaitsForPhysicalCleanup(t *testing.T) {
	for _, mode := range []string{"chunk", "presign"} {
		t.Run(mode, func(t *testing.T) {
			db := setupTaskTestDB(t)
			cfg := config.DefaultDynamicConfig()
			cfg.EnableChunk = 1
			cfg.StorageLimit = 8
			mgr := config.NewConfigManager(cfg)
			root := t.TempDir()
			base, err := local.NewDriver(root+"/files", root+"/chunks")
			if err != nil {
				t.Fatal(err)
			}
			driver := &unavailableDelete{Driver: base, fail: true}
			ctx := service.WithUploadCredential(context.Background(), fmt.Sprintf("v2.%d.%s", time.Now().UnixMilli(), strings.Repeat("a", 64)))
			past := time.Now().UTC().Add(-time.Minute)
			var uploadID string
			if mode == "chunk" {
				init, err := service.InitChunkUpload(ctx, db, *cfg, "part.txt", 8, 4, "fingerprint")
				if err != nil {
					t.Fatal(err)
				}
				uploadID = init.UploadID
				if _, _, err := service.UploadChunk(ctx, db, *cfg, base, uploadID, 0, strings.NewReader("part")); err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&model.UploadChunk{}).Where("upload_id = ?", uploadID).Update("expires_at", past).Error; err != nil {
					t.Fatal(err)
				}
			} else {
				init, err := service.InitPresignUpload(ctx, db, *cfg, base, "object.txt", 8, 1, "day")
				if err != nil {
					t.Fatal(err)
				}
				uploadID = init.UploadID
				var session model.PresignUploadSession
				if err := db.Where("upload_id = ?", uploadID).Take(&session).Error; err != nil {
					t.Fatal(err)
				}
				if err := base.SaveFile(ctx, strings.NewReader("uploaded"), session.SavePath, "text/plain"); err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&session).Update("expires_at", past).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", uploadID).Update("idle_expires_at", past).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&model.StorageReservation{}).Where("token = ?", mode+":"+uploadID).Update("expires_at", past).Error; err != nil {
				t.Fatal(err)
			}
			cleanup := func() {
				CleanExpiredFiles(ctx, db, mgr, driver, "")
				CleanIncompleteUploads(ctx, db, mgr, driver)
				CleanExpiredPresignSessions(ctx, db, mgr, driver)
			}
			cleanup()
			usage, err := service.GetStorageUsage(db, 8)
			if err != nil || usage.Reserved != 8 || usage.Available == nil || *usage.Available != 0 {
				t.Fatalf("failed cleanup released occupied quota: %+v %v", usage, err)
			}
			if err := service.ReserveStorage(db, "new-upload", 1, 60, 8); !errors.Is(err, service.ErrStorageQuotaExceeded) {
				t.Fatalf("expired residual object allowed overbooking: %v", err)
			}
			driver.fail = false
			cleanup()
			usage, err = service.GetStorageUsage(db, 8)
			if err != nil || usage.Reserved != 0 || usage.Used != 0 {
				t.Fatalf("confirmed cleanup did not release quota: %+v %v", usage, err)
			}
		})
	}
}

func TestExpiredTextReservationDoesNotKeepPhantomCapacity(t *testing.T) {
	db := setupTaskTestDB(t)
	past := time.Now().UTC().Add(-time.Minute)
	for _, key := range []string{"text:interrupted", "chunk:unresolved", "presign:unresolved"} {
		if err := db.Create(&model.StorageReservation{Token: key, Size: 4, ExpiresAt: past}).Error; err != nil {
			t.Fatal(err)
		}
	}
	CleanExpiredFiles(context.Background(), db, config.NewConfigManager(config.DefaultDynamicConfig()), nil, "")
	usage, err := service.GetStorageUsage(db, 100)
	if err != nil || usage.Reserved != 8 {
		t.Fatalf("only proven object-free text leases may be reaped: %+v %v", usage, err)
	}
}
