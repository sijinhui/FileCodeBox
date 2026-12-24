package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/model"
)

func TestShareEventsClaimReplayAndLinkBoundary(t *testing.T) {
	f := newClaimFixture(t)
	access := f.claim(t)
	for range 2 {
		read := f.open(t, access)
		if err := read.Activate(); err != nil {
			t.Fatal(err)
		}
		observation := read.TransferObservation("file", true)
		observation.Start(206)
		observation.Start(206)
		observation.Finish(4, true)
		read.Close()
	}
	f.usage(t, 1, 0)
	page, err := AdminShareEvents(f.db, f.file.ID, "", 0)
	if err != nil || len(page.Events) != 5 {
		t.Fatalf("events: %+v %v", page, err)
	}
	if page.Events[4].Kind != "claim_activated" || page.Events[0].Kind != "transfer_completed" || page.Events[0].BytesSent != 4 || !page.Events[0].Range || page.Events[0].RequestID != page.Events[1].RequestID || page.Events[0].RequestID == page.Events[2].RequestID {
		t.Fatalf("wrong transfer correlation: %+v", page.Events)
	}
	encoded, _ := json.Marshal(page)
	if strings.Contains(string(encoded), access.Token) || strings.Contains(string(encoded), "subject") {
		t.Fatal("exposed private token or subject")
	}
	for _, success := range []bool{false, true} {
		observation := newTransferObservation(f.db, model.ShareEvent{Subject: eventSubject(&f.file), FileID: f.file.ID, Mode: "link"})
		observation.Start(200)
		observation.Finish(80, success)
	}
	page, err = AdminShareEvents(f.db, f.file.ID, "", 0)
	if err != nil || len(page.Events) != 6 || page.Events[0].Kind != "link_delivered" {
		t.Fatalf("cloud transfer invented: %+v %v", page, err)
	}
}

func TestShareEventsWriteFailureDoesNotUndoActivation(t *testing.T) {
	f := newClaimFixture(t)
	if err := f.db.Exec(`CREATE TRIGGER reject_event BEFORE INSERT ON share_events BEGIN SELECT RAISE(ABORT,'injected event failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	read := f.open(t, f.claim(t))
	if err := read.Activate(); err != nil {
		t.Fatal(err)
	}
	observation := read.TransferObservation("file", false)
	observation.Start(200)
	observation.Finish(10, true)
	f.usage(t, 1, 0)
	page, err := AdminShareEvents(f.db, f.file.ID, "", 0)
	if err != nil || len(page.Events) != 0 {
		t.Fatal("event failure changed outcome")
	}
}

func TestShareEventsBoundedRetentionPaginationAndAuthority(t *testing.T) {
	db, _, cfg := safeUploadFixture(t)
	key := "m1." + strings.Repeat("f", 64)
	ctx := WithManagementCredential(uploadTestContext(t), key)
	code, err := CreateTextShare(ctx, db, cfg, "hello", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	file, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatal(err)
	}
	subject := eventSubject(file)
	now := time.Now().UTC()
	events := make([]model.ShareEvent, 0, MaxShareEvents+MaxSubjectEvents+3)
	for i := 0; i < MaxSubjectEvents+2; i++ {
		events = append(events, model.ShareEvent{Subject: subject, FileID: file.ID, Kind: "claim_activated", CreatedAt: now})
	}
	for i := 0; i < MaxShareEvents; i++ {
		events = append(events, model.ShareEvent{Subject: fmt.Sprintf("f:other%d", i), Kind: "claim_activated", CreatedAt: now})
	}
	events = append(events, model.ShareEvent{Subject: "f:expired", Kind: "claim_activated", CreatedAt: now.Add(-ShareEventRetention - time.Hour)})
	if err := db.CreateInBatches(events, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := recordShareEvent(db, model.ShareEvent{Subject: subject, FileID: file.ID, Kind: "claim_activated"}); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.ShareEvent{}).Count(&count).Error; err != nil || count != MaxShareEvents {
		t.Fatalf("global bound %d %v", count, err)
	}
	if err := db.Model(&model.ShareEvent{}).Where("subject = ?", "f:expired").Count(&count).Error; err != nil || count != 0 {
		t.Fatal("retained expired event")
	}
	// Global eviction may have removed this subject's earlier history. Refill
	// only this subject to exercise its separate cap and complete pagination.
	events = events[:0]
	for range MaxSubjectEvents + 2 {
		events = append(events, model.ShareEvent{Subject: subject, FileID: file.ID, Kind: "transfer_started", CreatedAt: now})
	}
	if err := db.CreateInBatches(events, 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := recordShareEvent(db, model.ShareEvent{Subject: subject, FileID: file.ID, Kind: "transfer_completed"}); err != nil {
		t.Fatal(err)
	}
	seen := map[uint64]bool{}
	before := uint64(0)
	for {
		page, err := ManagedShareEvents(db, key, false, before)
		if err != nil || len(page.Events) > ShareEventPageSize {
			t.Fatalf("page %+v %v", page, err)
		}
		for _, event := range page.Events {
			if seen[event.ID] || event.Subject != subject || (before != 0 && event.ID >= before) {
				t.Fatal("cursor overlap or cross-subject read")
			}
			seen[event.ID] = true
		}
		if page.NextBefore == 0 {
			break
		}
		before = page.NextBefore
	}
	if len(seen) != MaxSubjectEvents {
		t.Fatalf("subject bound %d", len(seen))
	}
	for _, foreign := range []string{"", code, "m1." + strings.Repeat("e", 64)} {
		if _, err := ManagedShareEvents(db, foreign, false, 0); err == nil {
			t.Fatal("foreign events exposed")
		}
	}
	if _, err := ManagedShareEvents(db, key, true, 0); err == nil {
		t.Fatal("cross-kind authority accepted")
	}
	if err := db.Model(&model.ShareEvent{}).Where("subject = ?", subject).Update("created_at", now.Add(-ShareEventRetention-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	page, err := ManagedShareEvents(db, key, false, 0)
	if err != nil || len(page.Events) != 0 {
		t.Fatal("expired history exposed")
	}
	if err := CleanupShareEvents(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.ShareEvent{}).Where("subject = ?", subject).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("cleanup retained expired history")
	}
}
