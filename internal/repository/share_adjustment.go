package repository

import (
	"errors"
	"filecodebox/internal/model"
	"gorm.io/gorm"
)

// Management rows retain the original publication policy. Preserve an older
// administrator's currently stricter policy before allowing self adjustment.
func preserveExistingShareRestrictions(tx *gorm.DB) error {
	after := ""
	for {
		var grants []model.ShareManagement
		if err := tx.Where("token_hash > ?", after).Order("token_hash").Limit(100).Find(&grants).Error; err != nil {
			return err
		}
		if len(grants) == 0 {
			return nil
		}
		for _, grant := range grants {
			var file model.FileCode
			if err := tx.First(&file, grant.FileID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				return err
			}
			updates := map[string]interface{}{}
			if model.ExpiryMode(file.ExpiredAt, file.ExpiredCount) != model.ExpiryMode(grant.ExpiredAt, grant.ExpiredCount) {
				updates["adjustment_blocked"] = true
			}
			if file.ExpiredAt != nil && (grant.ExpiredAt == nil || file.ExpiredAt.Before(*grant.ExpiredAt)) {
				updates["admin_deadline"] = file.ExpiredAt
			}
			if file.ExpiredCount >= 0 && grant.ExpiredCount >= 0 {
				maxInt := int(^uint(0) >> 1)
				if file.UsedCount < 0 || grant.UsedCount < 0 || file.ExpiredCount > maxInt-file.UsedCount || grant.ExpiredCount > maxInt-grant.UsedCount {
					updates["adjustment_blocked"] = true
				} else if file.UsedCount+file.ExpiredCount < grant.UsedCount+grant.ExpiredCount {
					updates["admin_total_limit"] = file.UsedCount + file.ExpiredCount
				}
			}
			if len(updates) > 0 {
				if err := tx.Model(&model.ShareManagement{}).Where("token_hash = ?", grant.TokenHash).Updates(updates).Error; err != nil {
					return err
				}
			}
		}
		after = grants[len(grants)-1].TokenHash
	}
}
