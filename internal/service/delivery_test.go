package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"filecodebox/pkg/token"

	"gorm.io/gorm"
)

func deliveryFixture(t *testing.T, db *gorm.DB, cfg config.DynamicConfig, count int) (*DeliverySummary, string, DeliveryAuthorization) {
	t.Helper()
	code, err := CreateDeliveryCode(db, DeliveryInput{Remark: "private admin note", ExpiresAt: time.Now().UTC().Add(24 * time.Hour), MaxCount: count})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := ReadDeliverySecret(db, code.ID)
	if err != nil {
		t.Fatal(err)
	}
	access, err := ExchangeDeliveryCode(db, cfg, secret)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := token.VerifyDeliveryToken(access.AccessToken, cfg.JWTSecret, false)
	if err != nil {
		t.Fatal(err)
	}
	return code, secret, DeliveryAuthorizationForClaims(claims)
}

func TestDeliveryReservationReplayAndSuccessfulConsumption(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.OpenUpload, cfg.JWTSecret = 0, "delivery-test-secret"
	code, _, auth := deliveryFixture(t, db, cfg, 1)
	ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	init, err := InitChunkUpload(ctx, db, cfg, "one.txt", 8, 2, "fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		replay, err := InitChunkUpload(ctx, db, cfg, "one.txt", 8, 2, "fingerprint")
		if err != nil || replay.UploadID != init.UploadID {
			t.Fatalf("init replay: %+v %v", replay, err)
		}
	}
	if _, err := InitChunkUpload(WithDeliveryAuthorization(uploadTestContext(t), auth), db, cfg, "two.txt", 8, 2, "fingerprint"); !errors.Is(err, ErrDeliveryQuota) {
		t.Fatalf("quota: %v", err)
	}
	summary, _ := GetDeliveryCode(db, code.ID)
	if summary.ReservedCount != 1 || summary.UsedCount != 0 {
		t.Fatalf("wrong reservation: %+v", summary)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("ab")); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for index := 1; index < 4; index++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, index, strings.NewReader("ab")); err != nil {
				t.Error(err)
			}
		}(index)
	}
	group.Wait()
	result, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	replay, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil || replay != result {
		t.Fatalf("complete replay: %s %v", replay, err)
	}
	summary, _ = GetDeliveryCode(db, code.ID)
	if summary.UsedCount != 1 || summary.ReservedCount != 0 {
		t.Fatalf("wrong consumption: %+v", summary)
	}
	var file model.FileCode
	if err := db.Where("code = ?", result).Take(&file).Error; err != nil {
		t.Fatal(err)
	}
	if file.DeliveryID == nil || *file.DeliveryID != code.ID {
		t.Fatal("file lost delivery association")
	}
	if err := DeleteFilePhysical(context.Background(), db, driver, file.ID); err != nil {
		t.Fatal(err)
	}
	summary, _ = GetDeliveryCode(db, code.ID)
	if summary.UsedCount != 1 {
		t.Fatal("file removal refunded a consumed slot")
	}
}

func TestDeliverySingleRemainingSlotIsAtomic(t *testing.T) {
	db, _, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-test-secret"
	code, _, auth := deliveryFixture(t, db, cfg, 1)
	contexts := make([]context.Context, 8)
	for i := range contexts {
		contexts[i] = WithDeliveryAuthorization(uploadTestContext(t), auth)
	}
	results := make(chan error, len(contexts))
	var group sync.WaitGroup
	for _, ctx := range contexts {
		group.Add(1)
		go func(ctx context.Context) {
			defer group.Done()
			_, err := InitChunkUpload(ctx, db, cfg, "race.txt", 4, 2, "same")
			results <- err
		}(ctx)
	}
	group.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrDeliveryQuota) {
			t.Fatal(err)
		}
	}
	if success != 1 {
		t.Fatalf("%d uploads obtained one slot", success)
	}
	summary, _ := GetDeliveryCode(db, code.ID)
	usage, _ := GetStorageUsage(db, 0)
	if summary.ReservedCount != 1 || usage.Reserved != 4 {
		t.Fatalf("non-atomic reservation: %+v %+v", summary, usage)
	}
}

