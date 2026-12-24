package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
)

func TestShareAdjustmentRacesAdministratorAndRevocation(t *testing.T) {
	for _, action := range []string{"tighten", "revoke", "disable"} {
		t.Run(action, func(t *testing.T) {
			db, driver, cfg := safeUploadFixture(t)
			cfg.ShareAdjustmentEnabled = 1
			manager := config.NewConfigManager(&cfg)
			key := "m1." + strings.Repeat("a", 64)
			ctx := WithManagementCredential(uploadTestContext(t), key)
			code, err := CreateTextShare(ctx, db, cfg, "race", 2, "day")
			if err != nil {
				t.Fatal(err)
			}
			file, err := GetCodeFileByCode(db, code, true)
			if err != nil {
				t.Fatal(err)
			}
			later := file.CreatedAt.Add(3 * 24 * time.Hour)
			tighter := file.CreatedAt.Add(time.Hour).Format(time.RFC3339Nano)
			start := make(chan struct{})
			var wait sync.WaitGroup
			wait.Add(2)
			go func() {
				defer wait.Done()
				<-start
				_, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &later})
				if err != nil && !errors.Is(err, ErrShareAdjustment) {
					t.Error(err)
				}
			}()
			go func() {
				defer wait.Done()
				<-start
				var err error
				switch action {
				case "tighten":
					err = UpdateFile(db, file.ID, nil, nil, nil, &tighter, nil)
				case "revoke":
					_, err = RevokeManagedShare(ctx, db, driver, key)
				case "disable":
					_, err = manager.Update(map[string]interface{}{"share_adjustment_enabled": 0})
				}
				if err != nil {
					t.Error(err)
				}
			}()
			close(start)
			wait.Wait()
			if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &later}); !errors.Is(err, ErrShareAdjustment) {
				t.Fatalf("undid restriction: %v", err)
			}
			result, err := ManagedShare(db, key, manager.Get())
			if err != nil {
				t.Fatal(err)
			}
			if action == "tighten" && (result.ExpiredAt == nil || result.ExpiredAt.Format(time.RFC3339Nano) != tighter) {
				t.Fatal("lost admin deadline")
			}
			if action == "revoke" && result.State != "revoked" {
				t.Fatal("revived revoked share")
			}
		})
	}
}

func TestShareAdjustmentTimeAnchorAndOldClaims(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	manager := config.NewConfigManager(&cfg)
	key := "m1." + strings.Repeat("a", 64)
	ctx := WithManagementCredential(uploadTestContext(t), key)
	code, err := CreateTextShare(ctx, db, cfg, "hello", 1, "hour")
	if err != nil {
		t.Fatal(err)
	}
	file, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatal(err)
	}
	target := file.CreatedAt.Add(2 * time.Hour)
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &target}); !errors.Is(err, ErrShareAdjustment) {
		t.Fatalf("default enabled: %v", err)
	}
	if _, err := manager.Update(map[string]interface{}{"share_adjustment_enabled": 1}); err != nil {
		t.Fatal(err)
	}
	claim, err := CreateDownloadClaim(ctx, db, code, "")
	if err != nil {
		t.Fatal(err)
	}
	read, err := OpenClaimDownload(ctx, db, driver, code, claim.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &target})
		if err != nil || !result.ExpiredAt.Equal(target) || result.UsedCount != 1 {
			t.Fatalf("adjust: %+v %v", result, err)
		}
	}
	again, err := GetDownloadClaim(ctx, db, code, claim.Token)
	if err != nil || !again.Claim.ExpiresAt.Equal(claim.Claim.ExpiresAt) {
		t.Fatalf("claim extended: %+v %v", again, err)
	}
	tooLate := file.CreatedAt.Add(7*24*time.Hour + time.Second)
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &tooLate}); !errors.Is(err, ErrShareAdjustment) {
		t.Fatal("ignored publication anchor")
	}
	shorter := time.Now().UTC().Add(10 * time.Minute)
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &shorter}); err != nil {
		t.Fatal(err)
	}
	if read.Context.Err() != nil {
		t.Fatal("shortening revoked active transfer")
	}
	// A sender's own shortening is not misclassified as an administrator cap.
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{ExpiredAt: &target}); err != nil {
		t.Fatal(err)
	}
	other := "m1." + strings.Repeat("b", 64)
	if _, err := AdjustManagedShare(ctx, db, manager, other, ShareAdjustmentInput{ExpiredAt: &target}); !errors.Is(err, ErrManagementCredential) {
		t.Fatal("foreign management accepted")
	}
}

