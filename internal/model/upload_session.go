package model

import "time"

// UploadSession binds a client-held capability to the existing upload metadata.
// File names, storage snapshots and object paths remain in upload_chunks or
// presign_upload_sessions. A terminal result outlives physical cleanup.
type UploadSession struct {
	FilePolicySnapshot string `gorm:"type:text;not null;default:''" json:"-"`
	PublicNote         string `gorm:"type:text;not null;default:''" json:"-"`

	CollectionID       string    `gorm:"index;size:32" json:"collection_id,omitempty"`
	ManagementHash     string    `gorm:"size:64" json:"-"`
	DeliveryID         *uint     `gorm:"index" json:"-"`
	DeliveryVersion    int64     `gorm:"not null;default:0" json:"-"`
	ID                 uint      `gorm:"primaryKey"`
	UploadID           string    `gorm:"size:32;uniqueIndex;not null"`
	Kind               string    `gorm:"size:16;not null"`
	CredentialHash     string    `gorm:"size:64;uniqueIndex;not null" json:"-"`
	InitHash           string    `gorm:"size:64;not null" json:"-"`
	State              string    `gorm:"size:16;index;not null"`
	CreatedAt          time.Time `gorm:"autoCreateTime"`
	IdleExpiresAt      time.Time `gorm:"index;not null"`
	AbsoluteExpiresAt  time.Time `gorm:"index;not null"`
	RetainUntil        time.Time `gorm:"index;not null"`
	CleanupPending     bool      `gorm:"index;not null;default:false"`
	MaxParallelism     int       `gorm:"not null;default:1"`
	ResultCode         string    `gorm:"size:255"`
	ResultName         string    `gorm:"size:255"`
	ResultExpiredAt    *time.Time
	ResultExpiredCount int
}

func (UploadSession) TableName() string { return "upload_sessions" }