func TestDeliverySessionCannotBorrowAnotherAuthorization(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-test-secret"
	_, _, a := deliveryFixture(t, db, cfg, 2)
	_, _, b := deliveryFixture(t, db, cfg, 2)
	capability := uploadTestContext(t)
	ctx := WithDeliveryAuthorization(capability, a)
	init, err := InitChunkUpload(ctx, db, cfg, "a.txt", 4, 2, "same")
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []context.Context{capability, WithDeliveryAuthorization(capability, b)} {
		if _, _, err := UploadChunk(denied, db, cfg, driver, init.UploadID, 0, strings.NewReader("ab")); !errors.Is(err, ErrDeliverySession) {
			t.Fatalf("borrowed write: %v", err)
		}
		if _, err := InitChunkUpload(denied, db, cfg, "a.txt", 4, 2, "same"); !errors.Is(err, ErrDeliverySession) {
			t.Fatalf("borrowed init: %v", err)
		}
		if _, _, err := CompleteChunkUpload(denied, db, cfg, driver, init.UploadID, 1, "day"); !errors.Is(err, ErrDeliverySession) {
			t.Fatalf("borrowed completion: %v", err)
		}
		if _, err := GetUploadStatus(denied, db, init.UploadID); err != nil {
			t.Fatal("capability status was blocked", err)
		}
	}
	other := WithDeliveryAuthorization(uploadTestContext(t), a)
	if _, err := GetUploadStatus(other, db, init.UploadID); !errors.Is(err, ErrUploadCredential) {
		t.Fatalf("same code took another visitor's session: %v", err)
	}
	if err := CancelUpload(capability, db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
}

type deliveryDeleteFailure struct{ storage.Driver }

func (d deliveryDeleteFailure) DeleteFile(context.Context, storage.StoredFile) error {
	return errors.New("injected delete outage")
}

func TestDeliveryCancellationReturnsSlotButKeepsUncleanBytes(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-test-secret"
	code, _, auth := deliveryFixture(t, db, cfg, 1)
	capability := uploadTestContext(t)
	ctx := WithDeliveryAuthorization(capability, auth)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "a.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	if err := CancelPresignUpload(capability, db, deliveryDeleteFailure{driver}, init.UploadID); err != nil {
		t.Fatal(err)
	}
	summary, _ := GetDeliveryCode(db, code.ID)
	usage, _ := GetStorageUsage(db, 0)
	status, err := GetPresignStatus(capability, db, init.UploadID)
	if err != nil || !status.CleanupPending || summary.ReservedCount != 0 || usage.Reserved != 4 {
		t.Fatalf("premature capacity release: %+v %+v %+v %v", summary, usage, status, err)
	}
	if _, err := InitPresignUpload(WithDeliveryAuthorization(uploadTestContext(t), auth), db, cfg, driver, "b.txt", 4, 1, "day"); err != nil {
		t.Fatal("slot was not returned", err)
	}
}

