package model

import "time"

// A creation receipt contains IDs, not another copy of delivery secrets.
type DeliveryBatch struct {
	KeyHash     string    `gorm:"primaryKey;size:64" json:"-"`
	InputHash   string    `gorm:"not null;size:64" json:"-"`
	ResultIDs   string    `gorm:"not null;type:text" json:"-"`
	CreatedAt   time.Time `gorm:"autoCreateTime" json:"-"`
	RetainUntil time.Time `gorm:"index;not null" json:"-"`
}

func (DeliveryBatch) TableName() string { return "delivery_batches" }
