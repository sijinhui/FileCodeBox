package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage"
	"gorm.io/gorm"
)

func collectionInput(t *testing.T) CollectionInput {
	t.Helper()
	return CollectionInput{ExpireValue: 1, ExpireStyle: "day", Files: []CollectionFileInput{
		{Name: "same.txt", Size: 4, Fingerprint: "one", Capability: uploadTestContext(t).Value(uploadCredentialKey{}).(string)},
		{Name: "same.txt", Size: 4, Fingerprint: "two", Capability: uploadTestContext(t).Value(uploadCredentialKey{}).(string)},
	}}
}

func finishCollectionMember(t *testing.T, ctx context.Context, db *gorm.DB, driver storage.Driver, cfg config.DynamicConfig, input CollectionInput, status *CollectionStatus, index int) string {
	t.Helper()
	memberCtx := WithManagementCredential(WithUploadCredential(ctx, input.Files[index].Capability), "")
	member := status.Members[index]
	if member.Kind == "presign" {
		code, err := CommitProxyUpload(memberCtx, db, cfg, driver, &model.PresignUploadSession{UploadID: member.UploadID}, strings.NewReader("data"), 4, "text/plain")
		if err != nil {
			t.Fatal(err)
		}
		return code
	}
	if _, _, err := UploadChunk(memberCtx, db, cfg, driver, member.UploadID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	code, _, err := CompleteChunkUpload(memberCtx, db, cfg, driver, member.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestManagedShareIndependentAuthorityAndDurableRevocation(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	manager := "m1." + strings.Repeat("a", 64)
	ctx := WithManagementCredential(uploadTestContext(t), manager)
	code, err := CreateTextShare(ctx, db, cfg, "managed text", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	for _, credential := range []string{code, ctx.Value(uploadCredentialKey{}).(string), "m1." + strings.Repeat("b", 64)} {
		if _, err := ManagedShare(db, credential); !errors.Is(err, ErrManagementCredential) {
			t.Fatalf("accepted other authority: %v", err)
		}
	}
	status, err := ManagedShare(db, manager)
	if err != nil || status.Code != code || status.State != UploadReady {
		t.Fatalf("status %+v %v", status, err)
	}
	claim, err := CreateDownloadClaim(ctx, db, code, "")
	if err != nil {
		t.Fatal(err)
	}
	status, err = RevokeManagedShare(ctx, db, driver, manager)
	if err != nil || status.State != "revoked" || status.CleanupPending {
		t.Fatalf("revoke %+v %v", status, err)
	}
	if _, err := GetDownloadClaim(ctx, db, code, claim.Token); err == nil {
		t.Fatal("revoked claim survived")
	}
	if _, err := RevokeManagedShare(ctx, db, driver, manager); err != nil {
		t.Fatal(err)
	}
	if replay, err := CreateTextShare(ctx, db, cfg, "managed text", 1, "day"); err != nil || replay != code {
		t.Fatalf("lost response replay %s %v", replay, err)
	}
	if _, err := CreateTextShare(WithManagementCredential(ctx, "m1."+strings.Repeat("c", 64)), db, cfg, "managed text", 1, "day"); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("rebound manager: %v", err)
	}
}

func TestPickupReservationProtectsAllWritersAndBoundIdentity(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("a", 64))
	init, err := InitChunkUpload(ctx, db, cfg, "waiting.txt", 4, 4, "hash")
	if err != nil {
		t.Fatal(err)
	}
	if init.ReservedCode == "" || init.PublicationID == "" {
		t.Fatal("missing reservation")
	}
	if _, err := CreateDownloadClaim(ctx, db, init.ReservedCode, ""); err == nil {
		t.Fatal("pending code downloadable")
	}
	if err := db.Create(&model.FileCode{Code: init.ReservedCode}).Error; err == nil {
		t.Fatal("legacy insert stole pending code")
	}
	other := model.FileCode{Code: "other", ExpiredCount: -1}
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&other).Update("code", init.ReservedCode).Error; err == nil {
		t.Fatal("admin edit stole pending code")
	}
	if _, err := PublicPickupStatus(db, init.ReservedCode, strings.Repeat("0", 32)); err == nil {
		t.Fatal("wrong publication accepted")
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data")); err != nil {
		t.Fatal(err)
	}
	code, _, err := CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 1, "day")
	if err != nil || code != init.ReservedCode {
		t.Fatalf("changed reservation %s %v", code, err)
	}
	if _, err := CreateDownloadClaim(ctx, db, code, "", init.PublicationID); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateDownloadClaim(ctx, db, code, "", "wrong-publication"); err == nil {
		t.Fatal("stale waiting link accepted")
	}
	status, err := PublicPickupStatus(db, code, init.PublicationID)
	if err != nil || status.State != UploadReady {
		t.Fatalf("status %+v %v", status, err)
	}
	if _, err := RevokeManagedShare(ctx, db, driver, "m1."+strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	status, err = PublicPickupStatus(db, code, init.PublicationID)
	if err != nil || status.State == UploadReady {
		t.Fatalf("revoked waiting link ready %+v %v", status, err)
	}
}

func TestCollectionAtomicPublicationQuotaAndRevocation(t *testing.T) {
	for _, chunks := range []int{0, 1} {
		t.Run(map[int]string{0: "proxy", 1: "chunks"}[chunks], func(t *testing.T) {
			db, driver, cfg := safeUploadFixture(t)
			cfg.EnableChunk = chunks
			cfg.StorageLimit = 8
			manager := "m1." + strings.Repeat("c", 64)
			ctx := WithManagementCredential(uploadTestContext(t), manager)
			input := collectionInput(t)
			collection, err := InitCollection(ctx, db, cfg, driver, input)
			if err != nil {
				t.Fatal(err)
			}
			usage, err := GetStorageUsage(db, 8)
			if err != nil || usage.Used != 0 || usage.Reserved != 8 {
				t.Fatalf("init quota %+v %v", usage, err)
			}
			first := finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 0)
			if _, err := CreateDownloadClaim(ctx, db, first, ""); !errors.Is(err, ErrCollectionNotReady) {
				t.Fatalf("legacy bypass %v", err)
			}
			if _, err := PublishCollection(ctx, db, cfg); !errors.Is(err, ErrCollectionNotReady) {
				t.Fatalf("partial publish %v", err)
			}
			usage, _ = GetStorageUsage(db, 8)
			if usage.Used != 4 || usage.Reserved != 4 {
				t.Fatalf("staged quota %+v", usage)
			}
			finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 1)
			ready, err := PublishCollection(ctx, db, cfg)
			if err != nil || ready.State != UploadReady {
				t.Fatalf("publish %+v %v", ready, err)
			}
			if _, err := PublishCollection(ctx, db, cfg); err != nil {
				t.Fatal(err)
			}
			claim, err := CreateDownloadClaim(ctx, db, first, "")
			if err != nil {
				t.Fatal(err)
			}
			read, err := OpenClaimDownload(ctx, db, driver, first, claim.Token, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := read.Activate(); err != nil {
				t.Fatal(err)
			}
			read.Close()
			status, err := RevokeManagedCollection(ctx, db, driver, manager)
			if err != nil || status.State != "revoked" || status.CleanupPending {
				t.Fatalf("revoke %+v %v", status, err)
			}
			if _, err := GetDownloadClaim(ctx, db, first, claim.Token); err == nil {
				t.Fatal("revoked collection claim survived")
			}
			usage, _ = GetStorageUsage(db, 8)
			if usage.Used != 0 || usage.Reserved != 0 {
				t.Fatalf("cleanup quota %+v", usage)
			}
		})
	}
}