func TestShareAdjustmentCountsReplayAndTerminalStates(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.ShareAdjustmentEnabled = 1
	cfg.ShareAdjustmentMaxTotal = 10
	manager := config.NewConfigManager(&cfg)
	key := "m1." + strings.Repeat("c", 64)
	ctx := WithManagementCredential(uploadTestContext(t), key)
	code, err := CreateTextShare(ctx, db, cfg, "hello", 3, "count")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := CreateDownloadClaim(ctx, db, code, "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := claim.File.ExpiredAt
	total := 5
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total}); err != nil {
		t.Fatal(err)
	}
	read, err := OpenClaimDownload(ctx, db, driver, code, claim.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	result, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total})
	if err != nil || result.UsedCount != 1 || result.ExpiredCount != 4 || !result.ExpiredAt.Equal(*deadline) {
		t.Fatalf("replay refilled count: %+v %v", result, err)
	}
	total = 11
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total}); !errors.Is(err, ErrShareAdjustment) {
		t.Fatal("unbounded count")
	}
	total = 0
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total}); !errors.Is(err, ErrShareAdjustment) {
		t.Fatal("erased used claims")
	}
	total = 1
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total}); err != nil {
		t.Fatal(err)
	}
	if _, err := GetDownloadClaim(ctx, db, code, claim.Token); err != nil {
		t.Fatal("lost activated claim", err)
	}
	total = 5
	if _, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total}); !errors.Is(err, ErrShareAdjustment) {
		t.Fatal("revived exhausted share")
	}
}

