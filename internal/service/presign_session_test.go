package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"
)

type unreadPresignBody struct{ reads int }

func (r *unreadPresignBody) Read([]byte) (int, error) {
	r.reads++
	return 0, errors.New("must not read")
}

func TestPresignCapabilityIsolationAndInitReplay(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.StorageLimit = 8
	owner, stranger := uploadTestContext(t), uploadTestContext(t)
	first, err := InitPresignUpload(owner, db, cfg, driver, "same.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	second, err := InitPresignUpload(stranger, db, cfg, driver, "same.txt", 4, 1, "day")
	if err != nil || first.UploadID == second.UploadID {
		t.Fatalf("shared ownership: %+v %v", second, err)
	}
	replay, err := InitPresignUpload(owner, db, cfg, driver, "same.txt", 4, 1, "day")
	if err != nil || replay.UploadID != first.UploadID || !replay.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("init replay renewed or duplicated upload: %+v %v", replay, err)
	}
	found, err := LookupPresignUpload(owner, db)
	if err != nil || found.UploadID != first.UploadID {
		t.Fatal("lost init response cannot be recovered")
	}
	if _, err := InitPresignUpload(owner, db, cfg, driver, "same.txt", 4, 2, "day"); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("changed contract accepted: %v", err)
	}
	if _, err := InitChunkUpload(owner, db, cfg, "same.txt", 4, 4, "same"); !errors.Is(err, ErrUploadConflict) {
		t.Fatal("capability reused across protocols")
	}
	session := &model.PresignUploadSession{UploadID: first.UploadID}
	for _, ctx := range []context.Context{context.Background(), stranger} {
		expected := ErrUploadCredential
		if ctx == context.Background() {
			expected = ErrUploadUpgradeRequired
		}
		if _, err := GetPresignStatus(ctx, db, first.UploadID); !errors.Is(err, expected) {
			t.Fatalf("foreign status: %v", err)
		}
		body := &unreadPresignBody{}
		if _, err := CommitProxyUpload(ctx, db, cfg, driver, session, body, 4, "text/plain"); !errors.Is(err, expected) || body.reads != 0 {
			t.Fatalf("foreign write: %v reads=%d", err, body.reads)
		}
		if _, err := ConfirmDirectUpload(ctx, db, cfg, driver, session); !errors.Is(err, expected) {
			t.Fatalf("foreign confirm: %v", err)
		}
		if err := CancelPresignUpload(ctx, db, driver, first.UploadID); !errors.Is(err, expected) {
			t.Fatalf("foreign cancel: %v", err)
		}
	}
	usage, err := GetStorageUsage(db, 8)
	if err != nil || usage.Reserved != 8 || usage.Used != 0 {
		t.Fatalf("retries changed reservation: %+v %v", usage, err)
	}
}

func TestPresignInitializationIsAtomic(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	if err := db.Exec("CREATE TRIGGER reject_presign BEFORE INSERT ON upload_sessions WHEN NEW.kind = 'presign' BEGIN SELECT RAISE(ABORT, 'injected failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := InitPresignUpload(uploadTestContext(t), db, cfg, driver, "atomic.txt", 4, 1, "day"); err == nil {
		t.Fatal("injected failure ignored")
	}
	var records int64
	if err := db.Model(&model.PresignUploadSession{}).Count(&records).Error; err != nil || records != 0 {
		t.Fatal("failed init leaked metadata")
	}
	usage, err := GetStorageUsage(db, 0)
	if err != nil || usage.Reserved != 0 {
		t.Fatal("failed init leaked capacity")
	}
}