func TestCollectionDeliverySlotsConsumedTogetherAndReturnedOnCancel(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.OpenUpload = 0
	cfg.JWTSecret = "collection-test-secret"
	code, _, auth := deliveryFixture(t, db, cfg, 2)
	ctx := WithManagementCredential(WithDeliveryAuthorization(uploadTestContext(t), auth), "m1."+strings.Repeat("d", 64))
	input := collectionInput(t)
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 0)
	summary, _ := GetDeliveryCode(db, code.ID)
	if summary.UsedCount != 0 || summary.ReservedCount != 2 {
		t.Fatalf("premature consumption %+v", summary)
	}
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 1)
	if _, err := PublishCollection(ctx, db, cfg); err != nil {
		t.Fatal(err)
	}
	summary, _ = GetDeliveryCode(db, code.ID)
	if summary.UsedCount != 2 || summary.ReservedCount != 0 {
		t.Fatalf("publication slots %+v", summary)
	}
	if _, err := PublishCollection(ctx, db, cfg); err != nil {
		t.Fatal(err)
	}
	_, _, auth2 := deliveryFixture(t, db, cfg, 2)
	ctx2 := WithManagementCredential(WithDeliveryAuthorization(uploadTestContext(t), auth2), "m1."+strings.Repeat("e", 64))
	collection2, err := InitCollection(ctx2, db, cfg, driver, collectionInput(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CancelCollection(ctx2, db, driver); err != nil {
		t.Fatal(err)
	}
	summary, _ = GetDeliveryCode(db, auth2.ID)
	if summary.UsedCount != 0 || summary.ReservedCount != 0 {
		t.Fatalf("cancel slots %+v", summary)
	}
	if _, err := PublicCollection(db, collection2.Code, collection2.ID); err != nil {
		t.Fatal(err)
	}
}

func TestCollectionInitRollbackAndCancellationTombstone(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.StorageLimit = 7
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("f", 64))
	input := collectionInput(t)
	if _, err := InitCollection(ctx, db, cfg, driver, input); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("expected quota error %v", err)
	}
	usage, _ := GetStorageUsage(db, 7)
	if usage.Reserved != 0 || usage.Used != 0 {
		t.Fatalf("rollback quota %+v", usage)
	}
	var sessions int64
	db.Model(&model.UploadSession{}).Count(&sessions)
	if sessions != 0 {
		t.Fatal("partial init retained")
	}
	if _, err := CancelCollection(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	cfg.StorageLimit = 100
	if _, err := InitCollection(ctx, db, cfg, driver, input); !errors.Is(err, ErrUploadCancelled) {
		t.Fatalf("late init recreated cancelled collection %v", err)
	}
}

