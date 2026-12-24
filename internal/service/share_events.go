package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"filecodebox/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const ShareEventRetention = 7 * 24 * time.Hour
const MaxSubjectEvents = 200
const MaxShareEvents = 20000
const ShareEventPageSize = 50

func eventSubject(file *model.FileCode) string {
	if file.CollectionID != "" {
		return "c:" + file.CollectionID
	}
	return fmt.Sprintf("f:%d", file.ID)
}

// A failure here must never roll back activation or change an HTTP result.
// This separate short transaction writes once per transition, not per chunk.
func recordShareEvent(db *gorm.DB, event model.ShareEvent) error {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	event.CreatedAt = time.Now().UTC()
	// The caller emits a rate-limited generic warning. Suppress GORM's
	// per-query error logger so a persistent event outage cannot flood logs.
	return db.Session(&gorm.Session{Logger: logger.Discard}).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE share_events SET id = id WHERE 0").Error; err != nil {
			return err
		}
		if err := tx.Where("created_at <= ?", event.CreatedAt.Add(-ShareEventRetention)).Delete(&model.ShareEvent{}).Error; err != nil {
			return err
		}
		var subjectCutoff uint64
		if err := tx.Raw("SELECT COALESCE((SELECT id FROM share_events WHERE subject = ? ORDER BY id DESC LIMIT 1 OFFSET ?), 0)", event.Subject, MaxSubjectEvents-1).Scan(&subjectCutoff).Error; err != nil {
			return err
		}
		if subjectCutoff > 0 {
			if err := tx.Where("subject = ? AND id <= ?", event.Subject, subjectCutoff).Delete(&model.ShareEvent{}).Error; err != nil {
				return err
			}
		}
		var bounds struct {
			MinID uint64
			MaxID uint64
		}
		if err := tx.Raw("SELECT COALESCE(MIN(id), 0) AS min_id, COALESCE(MAX(id), 0) AS max_id FROM share_events").Scan(&bounds).Error; err != nil {
			return err
		}
		if bounds.MaxID > bounds.MinID && bounds.MaxID-bounds.MinID+1 >= MaxShareEvents {
			var globalCutoff uint64
			if err := tx.Raw("SELECT COALESCE((SELECT id FROM share_events ORDER BY id DESC LIMIT 1 OFFSET ?), 0)", MaxShareEvents-1).Scan(&globalCutoff).Error; err != nil {
				return err
			}
			if globalCutoff > 0 {
				if err := tx.Where("id <= ?", globalCutoff).Delete(&model.ShareEvent{}).Error; err != nil {
					return err
				}
			}
		}
		return tx.Create(&event).Error
	})
}

var eventWarningAt atomic.Int64

func observeShareEvent(db *gorm.DB, event model.ShareEvent) {
	if err := recordShareEvent(db, event); err != nil {
		now := time.Now().Unix()
		previous := eventWarningAt.Load()
		if now-previous >= 60 && eventWarningAt.CompareAndSwap(previous, now) {
			slog.Warn("分享事件记录失败；原领取和发送结果保留，缺少事件的结果未知")
		}
	}
}

func CleanupShareEvents(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Where("created_at <= ?", time.Now().UTC().Add(-ShareEventRetention)).Delete(&model.ShareEvent{}).Error
}

type ShareEventPage struct {
	Events        []model.ShareEvent `json:"events"`
	NextBefore    uint64             `json:"next_before,omitempty"`
	RetentionDays int                `json:"retention_days"`
	MaxEvents     int                `json:"max_events"`
}

func listShareEvents(db *gorm.DB, subject string, fileID uint, before uint64) (*ShareEventPage, error) {
	page := &ShareEventPage{Events: []model.ShareEvent{}, RetentionDays: 7, MaxEvents: MaxSubjectEvents}
	query := db.Where("created_at > ?", time.Now().UTC().Add(-ShareEventRetention))
	if subject != "" {
		query = query.Where("subject = ?", subject)
	}
	if fileID != 0 {
		query = query.Where("file_id = ?", fileID)
	}
	if before != 0 {
		query = query.Where("id < ?", before)
	}
	if err := query.Order("id DESC").Limit(ShareEventPageSize + 1).Find(&page.Events).Error; err != nil {
		return nil, err
	}
	if len(page.Events) > ShareEventPageSize {
		page.Events = page.Events[:ShareEventPageSize]
		page.NextBefore = page.Events[len(page.Events)-1].ID
	}
	return page, nil
}

func ManagedShareEvents(db *gorm.DB, raw string, collection bool, before uint64) (*ShareEventPage, error) {
	if collection {
		grant, err := ManagedCollection(db, raw)
		if err != nil {
			return nil, err
		}
		return listShareEvents(db, "c:"+grant.ID, 0, before)
	}
	grant, err := ManagedShare(db, raw)
	if err != nil {
		return nil, err
	}
	return listShareEvents(db, fmt.Sprintf("f:%d", grant.FileID), 0, before)
}

// Caller must already hold administrator authority. File queries also show
// that member's events when the event belongs to a collection subject.
func AdminShareEvents(db *gorm.DB, fileID uint, collectionID string, before uint64) (*ShareEventPage, error) {
	if fileID != 0 {
		return listShareEvents(db, "", fileID, before)
	}
	if collectionID == "" {
		return nil, ErrFileNotFound
	}
	return listShareEvents(db, "c:"+collectionID, 0, before)
}

type TransferObservation struct {
	db      *gorm.DB
	event   model.ShareEvent
	started bool
}

func (read *FileRead) TransferObservation(mode string, isRange bool) *TransferObservation {
	event := model.ShareEvent{Subject: eventSubject(&read.File), FileID: read.File.ID, Mode: mode, Range: isRange}
	if read.Access != nil {
		event.ClaimID = read.Access.Claim.ID
	}
	return newTransferObservation(read.db, event)
}

func (read *CollectionRead) TransferObservation() *TransferObservation {
	return newTransferObservation(read.db, model.ShareEvent{Subject: "c:" + read.Collection.ID, Mode: "zip"})
}

func newTransferObservation(db *gorm.DB, event model.ShareEvent) *TransferObservation {
	event.RequestID = strings.ReplaceAll(uuid.NewString(), "-", "")
	return &TransferObservation{db: db, event: event}
}

func (o *TransferObservation) Start(status int) {
	if o == nil || o.started {
		return
	}
	o.started = true
	o.event.HTTPStatus = status
	o.event.Kind = "transfer_started"
	if o.event.Mode != "link" {
		observeShareEvent(o.db, o.event)
	}
}

func (o *TransferObservation) Finish(bytes int64, completed bool) {
	if o == nil || !o.started {
		return
	}
	o.started = false
	if o.event.Mode == "link" && !completed {
		return
	}
	o.event.BytesSent = bytes
	o.event.Kind = "transfer_interrupted"
	if completed {
		o.event.Kind = "transfer_completed"
		if o.event.Mode == "link" {
			o.event.Kind = "link_delivered"
		}
	}
	observeShareEvent(o.db, o.event)
}
