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

func deliveryFilePolicyFixture(t *testing.T) (*gorm.DB, storage.Driver, config.DynamicConfig) {
	t.Helper()
	db, driver, cfg := safeUploadFixture(t)
	cfg.JWTSecret = "delivery-file-policy-test-secret"
	return db, driver, cfg
}

func editDeliveryRules(t *testing.T, db *gorm.DB, cfg config.DynamicConfig, code *DeliverySummary, maximum int64, rules ...string) {
	t.Helper()
	if _, err := UpdateDeliveryCode(db, code.ID, DeliveryInput{Remark: code.Remark, ExpiresAt: code.ExpiresAt, MaxCount: code.MaxCount, MaxFileSize: maximum, AllowedFileTypes: rules}, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryFilePolicyInputAndInitialization(t *testing.T) {
	db, driver, cfg := deliveryFilePolicyFixture(t)
	cfg.UploadSize = 16
	for _, input := range []DeliveryInput{
		{MaxFileSize: -1}, {MaxFileSize: 17}, {AllowedFileTypes: []string{""}}, {AllowedFileTypes: []string{"image/[abc]"}}, {AllowedFileTypes: []string{".txt;exe"}}, {AllowedFileTypes: make([]string, 65)},
	} {
		input.MaxCount, input.ExpiresAt = 1, time.Now().Add(time.Hour)
		if _, err := CreateDeliveryCode(db, input, cfg); !errors.Is(err, ErrDeliveryFilePolicyInput) {
			t.Fatalf("invalid policy accepted: %v", err)
		}
	}
	code, _, auth := deliveryFixture(t, db, cfg, 10)
	editDeliveryRules(t, db, cfg, code, 8, " TXT ", ".txt", "text/plain")
	summary, err := GetDeliveryCode(db, code.ID)
	if err != nil || strings.Join(summary.AllowedFileTypes, ",") != ".txt,text/plain" {
		t.Fatalf("canonical rules: %+v %v", summary, err)
	}
	for _, kind := range []string{"chunk", "proxy"} {
		for _, item := range []struct {
			name string
			size int64
			ok   bool
		}{{"one.txt", 8, true}, {"large.txt", 9, false}, {"image.png", 8, false}} {
			ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
			if kind == "chunk" {
				_, err = InitChunkUpload(ctx, db, cfg, item.name, item.size, 8, "fingerprint")
			} else {
				_, err = InitPresignUpload(ctx, db, cfg, driver, item.name, item.size, 1, "day")
			}
			if item.ok && err != nil || !item.ok && !errors.Is(err, ErrDeliveryFilePolicy) {
				t.Fatalf("%s %s: %v", kind, item.name, err)
			}
		}
	}
	cfg.AllowedFileTypes = []string{"image/*"}
	if _, err = InitPresignUpload(WithDeliveryAuthorization(uploadTestContext(t), auth), db, cfg, driver, "one.txt", 8, 1, "day"); err == nil {
		t.Fatal("per-code rule widened global rule")
	}
	editDeliveryRules(t, db, cfg, code, 8, "image/*")
	ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "one.png", 8, 1, "day")
	if err != nil {
		t.Fatal("MIME-only initialization", err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("\x89PNG\r\n\x1a\n"), 8, "image/png"); err != nil {
		t.Fatal("MIME-only publication", err)
	}
}

func TestDeliveryFilePolicyRelaxationKeepsOriginalMagicRules(t *testing.T) {
	for _, source := range []string{"global", "delivery"} {
		t.Run(source, func(t *testing.T) {
			db, driver, cfg := deliveryFilePolicyFixture(t)
			code, _, auth := deliveryFixture(t, db, cfg, 4)
			if source == "global" {
				cfg.AllowedFileTypes = []string{".txt"}
			} else {
				editDeliveryRules(t, db, cfg, code, 0, ".txt")
			}
			ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
			init, err := InitPresignUpload(ctx, db, cfg, driver, "disguised.txt", 4, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			cfg.AllowedFileTypes = nil
			editDeliveryRules(t, db, cfg, code, 0)
			session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("MZxx"), 4, "text/plain"); !errors.Is(err, ErrDeliveryFilePolicy) {
				t.Fatalf("old rule lost: %v", err)
			}
			if err := CancelPresignUpload(ctx, db, driver, init.UploadID); err != nil {
				t.Fatal(err)
			}
			// The same body can use a fresh session under the now-permissive policy.
			fresh := WithDeliveryAuthorization(uploadTestContext(t), auth)
			next, err := InitPresignUpload(fresh, db, cfg, driver, "disguised.txt", 4, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			session, err = GetValidPresignSession(fresh, db, next.UploadID, "proxy")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = CommitProxyUpload(fresh, db, cfg, driver, session, strings.NewReader("MZxx"), 4, "text/plain"); err != nil {
				t.Fatal("fresh current policy", err)
			}
		})
	}
}

type policyChangeOnChunk struct {
	storage.Driver
	change func()
}

func (d *policyChangeOnChunk) SaveChunk(ctx context.Context, id string, index int, data []byte, hash, path string) error {
	err := d.Driver.SaveChunk(ctx, id, index, data, hash, path)
	d.change()
	return err
}

func TestDeliveryFilePolicyChunkWriteConfirmationAndLegacyCancel(t *testing.T) {
	for _, change := range []string{"size", "type", "legacy"} {
		t.Run(change, func(t *testing.T) {
			db, base, cfg := deliveryFilePolicyFixture(t)
			code, _, auth := deliveryFixture(t, db, cfg, 2)
			ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
			init, err := InitChunkUpload(ctx, db, cfg, "one.txt", 4, 4, "x")
			if err != nil {
				t.Fatal(err)
			}
			driver := &policyChangeOnChunk{Driver: base, change: func() {
				if change == "size" {
					editDeliveryRules(t, db, cfg, code, 3)
				}
				if change == "type" {
					editDeliveryRules(t, db, cfg, code, 0, ".png")
				}
				if change == "legacy" {
					if err := db.Model(&model.UploadSession{}).Where("upload_id = ?", init.UploadID).Update("file_policy_snapshot", "").Error; err != nil {
						t.Fatal(err)
					}
				}
			}}
			_, _, err = UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("data"))
			if !errors.Is(err, ErrDeliveryFilePolicy) {
				t.Fatalf("confirmation ignored %s: %v", change, err)
			}
			status, err := GetUploadStatus(ctx, db, init.UploadID)
			if err != nil || status.State != UploadUploading {
				t.Fatalf("status inaccessible: %+v %v", status, err)
			}
			if err := CancelUpload(ctx, db, base, init.UploadID); err != nil {
				t.Fatal(err)
			}
			usage, err := GetStorageUsage(db, 0)
			summary, e := GetDeliveryCode(db, code.ID)
			if err != nil || e != nil || usage.Reserved != 0 || summary.ReservedCount != 0 || summary.UsedCount != 0 {
				t.Fatal("denied upload did not cleanly release reservations")
			}
		})
	}
}

func TestDeliveryFilePolicyProxyChangesAndReadyReplay(t *testing.T) {
	for _, change := range []string{"size", "type", "commit-config", "actual-size"} {
		t.Run(change, func(t *testing.T) {
			db, base, cfg := deliveryFilePolicyFixture(t)
			code, _, auth := deliveryFixture(t, db, cfg, 3)
			ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
			init, err := InitPresignUpload(ctx, db, cfg, base, "one.txt", 4, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
			if err != nil {
				t.Fatal(err)
			}
			driver := &presignChangeOnSave{Driver: base, change: func() {
				if change == "size" {
					editDeliveryRules(t, db, cfg, code, 3)
				}
				if change == "type" {
					editDeliveryRules(t, db, cfg, code, 0, ".png")
				}
			}}
			body := "data"
			if change == "actual-size" {
				body = "longer"
			}
			if change == "commit-config" {
				ctx = WithUploadCommitPolicy(ctx, func(action func(config.DynamicConfig) error) error {
					latest := cfg.Clone()
					latest.UploadSize = 3
					return action(latest)
				})
			}
			if _, err = CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader(body), 4, "text/plain"); err == nil {
				t.Fatal("published after policy changed")
			}
			var files int64
			if err := db.Model(&model.FileCode{}).Count(&files).Error; err != nil || files != 0 {
				t.Fatal("failed publication committed file")
			}
			summary, err := GetDeliveryCode(db, code.ID)
			if err != nil || summary.UsedCount != 0 || summary.ReservedCount != 1 {
				t.Fatal("failed publication consumed delivery")
			}
			if err := CancelPresignUpload(ctx, db, base, init.UploadID); err != nil {
				t.Fatal(err)
			}
		})
	}
	db, driver, cfg := deliveryFilePolicyFixture(t)
	code, _, auth := deliveryFixture(t, db, cfg, 2)
	ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	init, err := InitPresignUpload(ctx, db, cfg, driver, "one.txt", 4, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	result, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	editDeliveryRules(t, db, cfg, code, 1, ".png")
	replay, err := CommitProxyUpload(ctx, db, cfg, driver, session, nil, 4, "text/plain")
	if err != nil || replay != result {
		t.Fatalf("ready result was retroactively denied: %v", err)
	}
}

func TestDeliveryFilePolicyStagedCollectionRechecksDetectedType(t *testing.T) {
	for _, kind := range []string{"chunk", "proxy"} {
		for _, change := range []string{"delivery", "global", "legacy", "allow"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				db, driver, cfg := deliveryFilePolicyFixture(t)
				if kind == "proxy" {
					cfg.EnableChunk = 0
				}
				code, _, auth := deliveryFixture(t, db, cfg, 3)
				ctx := WithManagementCredential(WithDeliveryAuthorization(uploadTestContext(t), auth), "m1."+strings.Repeat("d", 64))
				input := CollectionInput{ExpireValue: 1, ExpireStyle: "day"}
				children := []context.Context{}
				for _, name := range []string{"one%20file.txt", "two+file.txt"} {
					child := WithDeliveryAuthorization(uploadTestContext(t), auth)
					raw := child.Value(uploadCredentialKey{}).(string)
					children = append(children, child)
					input.Files = append(input.Files, CollectionFileInput{Name: name, Size: 4, Capability: raw})
				}
				result, err := InitCollection(ctx, db, cfg, driver, input)
				if err != nil {
					t.Fatal(err)
				}
				for i, member := range result.Members {
					if kind == "chunk" {
						if _, _, err := UploadChunk(children[i], db, cfg, driver, member.UploadID, 0, strings.NewReader("MZxx")); err != nil {
							t.Fatal(err)
						}
						if _, _, err := CompleteChunkUpload(children[i], db, cfg, driver, member.UploadID, 1, "day"); err != nil {
							t.Fatal(err)
						}
					} else {
						session, err := GetValidPresignSession(children[i], db, member.UploadID, "proxy")
						if err != nil {
							t.Fatal(err)
						}
						if _, err := CommitProxyUpload(children[i], db, cfg, driver, session, strings.NewReader("MZxx"), 4, "text/plain"); err != nil {
							t.Fatal(err)
						}
					}
				}
				if change == "delivery" {
					editDeliveryRules(t, db, cfg, code, 0, ".txt")
				}
				if change == "global" {
					cfg.AllowedFileTypes = []string{".txt"}
				}
				if change == "legacy" {
					if err := db.Model(&model.UploadSession{}).Where("collection_id = ?", result.ID).Update("file_policy_snapshot", "").Error; err != nil {
						t.Fatal(err)
					}
				}
				_, err = PublishCollection(ctx, db, cfg)
				if change == "allow" {
					if err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, ErrDeliveryFilePolicy) {
					t.Fatalf("published disallowed detected contents: %v", err)
				}
				summary, err := GetDeliveryCode(db, code.ID)
				if err != nil {
					t.Fatal(err)
				}
				if change == "allow" && summary.UsedCount != 2 || change != "allow" && summary.UsedCount != 0 {
					t.Fatal("parent publication did not remain atomic")
				}
			})
		}
	}
}

func TestDeliveryBatchFileRulesCanonicalReplayAfterTightening(t *testing.T) {
	db, _, cfg := deliveryFilePolicyFixture(t)
	cfg.UploadSize = 100
	input := batchInput(2)
	input.MaxFileSize, input.AllowedFileTypes = 80, []string{"TXT", ".txt"}
	first, err := CreateDeliveryBatch(context.Background(), db, input, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range first.Items {
		if item.MaxFileSize != 80 || strings.Join(item.AllowedFileTypes, ",") != ".txt" {
			t.Fatal("batch dropped file rules")
		}
	}
	cfg.UploadSize = 20
	input.AllowedFileTypes = []string{".txt"}
	replay, err := CreateDeliveryBatch(context.Background(), db, input, cfg)
	if err != nil || replay.Items[0].ID != first.Items[0].ID {
		t.Fatalf("replay rejected by new global policy: %v", err)
	}
	input.MaxFileSize = 10
	if _, err := CreateDeliveryBatch(context.Background(), db, input, cfg); !errors.Is(err, ErrDeliveryBatchConflict) {
		t.Fatal("rule edit did not change batch identity", err)
	}
	input.Key = strings.Replace(input.Key, strings.Repeat("a", 64), strings.Repeat("b", 64), 1)
	input.MaxFileSize = 80
	if _, err := CreateDeliveryBatch(context.Background(), db, input, cfg); !errors.Is(err, ErrDeliveryFilePolicyInput) {
		t.Fatal("fresh creation ignored global bound", err)
	}
}

func TestDeliveryFilePolicyPublicationRace(t *testing.T) {
	for _, target := range []string{"code", "config"} {
		t.Run(target, func(t *testing.T) {
			db, driver, cfg := deliveryFilePolicyFixture(t)
			manager := config.NewConfigManager(&cfg)
			code, _, auth := deliveryFixture(t, db, cfg, 10)
			for range 6 {
				editDeliveryRules(t, db, cfg, code, 0)
				if _, err := manager.Update(map[string]interface{}{"upload_size": cfg.UploadSize}); err != nil {
					t.Fatal(err)
				}
				ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
				ctx = WithUploadPolicy(ctx, func() (config.DynamicConfig, error) { return manager.Get(), nil })
				ctx = WithUploadCommitPolicy(ctx, manager.WithSnapshot)
				init, err := InitPresignUpload(ctx, db, cfg, driver, "race.txt", 4, 1, "day")
				if err != nil {
					t.Fatal(err)
				}
				session, err := GetValidPresignSession(ctx, db, init.UploadID, "proxy")
				if err != nil {
					t.Fatal(err)
				}
				start := make(chan struct{})
				result := make(chan error, 1)
				edited := make(chan error, 1)
				go func() {
					<-start
					_, err := CommitProxyUpload(ctx, db, cfg, driver, session, strings.NewReader("data"), 4, "text/plain")
					result <- err
				}()
				go func() {
					<-start
					var err error
					if target == "code" {
						_, err = UpdateDeliveryCode(db, code.ID, DeliveryInput{Remark: code.Remark, ExpiresAt: code.ExpiresAt, MaxCount: code.MaxCount, MaxFileSize: 1}, cfg)
					} else {
						_, err = manager.Update(map[string]interface{}{"upload_size": int64(1)})
					}
					edited <- err
				}()
				close(start)
				published, changed := <-result, <-edited
				if changed != nil {
					t.Fatal(changed)
				}
				if published != nil && !errors.Is(published, ErrDeliveryFilePolicy) && !errors.Is(published, ErrUploadSizePolicy) {
					t.Fatal(published)
				}
				var files int64
				if err := db.Model(&model.FileCode{}).Where("upload_id = ?", init.UploadID).Count(&files).Error; err != nil {
					t.Fatal(err)
				}
				if published == nil && files != 1 || published != nil && files != 0 {
					t.Fatal("publication result does not match committed file")
				}
				if published != nil {
					if err := CancelPresignUpload(ctx, db, driver, init.UploadID); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestDeliveryFilePolicyLaterChunksRecheckFirstChunkEvidence(t *testing.T) {
	db, driver, cfg := deliveryFilePolicyFixture(t)
	code, _, auth := deliveryFixture(t, db, cfg, 2)
	ctx := WithDeliveryAuthorization(uploadTestContext(t), auth)
	init, err := InitChunkUpload(ctx, db, cfg, "disguised.txt", 8, 4, "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 0, strings.NewReader("MZxx")); err != nil {
		t.Fatal(err)
	}
	editDeliveryRules(t, db, cfg, code, 0, ".txt")
	if _, _, err := UploadChunk(ctx, db, cfg, driver, init.UploadID, 1, strings.NewReader("data")); !errors.Is(err, ErrDeliveryFilePolicy) {
		t.Fatal("later chunk ignored detected first-chunk type", err)
	}
	if err := CancelUpload(ctx, db, driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
}