func TestCollectionExpirationBlocksMembersBeforeCleanup(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("a", 64))
	input := collectionInput(t)
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	first := finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 0)
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 1)
	if _, err := PublishCollection(ctx, db, cfg); err != nil {
		t.Fatal(err)
	}
	claim, err := CreateDownloadClaim(ctx, db, first, "")
	if err != nil {
		t.Fatal(err)
	}
	db.Model(&model.Collection{}).Where("id = ?", collection.ID).Update("expired_at", time.Now().Add(-time.Second))
	if _, err := GetDownloadClaim(ctx, db, first, claim.Token); !errors.Is(err, ErrCollectionNotReady) {
		t.Fatalf("expiry bypass %v", err)
	}
	if err := CleanupCollections(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	usage, _ := GetStorageUsage(db, 0)
	if usage.Used != 0 || usage.Reserved != 0 {
		t.Fatalf("expired quota %+v", usage)
	}
}

func TestCollectionCleanupFailureKeepsQuotaAndCancelsReaders(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.EnableChunk = 0
	manager := "m1." + strings.Repeat("9", 64)
	ctx := WithManagementCredential(uploadTestContext(t), manager)
	input := collectionInput(t)
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	first := finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 0)
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 1)
	if _, err := PublishCollection(ctx, db, cfg); err != nil {
		t.Fatal(err)
	}
	claim, err := CreateDownloadClaim(ctx, db, first, "", collection.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateDownloadClaim(ctx, db, first, "", "another-collection"); err == nil {
		t.Fatal("foreign publication accepted")
	}
	read, err := OpenClaimDownload(ctx, db, driver, first, claim.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	failed := &failedClaimStorage{Driver: driver, failDelete: true}
	done := make(chan error, 1)
	go func() { _, err := RevokeManagedCollection(ctx, db, failed, manager); done <- err }()
	select {
	case <-read.Context.Done():
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel live reader")
	}
	read.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("revocation did not finish after reader released")
	}
	status, err := ManagedCollection(db, manager)
	if err != nil || status.State != "revoked" || !status.CleanupPending {
		t.Fatalf("revoke %+v %v", status, err)
	}
	usage, _ := GetStorageUsage(db, 0)
	if usage.Used != 8 || usage.Reserved != 0 {
		t.Fatalf("unclean objects lost quota: %+v", usage)
	}
	if _, err := CreateDownloadClaim(ctx, db, first, ""); err == nil {
		t.Fatal("cleanup outage restored access")
	}
	if err := CleanupCollections(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	status, err = ManagedCollection(db, manager)
	if err != nil || status.State != "revoked" || status.CleanupPending || status.UsedCount != 1 {
		t.Fatalf("cleanup changed terminal status %+v %v", status, err)
	}
	usage, _ = GetStorageUsage(db, 0)
	if usage.Used != 0 || usage.Reserved != 0 {
		t.Fatalf("cleaned objects kept quota %+v", usage)
	}
}

func TestCollectionPublicationRechecksPolicyAndReplaysOriginalResult(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	manager := "m1." + strings.Repeat("8", 64)
	ctx := WithManagementCredential(uploadTestContext(t), manager)
	input := collectionInput(t)
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil || replay.ID != collection.ID {
		t.Fatalf("init replay %+v %v", replay, err)
	}
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 0)
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 1)
	tight := cfg
	tight.StorageLimit = 7
	if _, err := PublishCollection(ctx, db, tight); !errors.Is(err, ErrStorageQuotaExceeded) {
		t.Fatalf("tightened quota bypassed: %v", err)
	}
	current, _ := CurrentCollection(ctx, db)
	if current.State != UploadUploading {
		t.Fatal("failed publish exposed collection")
	}
	if _, err := PublishCollection(ctx, db, cfg); err != nil {
		t.Fatal(err)
	}
	tight.FileStorage = "s3"
	tight.UploadSize = 1
	replay, err = InitCollection(ctx, db, tight, driver, input)
	if err != nil || replay.State != UploadReady || replay.ID != collection.ID {
		t.Fatalf("lost ready response unrecoverable %+v %v", replay, err)
	}
}

