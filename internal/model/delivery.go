package model

import "time"

// DeliveryCode is a limited upload permit, not an account or a file container.
// The one readable secret is excluded from every normal JSON response.
type DeliveryCode struct {
	MaxFileSize      int64      `gorm:"not null;default:0" json:"max_file_size"`
	AllowedFileTypes []string   `gorm:"serializer:json;type:text;not null;default:'[]'" json:"allowed_file_types"`
	ID               uint       `gorm:"primaryKey" json:"id"`
	Secret           string     `gorm:"size:64;uniqueIndex;not null" json:"-"`
	Remark           string     `gorm:"size:240;not null" json:"remark"`
	ExpiresAt        time.Time  `gorm:"index;not null" json:"expires_at"`
	MaxCount         int        `gorm:"not null;check:delivery_max_positive,max_count > 0" json:"max_count"`
	UsedCount        int        `gorm:"not null;default:0" json:"used_count"`
	Enabled          bool       `gorm:"not null" json:"enabled"`
	ArchivedAt       *time.Time `gorm:"index" json:"archived_at"`
	AuthVersion      int64      `gorm:"not null;default:1" json:"-"`
	CreatedAt        time.Time  `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt        time.Time  `gorm:"autoUpdateTime" json:"updated_at"`
}

func (DeliveryCode) TableName() string { return "delivery_codes" }