func TestPresignResultSurvivesCleanupAndRestart(t *testing.T) {
	root := t.TempDir()
	dsn := filepath.Join(root, "presign.sqlite")
	db, err := repository.InitDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	driver, err := local.NewDriver(root+"/files", root+"/temp")
	if err != nil {
		t.Fatal(err)
	}
	cfg := *config.DefaultDynamicConfig()
	var published atomic.Int32
	ctx := WithUploadPublished(uploadTestContext(t), func() { published.Add(1) })
	init, err := InitPresignUpload(ctx, db, cfg, driver, "result.txt", 4, 1, "count")
	if err != nil {
		t.Fatal(err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	code, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	original, err := GetCodeFileByCode(db, code, false)
	if err != nil {
		t.Fatal(err)
	}
	if original.FileHash != "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7" {
		t.Fatalf("wrong content digest: %s", original.FileHash)
	}
	connection, _ := db.DB()
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = repository.InitDB(dsn)
	if err != nil {
		t.Fatal(err)
	}
	connection, _ = db.DB()
	defer connection.Close()
	cfg.OpenUpload = 0
	closed := WithUploadPolicy(ctx, func() (config.DynamicConfig, error) { return cfg, ErrUploadForbidden })
	body := &unreadPresignBody{}
	replay, err := CommitProxyUpload(closed, db, cfg, driver, session, body, 999, "application/invalid")
	if err != nil || replay != code || body.reads != 0 || published.Load() != 1 {
		t.Fatalf("completion replay repeated side effects: code=%s read=%d published=%d err=%v", replay, body.reads, published.Load(), err)
	}
	status, err := InitPresignUpload(closed, db, cfg, driver, "result.txt", 4, 1, "count")
	if err != nil || status.State != UploadReady || status.Code != code || status.ExpiredCount != 1 || !status.ExpiredAt.Equal(*original.ExpiredAt) {
		t.Fatalf("result changed after restart: %+v %v", status, err)
	}
	if err := CancelPresignUpload(closed, db, driver, init.UploadID); !errors.Is(err, ErrUploadCompleted) {
		t.Fatalf("cancel removed published data: %v", err)
	}
	if err := CleanupPresignUpload(ctx, db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	object, err := OpenDownload(ctx, driver, original, "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(object.Stream)
	object.Close()
	if err != nil || string(data) != "data" {
		t.Fatalf("replay or cleanup changed bytes: %q %v", data, err)
	}
	var records int64
	if err := db.Model(&model.FileCode{}).Count(&records).Error; err != nil || records != 1 {
		t.Fatal("replay duplicated share")
	}
	usage, err := GetStorageUsage(db, 0)
	if err != nil || usage.Used != 4 || usage.Reserved != 0 {
		t.Fatalf("result transferred capacity twice: %+v %v", usage, err)
	}
}

type unavailablePresignDelete struct {
	storage.Driver
	fail bool
}

func (d *unavailablePresignDelete) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	if d.fail {
		return errors.New("injected storage outage")
	}
	return d.Driver.DeleteFile(ctx, file)
}

func TestPresignCancelPersistsBeforeCleanup(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	driver := &unavailablePresignDelete{Driver: base, fail: true}
	ctx := uploadTestContext(t)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "cancel.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	if err := base.SaveFile(ctx, strings.NewReader("data"), session.SavePath, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if err := CancelPresignUpload(ctx, db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	status, err := GetPresignStatus(ctx, db, init.UploadID)
	if err != nil || status.State != UploadCancelled || !status.CleanupPending {
		t.Fatalf("cancellation lost: %+v %v", status, err)
	}
	usage, err := GetStorageUsage(db, 4)
	if err != nil || usage.Reserved != 4 {
		t.Fatal("uncleared bytes lost reservation")
	}
	body := &unreadPresignBody{}
	if _, err := CommitProxyUpload(ctx, db, cfg, driver, session, body, 4, "text/plain"); !errors.Is(err, ErrUploadCancelled) || body.reads != 0 {
		t.Fatalf("cancelled write: %v", err)
	}
	driver.fail = false
	if err := CleanupPresignUpload(context.Background(), db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	status, err = GetPresignStatus(ctx, db, init.UploadID)
	if err != nil || status.CleanupPending || status.State != UploadCancelled {
		t.Fatal("cleanup changed terminal result")
	}
	usage, err = GetStorageUsage(db, 4)
	if err != nil || usage.Reserved != 0 {
		t.Fatal("confirmed cleanup did not release reservation")
	}
}

func TestPresignCancellationBeforeInitAndExpiredResult(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	cancelled, err := CancelCurrentPresignUpload(ctx, db, driver)
	if err != nil || cancelled.State != UploadCancelled {
		t.Fatalf("unknown init not cancelled: %+v %v", cancelled, err)
	}
	if _, err := InitPresignUpload(ctx, db, cfg, driver, "late.txt", 4, 1, "day"); !errors.Is(err, ErrUploadCancelled) {
		t.Fatal("late init resurrected cancelled request")
	}
	status, err := LookupPresignUpload(ctx, db)
	if err != nil || status.UploadID != cancelled.UploadID {
		t.Fatal("cancelled init was not queryable")
	}
	if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", cancelled.UploadID).Update("retain_until", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := LookupPresignUpload(ctx, db); !errors.Is(err, ErrUploadExpired) {
		t.Fatalf("expired result replayed: %v", err)
	}
}

type presignChangeOnSave struct {
	storage.Driver
	change func()
}

func (d *presignChangeOnSave) SaveFile(ctx context.Context, r io.Reader, path, typ string) error {
	err := d.Driver.SaveFile(ctx, r, path, typ)
	d.change()
	return err
}

func TestPresignPublicationRechecksLivePolicy(t *testing.T) {
	for _, rule := range []string{"authorization", "type", "size", "quota", "expiry", "deadline"} {
		t.Run(rule, func(t *testing.T) {
			db, base, cfg := safeUploadFixture(t)
			ctx := WithUploadPolicy(uploadTestContext(t), func() (config.DynamicConfig, error) {
				if cfg.OpenUpload != 1 {
					return cfg, ErrUploadForbidden
				}
				return cfg, nil
			})
			init, err := InitPresignUpload(ctx, db, cfg, base, "policy.txt", 4, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
			if err != nil {
				t.Fatal(err)
			}
			driver := &presignChangeOnSave{Driver: base, change: func() {
				switch rule {
				case "authorization":
					cfg.OpenUpload = 0
				case "type":
					cfg.AllowedFileTypes = []string{".png"}
				case "size":
					cfg.UploadSize = 1
				case "quota":
					cfg.StorageLimit = 1
				case "expiry":
					cfg.MaxSaveSeconds = 60
				case "deadline":
					if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", init.UploadID).Update("idle_expires_at", time.Now().UTC()).Error; err != nil {
						t.Fatal(err)
					}
				}
			}}
			if _, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain"); err == nil {
				t.Fatal("published despite changed policy")
			}
			var files int64
			if err := db.Model(&model.FileCode{}).Count(&files).Error; err != nil || files != 0 {
				t.Fatal("policy denial created a share")
			}
			usage, err := GetStorageUsage(db, 0)
			if err != nil || usage.Reserved != 4 {
				t.Fatal("failed publication lost its retry/cleanup reservation")
			}
		})
	}
}

func TestPresignFailedCommitCanRetryWithoutAnotherReservation(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	driver := &unavailablePresignDelete{Driver: base, fail: true}
	ctx := uploadTestContext(t)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "retry.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TRIGGER reject_presign_publish BEFORE INSERT ON file_codes BEGIN SELECT RAISE(ABORT, 'injected failure'); END").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain"); err == nil {
		t.Fatal("commit failure ignored")
	}
	retry, err := InitPresignUpload(ctx, db, cfg, driver, "retry.txt", 4, 1, "day")
	if err != nil || retry.State != UploadVerifying || !retry.ExpiresAt.Equal(init.ExpiresAt) {
		t.Fatal("failed commit lost retry state or renewed deadline")
	}
	if err := db.Exec("DROP TRIGGER reject_presign_publish").Error; err != nil {
		t.Fatal(err)
	}
	driver.fail = false
	if _, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain"); err != nil {
		t.Fatal(err)
	}
	usage, err := GetStorageUsage(db, 0)
	if err != nil || usage.Used != 4 || usage.Reserved != 0 {
		t.Fatalf("retry accounted twice: %+v %v", usage, err)
	}
}

