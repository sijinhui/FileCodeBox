package model

import "time"

type Collection struct {
	PublicNote string `gorm:"type:text;not null;default:''" json:"-"`

	ID              string     `gorm:"primaryKey;size:32" json:"id"`
	Code            string     `gorm:"uniqueIndex;not null" json:"code"`
	CredentialHash  string     `gorm:"uniqueIndex;not null" json:"-"`
	ManagementHash  string     `gorm:"uniqueIndex;not null" json:"-"`
	InitHash        string     `json:"-"`
	UsedCount       int        `json:"used_count"`
	State           string     `gorm:"index;not null" json:"state"`
	ExpireValue     int        `json:"expire_value"`
	ExpireStyle     string     `json:"expire_style"`
	UploadExpiresAt time.Time  `gorm:"index" json:"upload_expires_at"`
	ExpiredAt       *time.Time `gorm:"index" json:"expired_at"`
	RetainUntil     time.Time  `gorm:"index" json:"retain_until"`
	CleanupPending  bool       `json:"cleanup_pending"`
	CreatedAt       time.Time  `gorm:"autoCreateTime" json:"created_at"`
}

type CollectionMember struct {
	ID           uint   `gorm:"primaryKey" json:"id"`
	CollectionID string `gorm:"uniqueIndex:idx_collection_position;index;not null" json:"-"`
	Position     int    `gorm:"uniqueIndex:idx_collection_position;not null" json:"position"`
	UploadID     string `gorm:"uniqueIndex;not null" json:"upload_id,omitempty"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Size         int64  `json:"size"`
}
