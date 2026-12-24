package service

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"gorm.io/gorm"
)

func TestAdminCollectionLifecycleAndCapacity(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.StorageLimit = 8
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("d", 64))
	input := collectionInput(t)
	input.PublicNote = "<script>plain</script>\n公开说明"
	input.Files[0].Name = "literal%_name.txt"
	parent, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	assertCapacity := func(used, reserved int64) *CapacityOverview {
		t.Helper()
		view, err := BuildCapacityOverview(db, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if view.Business.Used != used || view.Business.Reserved != reserved || view.Business.Available == nil || *view.Business.Available != 0 {
			t.Fatalf("capacity %+v", view)
		}
		if view.ChunkTemporary.PhysicalBytes != nil || view.PendingUploads.PhysicalBytes != nil {
			t.Fatal("invented physical usage")
		}
		return view
	}
	view := assertCapacity(0, 8)
	if view.ChunkTemporary.Reserved != 16 || view.PendingUploads.Count != 0 {
		t.Fatalf("initial %+v", view)
	}
	var firstCode string
	for i := range input.Files {
		code := finishCollectionMember(t, ctx, db, driver, cfg, input, parent, i)
		if i == 0 {
			firstCode = code
		}
		assertCapacity(int64((i+1)*4), int64((1-i)*4))
	}
	if _, err := PublishCollection(ctx, db, cfg); err != nil {
		t.Fatal(err)
	}
	list, err := ListAdminCollections(db, 1, 1, "%_", "ready")
	if err != nil || list.Total != 1 || len(list.Items) != 1 || list.CountUnit != "collections" {
		t.Fatalf("list %+v %v", list, err)
	}
	detail, err := AdminCollection(db, parent.ID)
	if err != nil || detail.MemberCount != 2 || detail.TotalBytes != 8 || detail.StoredMemberCount != 2 || detail.State != UploadReady || detail.PublicNote != input.PublicNote {
		t.Fatalf("detail %+v %v", detail, err)
	}
	encoded, _ := json.Marshal(detail)
	for _, secret := range []string{"credential_hash", "management_hash", "file_policy_snapshot", "save_path", input.Files[0].Capability} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
	memberID := *detail.Members[0].FileID
	code, prefix, suffix := "new-code", "renamed", ".txt"
	if err := UpdateFile(db, memberID, &code, &prefix, &suffix, nil, nil); !errors.Is(err, ErrCollectionMemberOperation) {
		t.Fatalf("update %v", err)
	}
	if _, err := ApplyFilePolicyAction(db, memberID, "make_permanent", nil); !errors.Is(err, ErrCollectionMemberOperation) {
		t.Fatalf("policy %v", err)
	}
	if err := DeleteFilePhysical(ctx, db, driver, memberID); !errors.Is(err, ErrCollectionMemberOperation) {
		t.Fatalf("delete %v", err)
	}
	note := "private admin note"
	if _, err := UpdateFileMetadata(db, memberID, &note, []string{"tag"}, true, true); err != nil {
		t.Fatal(err)
	}
	read, err := OpenAdminDownload(ctx, db, driver, memberID, "")
	if err != nil {
		t.Fatal(err)
	}
	read.Close()
	text := ""
	ordinary := model.FileCode{Code: "solo1", Prefix: "independent", Text: &text, ExpiredCount: -1}
	if err := db.Create(&ordinary).Error; err != nil {
		t.Fatal(err)
	}
	for _, apply := range []func() (map[string]interface{}, error){
		func() (map[string]interface{}, error) {
			return BatchUpdateFiles(db, []uint{memberID, ordinary.ID}, nil, nil, true)
		},
		func() (map[string]interface{}, error) {
			return ApplyFilesPolicyAction(db, []uint{memberID, ordinary.ID}, "extend_24h", nil)
		},
		func() (map[string]interface{}, error) {
			return BatchDeleteFiles(ctx, db, driver, []uint{memberID, ordinary.ID})
		},
	} {
		result, err := apply()
		if err != nil {
			t.Fatal(err)
		}
		failures := result["failed"].([]map[string]interface{})
		if len(failures) != 1 || failures[0]["id"] != memberID || failures[0]["error_code"] != "COLLECTION_MEMBER_OPERATION" {
			t.Fatalf("batch %+v", result)
		}
	}
	if err := db.Model(&model.FileCode{}).Where("id=?", memberID).Update("used_count", 3).Error; err != nil {
		t.Fatal(err)
	}
	failed := &failedClaimStorage{Driver: driver, failDelete: true}
	detail, err = RevokeAdminCollection(ctx, db, failed, parent.ID)
	if err != nil || detail.State != "revoked" || !detail.CleanupPending || detail.UsedCount != 3 {
		t.Fatalf("pending revoke %+v %v", detail, err)
	}
	view = assertCapacity(8, 0)
	if view.PendingFiles.Count != 2 || view.PendingFiles.AccountedBytes != 8 || view.PendingCollections != 1 {
		t.Fatalf("pending %+v", view)
	}
	if _, err := CreateDownloadClaim(ctx, db, firstCode, "", parent.ID); err == nil {
		t.Fatal("revoked member accessible")
	}
	detail, err = RevokeAdminCollection(ctx, db, driver, parent.ID)
	if err != nil || detail.CleanupPending || detail.StoredMemberCount != 0 || detail.MemberCount != 2 || detail.TotalBytes != 8 || detail.UsedCount != 3 {
		t.Fatalf("cleaned %+v %v", detail, err)
	}
	for _, member := range detail.Members {
		if member.State != "removed" || member.FileID != nil {
			t.Fatalf("retained %+v", member)
		}
	}
	view, err = BuildCapacityOverview(db, cfg)
	if err != nil || view.Business.Used != 0 || view.Business.Reserved != 0 || view.PendingFiles.Count != 0 || view.PendingUploads.Count != 0 || view.PendingCollections != 0 {
		t.Fatalf("cleaned capacity %+v %v", view, err)
	}
	list, err = ListAdminCollections(db, 1, 20, "", "revoked")
	if err != nil || list.Total != 1 {
		t.Fatalf("terminal list %+v %v", list, err)
	}
}