type heldPresignSave struct {
	storage.Driver
	started, release chan struct{}
}

func (d *heldPresignSave) SaveFile(ctx context.Context, r io.Reader, path, typ string) error {
	close(d.started)
	select {
	case <-d.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return d.Driver.SaveFile(ctx, r, path, typ)
}
func TestPresignPublicationAndCancellationChooseOneResult(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	driver := &heldPresignSave{Driver: base, started: make(chan struct{}), release: make(chan struct{})}
	init, err := InitPresignUpload(ctx, db, cfg, driver, "race.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var publication, cancellation error
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, publication = CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain")
	}()
	<-driver.started
	status, err := GetPresignStatus(ctx, db, init.UploadID)
	if err != nil || status.State != UploadVerifying {
		t.Fatal("verifying state was not durable")
	}
	wg.Add(1)
	go func() { defer wg.Done(); cancellation = CancelPresignUpload(ctx, db, driver, init.UploadID) }()
	close(driver.release)
	wg.Wait()
	publishedWon := publication == nil && errors.Is(cancellation, ErrUploadCompleted)
	cancelledWon := publication != nil && cancellation == nil
	if !publishedWon && !cancelledWon {
		t.Fatalf("race chose neither single outcome: publication=%v cancellation=%v", publication, cancellation)
	}
	var files int64
	if err := db.Model(&model.FileCode{}).Count(&files).Error; err != nil {
		t.Fatal(err)
	}
	if publishedWon && files != 1 {
		t.Fatalf("published winner left files=%d", files)
	}
	if cancelledWon && files != 0 {
		t.Fatalf("cancelled winner leaked files=%d", files)
	}
}

func TestCancelPresignUploadAbortsInFlightSaveFile(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	ctx := uploadTestContext(t)
	driver := &heldPresignSave{Driver: base, started: make(chan struct{}), release: make(chan struct{})}
	init, err := InitPresignUpload(ctx, db, cfg, driver, "slow.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	pubDone := make(chan error, 1)
	go func() {
		_, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain")
		pubDone <- err
	}()
	<-driver.started

	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- CancelPresignUpload(ctx, db, driver, init.UploadID)
	}()

	// CancelPresignUpload must NOT block waiting for driver.release (never closed).
	select {
	case err := <-cancelDone:
		if err != nil {
			t.Fatalf("CancelPresignUpload failed: %v", err)
		}
	case <-time.After(3 * time.Second):
		close(driver.release)
		t.Fatal("CancelPresignUpload blocked behind in-flight SaveFile")
	}

	select {
	case err := <-pubDone:
		if !errors.Is(err, ErrUploadCancelled) {
			t.Fatalf("expected ErrUploadCancelled from aborted CommitProxyUpload, got %v", err)
		}
	case <-time.After(3 * time.Second):
		close(driver.release)
		t.Fatal("CommitProxyUpload did not abort after CancelPresignUpload")
	}

	status, err := GetPresignStatus(ctx, db, init.UploadID)
	if err != nil || status.State != UploadCancelled || status.CleanupPending {
		t.Fatalf("unexpected post-cancel status: %+v err=%v", status, err)
	}
	var files int64
	if err := db.Model(&model.FileCode{}).Count(&files).Error; err != nil || files != 0 {
		t.Fatalf("aborted upload published files=%d err=%v", files, err)
	}
	usage, err := GetStorageUsage(db, 0)
	if err != nil || usage.Reserved != 0 {
		t.Fatalf("aborted upload leaked storage reservation: %+v err=%v", usage, err)
	}
}

func TestInitCollectionConcurrentMemberInitNoDeadlock(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.EnableChunk = 1
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)

	for iter := 0; iter < 15; iter++ {
		capA := fmt.Sprintf("v2.%013d.%064x", time.Now().UTC().UnixMilli(), iter*10+1)
		capB := fmt.Sprintf("v2.%013d.%064x", time.Now().UTC().UnixMilli(), iter*10+2)
		capCol1 := fmt.Sprintf("v2.%013d.%064x", time.Now().UTC().UnixMilli(), iter*10+3)
		capCol2 := fmt.Sprintf("v2.%013d.%064x", time.Now().UTC().UnixMilli(), iter*10+4)
		mgmt1 := fmt.Sprintf("m1.%064x", iter*10+5)
		mgmt2 := fmt.Sprintf("m1.%064x", iter*10+6)

		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(4)
		go func() {
			defer wg.Done()
			ctx := WithManagementCredential(WithUploadCredential(context.Background(), capCol1), mgmt1)
			_, _ = InitCollection(ctx, db, cfg, driver, CollectionInput{
				ExpireValue: 1, ExpireStyle: "day",
				Files: []CollectionFileInput{
					{Name: "a.txt", Size: 4, Fingerprint: "fp-a", Capability: capA},
					{Name: "b.txt", Size: 4, Fingerprint: "fp-b", Capability: capB},
				},
			})
		}()
		go func() {
			defer wg.Done()
			ctx := WithManagementCredential(WithUploadCredential(context.Background(), capCol2), mgmt2)
			_, _ = InitCollection(ctx, db, cfg, driver, CollectionInput{
				ExpireValue: 1, ExpireStyle: "day",
				Files: []CollectionFileInput{
					{Name: "b.txt", Size: 4, Fingerprint: "fp-b", Capability: capB},
					{Name: "a.txt", Size: 4, Fingerprint: "fp-a", Capability: capA},
				},
			})
		}()
		go func() {
			defer wg.Done()
			ctx := WithUploadCredential(context.Background(), capA)
			_, _ = InitChunkUpload(ctx, db, cfg, "a.txt", 4, DefaultChunkSize, "fp-a")
		}()
		go func() {
			defer wg.Done()
			ctx := WithUploadCredential(context.Background(), capB)
			_, _ = LookupChunkUpload(ctx, db)
		}()
		go func() {
			wg.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("AB-BA deadlock detected on iteration %d", iter)
		}
	}
}

