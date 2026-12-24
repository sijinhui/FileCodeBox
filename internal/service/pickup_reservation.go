package service

import (
	"errors"
	"strings"
	"time"

	"filecodebox/internal/model"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func reservePickupCode(tx *gorm.DB, state *model.UploadSession, style string) error {
	code, err := GenerateUniqueCode(tx, style)
	if err != nil {
		return err
	}
	return tx.Create(&model.PickupReservation{Code: code, PublicationID: strings.ReplaceAll(uuid.NewString(), "-", ""),
		UploadID: state.UploadID, State: UploadUploading, RetainUntil: state.RetainUntil}).Error
}

// Used inside the same SQLite write transaction as every ordinary/NAS insert
// and administrator code change. The database trigger also covers direct SQL.
func checkPickupCode(tx *gorm.DB, code, uploadID string) error {
	var count int64
	if err := tx.Model(&model.PickupReservation{}).Where("code = ? AND upload_id != ?", code, uploadID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrUploadConflict
	}
	return nil
}

func bindReservedPickup(tx *gorm.DB, file *model.FileCode) error {
	var reservation model.PickupReservation
	if file.UploadID != "" {
		err := tx.Where("upload_id = ?", file.UploadID).Take(&reservation).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			file.Code = reservation.Code
		}
	}
	return checkPickupCode(tx, file.Code, file.UploadID)
}

type PickupStatus struct {
	Code            string     `json:"code"`
	PublicationID   string     `json:"publication_id"`
	State           string     `json:"state"`
	Progress        float64    `json:"progress"`
	UploadExpiresAt *time.Time `json:"upload_expires_at,omitempty"`
}

func PublicPickupStatus(db *gorm.DB, code, publicationID string) (*PickupStatus, error) {
	var result PickupStatus
	err := db.Transaction(func(tx *gorm.DB) error {
		var reservation model.PickupReservation
		query := tx.Where("code = ?", code)
		if publicationID != "" {
			query = query.Where("publication_id = ?", publicationID)
		}
		if err := query.Take(&reservation).Error; err != nil {
			return ErrFileNotFound
		}

		var collection model.Collection
		if err := tx.Where("id = ?", reservation.UploadID).Take(&collection).Error; err == nil {
			state, err := collectionStatus(tx, &collection, false)
			if err != nil {
				return err
			}
			result = PickupStatus{Code: code, PublicationID: collection.ID, State: state.State, UploadExpiresAt: &collection.UploadExpiresAt}
			for _, member := range state.Members {
				if member.State == UploadReady {
					result.Progress += 100 / float64(len(state.Members))
				}
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		result = PickupStatus{Code: code, PublicationID: reservation.PublicationID, State: reservation.State}
		if reservation.FileID != 0 {
			var file model.FileCode
			if err := tx.First(&file, reservation.FileID).Error; err != nil {
				return ErrFileNotFound
			}
			if file.Code != code {
				return ErrFileNotFound
			}
			result.State, result.Progress = UploadReady, 100
			if file.RevokedAt != nil {
				result.State = "revoked"
			} else if file.IsExpired(time.Now().UTC()) {
				result.State = UploadExpired
			}
			return nil
		}
		if !reservation.RetainUntil.After(time.Now().UTC()) {
			return ErrFileExpired
		}
		if reservation.State != UploadUploading {
			return nil
		}
		var session model.UploadSession
		if err := tx.Where("upload_id = ?", reservation.UploadID).Take(&session).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) && reservation.State != UploadUploading {
				return nil
			}
			return ErrFileExpired
		}
		status, err := chunkStatus(tx, &session)
		if err != nil {
			return err
		}
		result.State, result.Progress, result.UploadExpiresAt = status.State, status.Progress, &status.IdleExpiresAt
		return nil
	})
	return &result, err
}