func TestAdminCapacityLegacyPendingUnknownAndQuota(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.StorageLimit = 0
	cfg.ChunkTempLimit = 16
	past := time.Now().UTC().Add(-time.Hour)
	for _, file := range []model.FileCode{
		{Code: "nas01", FilePath: LocalRefMarker, Size: 100, ExpiredCount: -1, ExpiredAt: &past},
		{Code: "cloud", StorageID: "cloud-fixture", Size: 7, ExpiredCount: 0},
	} {
		if err := db.Create(&file).Error; err != nil {
			t.Fatal(err)
		}
		if file.Code == "cloud" {
			// GORM applies the -1 default to a zero value on Create.
			if err := db.Model(&file).Update("expired_count", 0).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	ch := model.UploadChunk{UploadID: "legacy-chunk", ChunkIndex: -1, FileSize: 5, ChunkSize: 3, TotalChunks: 2, TempReservedBytes: 10, ExpiresAt: &past}
	if err := db.Create(&ch).Error; err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		part := model.UploadChunk{UploadID: ch.UploadID, ChunkIndex: i, FileSize: 5, ChunkSize: 3, TotalChunks: 2, Completed: true}
		if err := db.Create(&part).Error; err != nil {
			t.Fatal(err)
		}
	}
	p := model.PresignUploadSession{UploadID: "legacy-form", Mode: "form", SavePath: "legacy/form.txt", FileSize: 3, ExpiresAt: past}
	if err := db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	for token, size := range map[string]int64{"chunk:legacy-chunk": 5, "presign:legacy-form": 3, "orphan": 2} {
		if err := db.Create(&model.StorageReservation{Token: token, Size: size, ExpiresAt: past}).Error; err != nil {
			t.Fatal(err)
		}
	}
	view, err := BuildCapacityOverview(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if view.Business.Available != nil || view.Business.Used != 7 || view.Business.Reserved != 10 || view.LocalReferences != 1 || view.ChunkTemporary.Reserved != 10 || view.ChunkTemporary.ConfirmedBytes != 5 || view.ChunkTemporary.Available != 6 {
		t.Fatalf("ledger %+v", view)
	}
	if view.PendingFiles.Count != 2 || view.PendingFiles.AccountedBytes != 7 || view.PendingUploads.Count != 3 || view.PendingUploads.ReservedBytes != 10 || view.PendingUploads.TempReservedBytes != 10 {
		t.Fatalf("pending %+v", view)
	}
	if _, err := InitChunkUpload(uploadTestContext(t), db, cfg, "too-large.txt", 4, 4, "fingerprint"); !errors.Is(err, ErrChunkTempQuota) {
		t.Fatalf("temporary capacity rejection: %v", err)
	}
	if err := CleanupChunkUpload(context.Background(), db, cfg, driver, ch.UploadID); err != nil {
		t.Fatal(err)
	}
	if err := CleanupPresignUpload(context.Background(), db, driver, p.UploadID); err != nil {
		t.Fatal(err)
	}
	view, err = BuildCapacityOverview(db, cfg)
	if err != nil || view.ChunkTemporary.Reserved != 0 || view.ChunkTemporary.ConfirmedBytes != 0 || view.PendingUploads.Count != 1 || view.Business.Reserved != 2 {
		t.Fatalf("legacy cleanup %+v %v", view, err)
	}
	cfg.StorageLimit = 8
	view, err = BuildCapacityOverview(db, cfg)
	if err != nil || view.Business.Available == nil || *view.Business.Available != 0 {
		t.Fatalf("exceeded %+v %v", view, err)
	}
	if err := ReserveStorage(db, "another", 1, 60, cfg.StorageLimit); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("business quota %v", err)
	}
}

func TestAdminCapacitySingleSnapshotAcrossPublication(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capacity.sqlite")
	reader, err := repository.InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := reader.DB()
	defer conn.Close()
	if err := reader.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
		t.Fatal(err)
	}
	writer, err := repository.InitDB(path)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := writer.DB()
	defer other.Close()
	if err := ReserveStorage(writer, "snapshot", 8, 60, 8); err != nil {
		t.Fatal(err)
	}
	published := false
	// Interleave a real committed publication after the used-byte SELECT and
	// before the reserved-byte SELECT, through another SQLite connection.
	if err := reader.Callback().Row().Before("gorm:row").Register("test:publish", func(tx *gorm.DB) {
		if tx.Statement.Table != "storage_reservations" || published {
			return
		}
		published = true
		err := writer.Transaction(func(w *gorm.DB) error {
			if err := w.Create(&model.FileCode{Code: "snap1", Size: 8, ExpiredCount: -1}).Error; err != nil {
				return err
			}
			return w.Where("token=?", "snapshot").Delete(&model.StorageReservation{}).Error
		})
		if err != nil {
			tx.AddError(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer reader.Callback().Row().Remove("test:publish")
	cfg := *config.DefaultDynamicConfig()
	cfg.StorageLimit = 8
	view, err := BuildCapacityOverview(reader, cfg)
	if err != nil || !published || view.Business.Used != 0 || view.Business.Reserved != 8 || *view.Business.Available != 0 {
		t.Fatalf("mixed snapshot %+v published=%v %v", view, published, err)
	}
	view, err = BuildCapacityOverview(reader, cfg)
	if err != nil || view.Business.Used != 8 || view.Business.Reserved != 0 {
		t.Fatalf("next snapshot %+v %v", view, err)
	}
}

func TestAdminCollectionQueryUnitsExpiryAndBounds(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	past, future := time.Now().UTC().Add(-time.Hour), time.Now().UTC().Add(time.Hour)
	for i, id := range []string{strings.Repeat("a", 32), strings.Repeat("b", 32), "cancel-" + strings.Repeat("c", 24)} {
		state := UploadReady
		expiry := future
		if i == 0 {
			expiry = past
		}
		if i == 2 {
			state = UploadCancelled
		}
		parent := model.Collection{ID: id, Code: id, CredentialHash: id, ManagementHash: id, State: state, ExpiredAt: &expiry, UploadExpiresAt: future}
		if err := db.Create(&parent).Error; err != nil {
			t.Fatal(err)
		}
	}
	list, err := ListAdminCollections(db, 1, 1, "", "")
	if err != nil || list.Total != 2 || len(list.Items) != 1 || list.CountUnit != "collections" {
		t.Fatalf("first %+v %v", list, err)
	}
	second, err := ListAdminCollections(db, 2, 1, "", "")
	if err != nil || second.Total != 2 || len(second.Items) != 1 || second.Items[0].ID == list.Items[0].ID {
		t.Fatalf("second %+v %v", second, err)
	}
	expired, err := ListAdminCollections(db, 0, 1000, "", "expired")
	if err != nil || expired.Page != 1 || expired.Size != 50 || expired.Total != 1 || !expired.Items[0].CleanupPending {
		t.Fatalf("expired %+v %v", expired, err)
	}
	if _, err := ListAdminCollections(db, 1, 20, strings.Repeat("字", 241), ""); !errors.Is(err, ErrAdminCollectionInput) {
		t.Fatalf("unbounded query %v", err)
	}
	if _, err := AdminCollection(db, "cancel-"+strings.Repeat("c", 24)); !errors.Is(err, ErrAdminCollectionInput) {
		t.Fatalf("tombstone %v", err)
	}
}