type presignURLProbe struct {
	storage.Driver
	called bool
}

func (d *presignURLProbe) GeneratePresignedUploadURL(context.Context, string, time.Duration) (string, error) {
	d.called = true
	return "https://unrevocable.invalid", nil
}
func TestPresignNegotiationDoesNotIssueMutableDirectURL(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	driver := &presignURLProbe{Driver: base}
	ctx := uploadTestContext(t)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "safe.txt", 4, 1, "day")
	if err != nil || init.Mode != "proxy" || init.DirectUploadSupported || driver.called {
		t.Fatalf("unsafe direct contract: %+v %v", init, err)
	}
	if _, err := ConfirmDirectUpload(ctx, db, cfg, driver, &model.PresignUploadSession{UploadID: init.UploadID}); !errors.Is(err, ErrUploadDirectUnavailable) {
		t.Fatalf("direct confirm not rejected explicitly: %v", err)
	}
}

type stagedDriver struct {
	storage.Driver
	key string
}

func (d *stagedDriver) GeneratePresignedUploadURL(_ context.Context, key string, _ time.Duration) (string, error) {
	d.key = key
	return "https://bucket.invalid/" + key, nil
}
func TestStagedUploadIsImmutableAndValidated(t *testing.T) {
	db, base, cfg := safeUploadFixture(t)
	d := &stagedDriver{Driver: base}
	ctx := uploadTestContext(t)
	init, err := InitPresignUpload(ctx, db, cfg, d, "test.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	if err := OfferStagedUpload(ctx, db, d, init); err != nil {
		t.Fatal(err)
	}
	session := &model.PresignUploadSession{UploadID: init.UploadID}
	put := func(s string) {
		t.Helper()
		if err := d.SaveFile(ctx, strings.NewReader(s), d.key, "text/plain"); err != nil {
			t.Fatal(err)
		}
	}
	put("wrong size")
	if _, err := ConfirmDirectUpload(ctx, db, cfg, d, session); !errors.Is(err, ErrUploadSizeMismatch) {
		t.Fatal(err)
	}
	put("good")
	code, err := ConfirmDirectUpload(ctx, db, cfg, d, session)
	if err != nil {
		t.Fatal(err)
	}
	put("evil")
	var f model.FileCode
	if err := db.Where("code = ?", code).Take(&f).Error; err != nil {
		t.Fatal(err)
	}
	obj, err := d.GetFileResponse(ctx, storage.StoredFile{FilePath: f.FilePath, UUIDFileName: f.UUIDFileName})
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()
	data, err := io.ReadAll(obj.Stream)
	if err != nil || string(data) != "good" {
		t.Fatal(string(data), err)
	}
	if err := db.Model(&model.PresignUploadSession{}).Where("mode = ?", "staging").Update("expires_at", time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	if err := CleanupPresignUpload(ctx, db, d, "tmp-"+init.UploadID); err != nil {
		t.Fatal(err)
	}
	if exists, err := d.FileExists(ctx, d.key); exists || err != nil {
		t.Fatal(exists, err)
	}
}
