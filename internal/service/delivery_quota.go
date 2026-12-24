package service

import (
	"context"
	"time"

	"filecodebox/internal/model"

	"gorm.io/gorm"
)

func countDeliveryReservations(db *gorm.DB, code *model.DeliveryCode, now time.Time) (int64, error) {
	var count int64
	err := db.Model(&model.StorageReservation{}).
		Where("delivery_id = ? AND delivery_version = ? AND delivery_active = ? AND expires_at > ? AND delivery_deadline > ?",
			code.ID, code.AuthVersion, true, now, now).Count(&count).Error
	return count, err
}

func countDeliveryReservationsBatch(db *gorm.DB, codes []model.DeliveryCode, now time.Time) (map[uint]int64, error) {
	counts := make(map[uint]int64, len(codes))
	if len(codes) == 0 {
		return counts, nil
	}
	ids := make([]uint, len(codes))
	versions := make(map[uint]int64, len(codes))
	for i := range codes {
		ids[i] = codes[i].ID
		versions[codes[i].ID] = codes[i].AuthVersion
	}
	var rows []struct {
		DeliveryID      uint
		DeliveryVersion int64
		Count           int64
	}
	err := db.Model(&model.StorageReservation{}).
		Select("delivery_id, delivery_version, COUNT(*) AS count").
		Where("delivery_id IN ? AND delivery_active = ? AND expires_at > ? AND delivery_deadline > ?", ids, true, now, now).
		Group("delivery_id, delivery_version").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if version, ok := versions[row.DeliveryID]; ok && version == row.DeliveryVersion {
			counts[row.DeliveryID] = row.Count
		}
	}
	return counts, nil
}

// The caller already owns the quota write transaction. Bytes and the one
// delivery slot are committed together with the upload's original binding.
func reserveUploadStorage(ctx context.Context, tx *gorm.DB, reservationToken string, size int64, ttl int, limit int64, state *model.UploadSession) error {
	if err := reserveStorage(tx, reservationToken, size, ttl, limit); err != nil {
		return err
	}
	if state.DeliveryID == nil {
		return nil
	}
	if err := requireDeliverySession(ctx, tx, state); err != nil {
		return err
	}
	auth, _ := DeliveryAuthorizationFrom(ctx)
	code, err := ValidateDeliveryAuthorization(tx, auth)
	if err != nil {
		return err
	}
	reserved, err := countDeliveryReservations(tx, code, time.Now().UTC())
	if err != nil {
		return err
	}
	if int64(code.UsedCount)+reserved >= int64(code.MaxCount) {
		return ErrDeliveryQuota
	}
	return tx.Model(&model.StorageReservation{}).Where("token = ? AND delivery_id IS NULL", reservationToken).
		Updates(map[string]interface{}{"delivery_id": code.ID, "delivery_version": code.AuthVersion,
			"delivery_deadline": state.AbsoluteExpiresAt, "delivery_active": true, "expires_at": state.IdleExpiresAt}).Error
}

func validateReservedDelivery(tx *gorm.DB, reservation *model.StorageReservation) error {
	if reservation.DeliveryID == nil {
		return nil
	}
	if !reservation.DeliveryActive || reservation.DeliveryDeadline == nil || !reservation.ExpiresAt.After(time.Now().UTC()) {
		return ErrDeliveryInvalid
	}
	_, err := ValidateDeliveryAuthorization(tx, DeliveryAuthorization{ID: *reservation.DeliveryID,
		Version: reservation.DeliveryVersion, Deadline: *reservation.DeliveryDeadline})
	return err
}

func consumeReservedDelivery(tx *gorm.DB, reservationToken string, file *model.FileCode) error {
	var reservation model.StorageReservation
	if err := tx.Where("token = ?", reservationToken).Take(&reservation).Error; err != nil {
		return err
	}
	if reservation.DeliveryID == nil {
		return nil
	}
	if err := validateReservedDelivery(tx, &reservation); err != nil {
		return err
	}
	now := time.Now().UTC()
	result := tx.Model(&model.DeliveryCode{}).
		Where("id = ? AND auth_version = ? AND enabled = ? AND archived_at IS NULL AND expires_at > ? AND used_count < max_count",
			*reservation.DeliveryID, reservation.DeliveryVersion, true, now).
		UpdateColumn("used_count", gorm.Expr("used_count + 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrDeliveryInvalid
	}
	file.DeliveryID = reservation.DeliveryID
	return nil
}

func releaseDeliverySlot(tx *gorm.DB, state *model.UploadSession) error {
	if state.DeliveryID == nil {
		return nil
	}
	return tx.Model(&model.StorageReservation{}).Where("token = ?", state.Kind+":"+state.UploadID).
		Update("delivery_active", false).Error
}
