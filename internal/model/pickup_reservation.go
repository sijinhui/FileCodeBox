package model

import "time"

type PickupReservation struct {
	Code          string `gorm:"primaryKey;size:255"`
	PublicationID string `gorm:"uniqueIndex;size:32;not null"`
	UploadID      string `gorm:"uniqueIndex;size:32;not null"`
	FileID        uint   `gorm:"index"`
	State         string
	RetainUntil   time.Time `gorm:"index;not null"`
}

func (PickupReservation) TableName() string { return "pickup_reservations" }