func TestCollectionPublishCancelRaceHasOneTerminalOutcome(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("7", 64))
	input := collectionInput(t)
	collection, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	first := finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 0)
	finishCollectionMember(t, ctx, db, driver, cfg, input, collection, 1)
	start := make(chan struct{})
	outcomes := make(chan error, 2)
	go func() { <-start; _, err := PublishCollection(ctx, db, cfg); outcomes <- err }()
	go func() { <-start; _, err := CancelCollection(ctx, db, driver); outcomes <- err }()
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-outcomes; err != nil && !errors.Is(err, ErrUploadCompleted) && !errors.Is(err, ErrCollectionNotReady) {
			t.Fatal(err)
		}
	}
	state, err := CurrentCollection(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	usage, _ := GetStorageUsage(db, 0)
	switch state.State {
	case UploadReady:
		if usage.Used != 8 || usage.Reserved != 0 {
			t.Fatalf("ready quota %+v", usage)
		}
		if _, err := CreateDownloadClaim(ctx, db, first, ""); err != nil {
			t.Fatal(err)
		}
	case UploadCancelled:
		if usage.Used != 0 || usage.Reserved != 0 {
			t.Fatalf("cancel quota %+v", usage)
		}
		if _, err := CreateDownloadClaim(ctx, db, first, ""); err == nil {
			t.Fatal("cancelled member downloadable")
		}
	default:
		t.Fatalf("unexpected race state %s", state.State)
	}
}