func TestShareAdjustmentAdministratorRestrictionsAndModes(t *testing.T) {
	for _, action := range []string{"single-time", "batch-count", "policy-count", "mode"} {
		t.Run(action, func(t *testing.T) {
			db, _, cfg := safeUploadFixture(t)
			cfg.ShareAdjustmentEnabled = 1
			manager := config.NewConfigManager(&cfg)
			key := "m1." + strings.Repeat("d", 64)
			ctx := WithManagementCredential(uploadTestContext(t), key)
			style := "day"
			amount := 2
			if strings.Contains(action, "count") {
				style = "count"
				amount = 8
			}
			code, err := CreateTextShare(ctx, db, cfg, "admin priority", amount, style)
			if err != nil {
				t.Fatal(err)
			}
			file, err := GetCodeFileByCode(db, code, true)
			if err != nil {
				t.Fatal(err)
			}
			later := file.CreatedAt.Add(3 * 24 * time.Hour)
			total := 9
			input := ShareAdjustmentInput{ExpiredAt: &later}
			switch action {
			case "single-time":
				deadline := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
				if err := UpdateFile(db, file.ID, nil, nil, nil, &deadline, nil); err != nil {
					t.Fatal(err)
				}
			case "batch-count", "policy-count":
				limit := 3
				input = ShareAdjustmentInput{TotalCount: &total}
				if action == "batch-count" {
					_, err = BatchUpdateFiles(db, []uint{file.ID}, nil, &limit, false)
				} else {
					_, err = ApplyFilePolicyAction(db, file.ID, "reset_download_limit", &limit)
				}
				if err != nil {
					t.Fatal(err)
				}
			case "mode":
				if _, err = ApplyFilePolicyAction(db, file.ID, "make_permanent", nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := AdjustManagedShare(ctx, db, manager, key, input); !errors.Is(err, ErrShareAdjustment) {
				t.Fatalf("overrode admin restriction: %v", err)
			}
			if _, err := manager.Update(map[string]interface{}{"share_adjustment_enabled": 0}); err != nil {
				t.Fatal(err)
			}
			if _, err := AdjustManagedShare(ctx, db, manager, key, input); !errors.Is(err, ErrShareAdjustment) {
				t.Fatal("ignored disabled policy")
			}
		})
	}
}

func TestShareAdjustmentCannotReviveOrChangeExcludedObjects(t *testing.T) {
	for _, kind := range []string{"expired", "revoked", "permanent", "nas", "collection"} {
		t.Run(kind, func(t *testing.T) {
			db, _, cfg := safeUploadFixture(t)
			cfg.ShareAdjustmentEnabled = 1
			key := "m1." + strings.Repeat("e", 64)
			ctx := WithManagementCredential(uploadTestContext(t), key)
			style := "day"
			if kind == "permanent" {
				style = "forever"
			}
			code, err := CreateTextShare(ctx, db, cfg, "original", 1, style)
			if err != nil {
				t.Fatal(err)
			}
			file, err := GetCodeFileByCode(db, code, true)
			if err != nil {
				t.Fatal(err)
			}
			updates := map[string]interface{}{}
			switch kind {
			case "expired":
				updates["expired_at"] = time.Now().Add(-time.Minute)
			case "revoked":
				updates["revoked_at"] = time.Now()
			case "nas":
				updates["file_path"] = LocalRefMarker
			case "collection":
				updates["collection_id"] = "not-a-single-share"
			}
			if len(updates) > 0 {
				if err := db.Model(file).Updates(updates).Error; err != nil {
					t.Fatal(err)
				}
			}
			target := time.Now().Add(time.Hour)
			if _, err := AdjustManagedShare(ctx, db, config.NewConfigManager(&cfg), key, ShareAdjustmentInput{ExpiredAt: &target}); !errors.Is(err, ErrShareAdjustment) {
				t.Fatalf("adjusted excluded share: %v", err)
			}
		})
	}
}

func TestShareAdjustmentRaceWithLastActivationAndCleanup(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	cfg.ShareAdjustmentEnabled = 1
	key := "m1." + strings.Repeat("f", 64)
	ctx := WithManagementCredential(uploadTestContext(t), key)
	code, err := CreateTextShare(ctx, db, cfg, "race", 1, "count")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := CreateDownloadClaim(ctx, db, code, "")
	if err != nil {
		t.Fatal(err)
	}
	read, err := OpenClaimDownload(ctx, db, driver, code, claim.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	var wait sync.WaitGroup
	wait.Add(3)
	start := make(chan struct{})
	manager := config.NewConfigManager(&cfg)
	go func() {
		defer wait.Done()
		<-start
		total := 5
		_, err := AdjustManagedShare(ctx, db, manager, key, ShareAdjustmentInput{TotalCount: &total})
		if err != nil && !errors.Is(err, ErrShareAdjustment) {
			t.Error(err)
		}
	}()
	go func() {
		defer wait.Done()
		<-start
		if err := read.Activate(); err != nil {
			t.Error(err)
		}
	}()
	go func() {
		defer wait.Done()
		<-start
		if err := CleanupExpiredFile(context.Background(), db, driver, claim.File.ID); err != nil && !errors.Is(err, ErrDownloadBusy) {
			t.Error(err)
		}
	}()
	close(start)
	wait.Wait()
	var file model.FileCode
	if err := db.First(&file, claim.File.ID).Error; err != nil || file.UsedCount != 1 || (file.ExpiredCount != 0 && file.ExpiredCount != 4) {
		t.Fatalf("nonserializable outcome: %+v %v", file, err)
	}
}
