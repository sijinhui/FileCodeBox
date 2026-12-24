package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
)

// Exercise the common service contract for existing cloud-backed shares with
// bounded local storage as a test double. Provider transport remains covered by
// its own driver fixtures; this is not a claim of live cloud acceptance.
type cloudPolicyStorage struct {
	storage.Driver
	id       string
	resolved int
}

func (s *cloudPolicyStorage) Resolve(id string) (storage.Driver, error) {
	if id != s.id {
		return nil, fmt.Errorf("unexpected storage snapshot %q", id)
	}
	s.resolved++
	return s.Driver, nil
}

func TestCloudShareCommonPublicationAndAdjustmentContract(t *testing.T) {
	for _, kind := range []string{"s3", "webdav", "onedrive"} {
		for _, style := range []string{"day", "count"} {
			t.Run(kind+"/"+style, func(t *testing.T) {
				db, local, cfg := safeUploadFixture(t)
				cfg.FileStorage, cfg.StorageID = kind, "retained-"+kind
				cfg.ShareAdjustmentEnabled = 1
				driver := &cloudPolicyStorage{Driver: local, id: cfg.StorageID}
				key := "m1." + strings.Repeat("a", 64)
				ctx := WithManagementCredential(uploadTestContext(t), key)
				body, note := "existing provider object", "cloud note\r\n<script>plain text</script>"
				plan, err := InitPresignUpload(ctx, db, cfg, driver, "cloud.txt", int64(len(body)), 2, style, note)
				if err != nil {
					t.Fatal(err)
				}
				code, err := CommitProxyUpload(ctx, db, cfg, driver, &model.PresignUploadSession{UploadID: plan.UploadID}, strings.NewReader(body), int64(len(body)), "text/plain")
				if err != nil {
					t.Fatal(err)
				}
				file, err := GetCodeFileByCode(db, code, true)
				if err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256([]byte(body))
				checksum := TrustedFileChecksum(file)
				if file.StorageID != driver.id || driver.resolved < 2 || file.PublicNote != strings.ReplaceAll(note, "\r\n", "\n") || checksum == nil || checksum.Value != hex.EncodeToString(sum[:]) {
					t.Fatalf("cloud publication contract lost: %+v", file)
				}
				// A later site backend change must not exclude an existing cloud
				// share from the generic management policy or rewrite its identity.
				cfg.FileStorage, cfg.StorageID = "local", "new-local"
				manager := config.NewConfigManager(&cfg)
				input := ShareAdjustmentInput{}
				if style == "day" {
					target := file.CreatedAt.Add(3 * 24 * time.Hour)
					input.ExpiredAt = &target
				} else {
					total := 4
					input.TotalCount = &total
				}
				updated, err := AdjustManagedShare(ctx, db, manager, key, input)
				if err != nil || updated == nil || updated.Adjustment == nil || updated.UsedCount != 0 || !updated.Adjustment.Enabled {
					t.Fatalf("existing cloud share cannot adjust: %+v %v", updated, err)
				}
				if style == "day" && !updated.ExpiredAt.Equal(*input.ExpiredAt) || style == "count" && updated.ExpiredCount != *input.TotalCount {
					t.Fatal("wrong absolute adjustment")
				}
				after, err := GetCodeFileByCode(db, code, true)
				if err != nil || after.StorageID != file.StorageID || after.FileHash != file.FileHash || after.PublicNote != file.PublicNote || after.UsedCount != 0 {
					t.Fatalf("adjustment changed publication identity or data: %+v %v", after, err)
				}
			})
		}
	}
}
