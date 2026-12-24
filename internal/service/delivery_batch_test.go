package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/model"
)

func batchInput(count int) DeliveryBatchInput {
	return DeliveryBatchInput{Key: fmt.Sprintf("b1.%d.%s", time.Now().UnixMilli(), strings.Repeat("a", 64)), Count: count, DeliveryInput: DeliveryInput{Remark: "prefix", ExpiresAt: time.Now().UTC().Add(time.Hour), MaxCount: 5}}
}

func TestDeliveryBatchAtomicReceiptReplayAndBounds(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	ctx := context.Background()
	input := batchInput(100)
	if err := db.Exec(`CREATE TRIGGER reject_batch_member BEFORE INSERT ON delivery_codes WHEN NEW.remark = 'prefix #2' BEGIN SELECT RAISE(ABORT,'injected create failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := CreateDeliveryBatch(ctx, db, input); err == nil {
		t.Fatal("ignored member failure")
	}
	var count int64
	for _, table := range []interface{}{&model.DeliveryCode{}, &model.DeliveryBatch{}} {
		if err := db.Model(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatal("partial batch survived")
		}
	}
	if err := db.Exec("DROP TRIGGER reject_batch_member").Error; err != nil {
		t.Fatal(err)
	}
	first, err := CreateDeliveryBatch(ctx, db, input)
	if err != nil || len(first.Items) != 100 {
		t.Fatalf("create %v", err)
	}
	var codes []model.DeliveryCode
	if err := db.Find(&codes).Error; err != nil {
		t.Fatal(err)
	}
	secrets := map[string]bool{}
	encoded, _ := json.Marshal(first)
	for _, code := range codes {
		if secrets[code.Secret] || len(code.Secret) != 43 || strings.Contains(string(encoded), code.Secret) {
			t.Fatal("non-independent or leaked secret")
		}
		secrets[code.Secret] = true
	}
	replay, err := CreateDeliveryBatch(ctx, db, input)
	if err != nil || len(replay.Items) != len(first.Items) {
		t.Fatal(err)
	}
	for i := range first.Items {
		if first.Items[i].ID != replay.Items[i].ID {
			t.Fatal("replay duplicated batch")
		}
	}
	changed := input
	changed.MaxCount++
	if _, err := CreateDeliveryBatch(ctx, db, changed); !errors.Is(err, ErrDeliveryBatchConflict) {
		t.Fatal("changed replay accepted")
	}
	for _, n := range []int{0, 101} {
		invalid := input
		invalid.Count = n
		if _, err := CreateDeliveryBatch(ctx, db, invalid); !errors.Is(err, ErrDeliveryInput) {
			t.Fatal("unbounded batch")
		}
	}
	// Expired result cannot be resurrected, even after its receipt is pruned.
	past := fmt.Sprintf("b1.%d.%s", time.Now().Add(-16*time.Minute).UnixMilli(), strings.Repeat("b", 64))
	key, _, _ := deliveryBatchKey(past)
	if err := db.Model(&model.DeliveryBatch{}).Where("1 = 1").Updates(map[string]interface{}{"key_hash": key, "retain_until": time.Now().Add(-time.Second)}).Error; err != nil {
		t.Fatal(err)
	}
	input.Key = past
	if _, err := CreateDeliveryBatch(ctx, db, input); !errors.Is(err, ErrDeliveryBatchExpired) {
		t.Fatal("expired receipt accepted")
	}
	if err := CleanupDeliveryBatches(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateDeliveryBatch(ctx, db, input); !errors.Is(err, ErrDeliveryBatchExpired) {
		t.Fatal("pruned receipt recreated batch")
	}
	if err := db.Model(&model.DeliveryCode{}).Count(&count).Error; err != nil || count != 100 {
		t.Fatal("receipt cleanup deleted codes")
	}
}

func TestDeliveryBatchConcurrentCreateAndExplicitPartialActions(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	ctx := context.Background()
	input := batchInput(2)
	results := make([]*DeliveryBatchResult, 2)
	var wait sync.WaitGroup
	start := make(chan struct{})
	for i := range results {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			<-start
			var err error
			results[i], err = CreateDeliveryBatch(ctx, db, input)
			if err != nil {
				t.Error(err)
			}
		}(i)
	}
	close(start)
	wait.Wait()
	if results[0] == nil || results[1] == nil || len(results[0].Items) != 2 || len(results[1].Items) != 2 {
		t.Fatal("concurrent creation failed")
	}
	if results[0].Items[0].ID != results[1].Items[0].ID {
		t.Fatal("concurrent replay duplicated batch")
	}
	a, b := results[0].Items[0].ID, results[0].Items[1].ID
	if _, err := ChangeDeliveryBatch(ctx, db, []uint{a, a}, "disable"); !errors.Is(err, ErrDeliveryInput) {
		t.Fatal("duplicate IDs accepted")
	}
	if _, err := ChangeDeliveryBatch(ctx, db, []uint{a}, "reset"); !errors.Is(err, ErrDeliveryInput) {
		t.Fatal("unsupported batch action")
	}
	actions, err := ChangeDeliveryBatch(ctx, db, []uint{a, 999999}, "archive")
	if err != nil || len(actions) != 2 || !actions[0].Success || actions[1].Success || actions[1].ErrorCode != "DELIVERY_NOT_FOUND" {
		t.Fatalf("partial result %+v %v", actions, err)
	}
	other, err := GetDeliveryCode(db, b)
	if err != nil || other.State != "active" {
		t.Fatal("unselected code changed")
	}
	actions, err = ChangeDeliveryBatch(ctx, db, []uint{a, b}, "disable")
	if err != nil || actions[0].Success || !actions[1].Success {
		t.Fatalf("archived handling %+v %v", actions, err)
	}
}

func TestDeliveryFiltersMatchStatusPrecedenceAndReservations(t *testing.T) {
	db, _, _ := safeUploadFixture(t)
	now := time.Now().UTC()
	future := now.Add(time.Hour)
	ids := map[string]uint{}
	for _, state := range []string{"active", "disabled", "expired", "consumed", "reserved", "archived"} {
		code := model.DeliveryCode{Secret: strings.Repeat(state[:1], 42) + state, Remark: "literal%_ " + state, MaxCount: 1, Enabled: true, AuthVersion: 1, ExpiresAt: future}
		switch state {
		case "disabled":
			code.Enabled = false
			code.ExpiresAt = now.Add(-time.Hour)
			code.UsedCount = 1
		case "expired":
			code.ExpiresAt = now.Add(-time.Hour)
			code.UsedCount = 1
		case "consumed":
			code.UsedCount = 1
		case "archived":
			code.ArchivedAt = &now
			code.Enabled = false
			code.ExpiresAt = now.Add(-time.Hour)
		}
		if err := db.Create(&code).Error; err != nil {
			t.Fatal(err)
		}
		ids[state] = code.ID
		if state == "reserved" {
			if err := db.Create(&model.StorageReservation{Token: "held", DeliveryID: &code.ID, DeliveryVersion: 1, DeliveryActive: true, DeliveryDeadline: &future, ExpiresAt: future}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, state := range []string{"active", "disabled", "expired", "exhausted", "archived"} {
		expected := int64(1)
		if state == "exhausted" {
			expected = 2
		}
		list, err := ListDeliveryCodes(db, 1, 1, false, DeliveryFilter{Keyword: "%_", State: state})
		if err != nil || list.Total != expected || len(list.Items) != 1 || list.Items[0].State != state {
			t.Fatalf("filter %s %+v %v", state, list, err)
		}
		if state == "exhausted" {
			next, err := ListDeliveryCodes(db, 2, 1, false, DeliveryFilter{Keyword: "%_", State: state})
			if err != nil || len(next.Items) != 1 || next.Items[0].ID == list.Items[0].ID || list.Items[0].Exhaustion != "reserved" || next.Items[0].Exhaustion != "consumed" {
				t.Fatal("reservation state or page mismatch")
			}
		}
	}
	list, err := ListDeliveryCodes(db, 1, 100, false, DeliveryFilter{Keyword: "missing%"})
	if err != nil || list.Total != 0 {
		t.Fatal("wildcard search widened results")
	}
	list, err = ListDeliveryCodes(db, 1, 100, false, DeliveryFilter{Keyword: "  "})
	if err != nil || list.Total != 5 {
		t.Fatal("empty search lost current rows")
	}
	if _, err := ListDeliveryCodes(db, 1, 20, false, DeliveryFilter{State: "invalid"}); err == nil {
		t.Fatal("invalid state accepted")
	}
	if err := db.Model(&model.StorageReservation{}).Where("token = ?", "held").Update("expires_at", now.Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	list, err = ListDeliveryCodes(db, 1, 20, false, DeliveryFilter{State: "active"})
	if err != nil || list.Total != 2 {
		t.Fatal("expired reservation still occupies a slot")
	}
}
