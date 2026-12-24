package model

import "time"

// Events describe application observations, never recipient identity or proof
// of delivery. ClaimID and RequestID are correlations, not access credentials.
type ShareEvent struct {
	ID         uint64    `gorm:"primaryKey;autoIncrement;index:idx_share_event_subject,priority:2" json:"id"`
	Subject    string    `gorm:"size:40;not null;index:idx_share_event_subject,priority:1" json:"-"`
	FileID     uint      `gorm:"index" json:"file_id,omitempty"`
	ClaimID    uint      `json:"claim_id,omitempty"`
	RequestID  string    `gorm:"size:32" json:"request_id,omitempty"`
	Kind       string    `gorm:"size:24;not null" json:"kind"`
	Mode       string    `gorm:"size:12" json:"mode,omitempty"`
	Range      bool      `json:"range"`
	HTTPStatus int       `json:"http_status,omitempty"`
	BytesSent  int64     `json:"bytes_sent"`
	CreatedAt  time.Time `gorm:"index;autoCreateTime" json:"created_at"`
}

func (ShareEvent) TableName() string { return "share_events" }
