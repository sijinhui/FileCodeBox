package model

import "time"

// DownloadClaim grants one bounded retrieval of an immutable file version.
// The client keeps the secret; only its digest is persisted.
type DownloadClaim struct {
	ID            uint      `gorm:"primaryKey"`
	TokenHash     string    `gorm:"size:64;uniqueIndex;not null" json:"-"`
	FileID        uint      `gorm:"index;not null"`
	FileVersion   string    `gorm:"size:64;not null"`
	ObjectVersion string    `gorm:"size:64"`
	CreatedAt     time.Time `gorm:"autoCreateTime"`
	ExpiresAt     time.Time `gorm:"index;not null"`
	ActivatedAt   *time.Time
}

func (DownloadClaim) TableName() string { return "download_claims" }