func TestDeliveryTextAndFormShareUseTheSameQuota(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.OpenUpload, cfg.JWTSecret = 0, "delivery-test-secret"
	code, _, auth := deliveryFixture(t, db, cfg, 2)
	ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	first, err := CreateTextShare(ctx, db, cfg, "hello", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := CreateTextShare(ctx, db, cfg, "hello", 1, "day")
	if err != nil || repeated != first {
		t.Fatalf("text duplicated: %s %v", repeated, err)
	}
	if _, err := CreateTextShare(ctx, db, cfg, "changed", 1, "day"); !errors.Is(err, ErrUploadConflict) {
		t.Fatal(err)
	}
	fileCtx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	file, _, err := CreateFileShare(fileCtx, db, cfg, driver, "form.txt", strings.NewReader("body"), 4, "text/plain", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	replay, _, err := CreateFileShare(fileCtx, db, cfg, driver, "form.txt", strings.NewReader("not read"), 4, "text/plain", 1, "day")
	if err != nil || replay != file {
		t.Fatalf("form duplicated: %s %v", replay, err)
	}
	summary, _ := GetDeliveryCode(db, code.ID)
	if summary.UsedCount != 2 || summary.ReservedCount != 0 {
		t.Fatalf("quota not shared: %+v", summary)
	}
	if _, err := CreateTextShare(WithDeliveryAuthorization(uploadTestContext(t), auth), db, cfg, "third", 1, "day"); !errors.Is(err, ErrDeliveryQuota) {
		t.Fatal(err)
	}
	if _, err := CurrentTextUpload(ctx, db, false); err != nil {
		t.Fatal(err)
	}
}

type deliveryHeldSave struct {
	storage.Driver
	started chan struct{}
	release chan struct{}
}

func (d *deliveryHeldSave) SaveFile(ctx context.Context, r io.Reader, path, typ string) error {
	close(d.started)
	<-d.release // intentionally ignore cancellation to exercise late publication
	return d.Driver.SaveFile(context.WithoutCancel(ctx), r, path, typ)
}

func TestDeliveryRevocationCommitsBeforeInflightWriteAndCannotRevive(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-test-secret"
	code, secret, auth := deliveryFixture(t, db, cfg, 1)
	capability := uploadTestContext(t)
	ctx := WithDeliveryAuthorization(capability, auth)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "late.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	held := &deliveryHeldSave{Driver: driver, started: make(chan struct{}), release: make(chan struct{})}
	finished := make(chan error, 1)
	go func() {
		_, err := CommitProxyUpload(ctx, db, cfg, held, &model.PresignUploadSession{UploadID: init.UploadID}, strings.NewReader("body"), 4, "text/plain")
		finished <- err
	}()
	select {
	case <-held.started:
	case <-time.After(3 * time.Second):
		t.Fatal("write did not start")
	}
	changed := make(chan error, 1)
	go func() { _, err := ChangeDeliveryCode(db, code.ID, "disable"); changed <- err }()
	select {
	case err := <-changed:
		if err != nil {
			close(held.release)
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(held.release)
		t.Fatal("revocation waited for I/O")
	}
	if _, err := ChangeDeliveryCode(db, code.ID, "enable"); err != nil {
		close(held.release)
		t.Fatal(err)
	}
	close(held.release)
	if err := <-finished; err == nil {
		t.Fatal("revoked write published")
	}
	var count int64
	db.Model(&model.FileCode{}).Count(&count)
	if count != 0 {
		t.Fatal("late write created a file")
	}
	if _, err := ValidateDeliveryAuthorization(db, auth); !errors.Is(err, ErrDeliveryInvalid) {
		t.Fatal("old token revived", err)
	}
	if _, err := ExchangeDeliveryCode(db, cfg, secret); err != nil {
		t.Fatal("enabled code cannot issue new grant", err)
	}
	status, err := GetPresignStatus(capability, db, init.UploadID)
	if err != nil || status.State != UploadCancelled {
		t.Fatalf("lost terminal status: %+v %v", status, err)
	}
}

func TestDeliveryEditRenewalAndArchiveBoundaries(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-test-secret"
	code, secret, auth := deliveryFixture(t, db, cfg, 2)
	ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	init, err := InitChunkUpload(ctx, db, cfg, "bound.txt", 4, 2, "hash")
	if err != nil {
		t.Fatal(err)
	}
	other := WithDeliveryAuthorization(uploadTestContext(t), auth)
	if _, err := InitPresignUpload(other, db, cfg, driver, "other.txt", 4, 1, "day"); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateDeliveryCode(db, code.ID, DeliveryInput{ExpiresAt: code.ExpiresAt, MaxCount: 1}); !errors.Is(err, ErrDeliveryLimit) {
		t.Fatal("edit ignored reservations", err)
	}
	access, err := ExchangeDeliveryCode(db, cfg, secret)
	if err != nil || access.Remaining != 0 {
		t.Fatalf("empty remaining must still issue access: %+v %v", access, err)
	}
	if _, err := UpdateDeliveryCode(db, code.ID, DeliveryInput{ExpiresAt: code.ExpiresAt.Add(24 * time.Hour), MaxCount: 2}); err != nil {
		t.Fatal(err)
	}
	refreshed, err := RefreshDeliveryAccess(db, cfg, access.AccessToken)
	if err != nil || !refreshed.GrantExpiresAt.Equal(access.GrantExpiresAt) {
		t.Fatalf("renewal extended original grant: %+v %v", refreshed, err)
	}
	status, _ := GetUploadStatus(ctx, db, init.UploadID)
	if !status.AbsoluteExpiresAt.Equal(init.AbsoluteExpiresAt) {
		t.Fatal("edit extended an existing upload")
	}
	shortened := time.Now().UTC().Add(time.Hour)
	if _, err := UpdateDeliveryCode(db, code.ID, DeliveryInput{ExpiresAt: shortened, MaxCount: 2}); err != nil {
		t.Fatal(err)
	}
	status, _ = GetUploadStatus(ctx, db, init.UploadID)
	if !status.AbsoluteExpiresAt.Equal(shortened) {
		t.Fatal("shorter expiry was not enforced")
	}
	if _, err := ChangeDeliveryCode(db, code.ID, "reset"); err != nil {
		t.Fatal(err)
	}
	if _, err := ExchangeDeliveryCode(db, cfg, secret); !errors.Is(err, ErrDeliveryInvalid) {
		t.Fatal("old secret survived reset", err)
	}
	if _, err := RefreshDeliveryAccess(db, cfg, access.AccessToken); !errors.Is(err, ErrDeliveryInvalid) {
		t.Fatal("old token survived reset", err)
	}
	if _, err := ChangeDeliveryCode(db, code.ID, "archive"); err != nil {
		t.Fatal(err)
	}
	list, err := ListDeliveryCodes(db, 1, 20, true)
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != code.ID {
		t.Fatalf("archive lost row: %+v %v", list, err)
	}
	if _, err := ChangeDeliveryCode(db, code.ID, "enable"); !errors.Is(err, ErrDeliveryArchived) {
		t.Fatal("archive mutable", err)
	}
}

func TestDeliveryNewUploadsRejectNonLocalBackend(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-test-secret"
	_, _, auth := deliveryFixture(t, db, cfg, 3)
	for _, kind := range []string{"s3", "webdav", "onedrive"} {
		cfg.FileStorage = kind
		ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
		if _, err := InitChunkUpload(ctx, db, cfg, "a.txt", 4, 2, "hash"); !errors.Is(err, ErrDeliveryBackend) {
			t.Fatal(kind, err)
		}
		if _, err := InitPresignUpload(ctx, db, cfg, driver, "a.txt", 4, 1, "day"); !errors.Is(err, ErrDeliveryBackend) {
			t.Fatal(kind, err)
		}
		if _, err := CreateTextShare(ctx, db, cfg, "text", 1, "day"); !errors.Is(err, ErrDeliveryBackend) {
			t.Fatal(kind, err)
		}
	}
}
