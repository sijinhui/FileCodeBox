package service

import (
	"context"
	"errors"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"gorm.io/gorm"
)

var ErrShareAdjustment = errors.New("此分享不允许调整，或请求超出当前模式、有效状态及管理员上限")

type ShareAdjustmentInput struct {
	ExpiredAt  *time.Time `json:"expired_at"`
	TotalCount *int       `json:"total_count"`
}

func shareAdjustmentPolicy(cfg config.DynamicConfig, file *model.FileCode, grant *model.ShareManagement, now time.Time) *model.ShareAdjustmentPolicy {
	policy := &model.ShareAdjustmentPolicy{Reason: "disabled", Mode: model.ExpiryMode(grant.ExpiredAt, grant.ExpiredCount)}
	if cfg.ShareAdjustmentEnabled != 1 || cfg.ValidateShareAdjustment() != nil {
		return policy
	}
	policy.Reason = "terminal"
	if file == nil || grant.State != UploadReady || grant.RetainUntil != nil || file.IsExpired(now) {
		return policy
	}
	policy.Reason = "unsupported"
	if file.CollectionID != "" || file.FilePath == LocalRefMarker || file.UsedCount < 0 || file.CreatedAt.IsZero() || file.CreatedAt.After(now) || policy.Mode == "permanent" {
		return policy
	}
	policy.Reason = "admin"
	if grant.AdjustmentBlocked || model.ExpiryMode(file.ExpiredAt, file.ExpiredCount) != policy.Mode {
		return policy
	}
	policy.Reason = "bound"
	if policy.Mode == "time" {
		seconds := cfg.ShareAdjustmentMaxSeconds
		global := cfg.MaxSaveSeconds
		if global <= 0 {
			global = 7 * 24 * 3600
		}
		seconds = min(seconds, global)
		deadline := file.CreatedAt.Add(time.Duration(seconds) * time.Second)
		if grant.AdminDeadline != nil && grant.AdminDeadline.Before(deadline) {
			deadline = *grant.AdminDeadline
		}
		policy.MaxDeadline = &deadline
		if !deadline.After(now) {
			return policy
		}
	} else {
		policy.MaxTotal = cfg.ShareAdjustmentMaxTotal
		if grant.AdminTotalLimit != nil {
			policy.MaxTotal = min(policy.MaxTotal, *grant.AdminTotalLimit)
		}
		if policy.MaxTotal < file.UsedCount {
			return policy
		}
	}
	policy.Enabled, policy.Reason = true, ""
	return policy
}

// The request specifies an absolute target. A replay after another activation
// subtracts the new used count instead of restoring an old remaining count.
func AdjustManagedShare(ctx context.Context, db *gorm.DB, manager *config.ConfigManager, raw string, input ShareAdjustmentInput) (*model.ShareManagement, error) {
	hash, err := managementDigest(raw)
	if err != nil {
		return nil, err
	}
	if (input.ExpiredAt == nil) == (input.TotalCount == nil) {
		return nil, ErrShareAdjustment
	}
	var initial model.ShareManagement
	if err := db.WithContext(ctx).Where("token_hash = ?", hash).Take(&initial).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrManagementCredential
		}
		return nil, err
	}
	var result *model.ShareManagement
	err = manager.WithSnapshot(func(cfg config.DynamicConfig) error {
		gate, release := acquireFileGate(db, initial.FileID)
		defer release()
		gate.mu.Lock()
		defer gate.mu.Unlock()
		if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("UPDATE file_codes SET used_count = used_count WHERE id = ?", initial.FileID).Error; err != nil {
				return err
			}
			var grant model.ShareManagement
			if err := tx.Where("token_hash = ? AND file_id = ?", hash, initial.FileID).Take(&grant).Error; err != nil {
				return ErrManagementCredential
			}
			var file model.FileCode
			if err := tx.First(&file, grant.FileID).Error; err != nil {
				return ErrShareAdjustment
			}
			now := time.Now().UTC()
			policy := shareAdjustmentPolicy(cfg, &file, &grant, now)
			if !policy.Enabled {
				return ErrShareAdjustment
			}
			if policy.Mode == "time" {
				if input.ExpiredAt == nil || !input.ExpiredAt.After(now) || input.ExpiredAt.After(*policy.MaxDeadline) {
					return ErrShareAdjustment
				}
				return tx.Model(&file).Update("expired_at", input.ExpiredAt.UTC()).Error
			}
			if input.TotalCount == nil || *input.TotalCount < file.UsedCount || *input.TotalCount > policy.MaxTotal {
				return ErrShareAdjustment
			}
			return tx.Model(&file).Update("expired_count", *input.TotalCount-file.UsedCount).Error
		}); err != nil {
			return err
		}
		var err error
		result, err = ManagedShare(db, raw, cfg)
		return err
	})
	return result, err
}

// All administrator lifetime changes share this coordinator with activation,
// adjustment and cleanup, so a stale read cannot erase a stricter admin cap.
func updateAdminFile(db *gorm.DB, id uint, build func(*model.FileCode) (map[string]interface{}, error)) error {
	gate, release := acquireFileGate(db, id)
	defer release()
	gate.mu.Lock()
	defer gate.mu.Unlock()
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE file_codes SET used_count = used_count WHERE id = ?", id).Error; err != nil {
			return err
		}
		var file model.FileCode
		if err := tx.First(&file, id).Error; err != nil {
			return err
		}
		if file.CollectionID != "" {
			return ErrCollectionMemberOperation
		}

		updates, err := build(&file)
		if err != nil {
			return err
		}
		if len(updates) == 0 {
			return nil
		}
		after := file
		if value, ok := updates["expired_at"]; ok {
			if value == nil {
				after.ExpiredAt = nil
			} else {
				deadline := value.(time.Time)
				after.ExpiredAt = &deadline
			}
		}
		if value, ok := updates["expired_count"]; ok {
			after.ExpiredCount = value.(int)
		}
		caps := map[string]interface{}{}
		if newCode, ok := updates["code"].(string); ok && newCode != "" && newCode != file.Code {
			caps["code"] = newCode
		}
		if model.ExpiryMode(file.ExpiredAt, file.ExpiredCount) != model.ExpiryMode(after.ExpiredAt, after.ExpiredCount) {
			caps["adjustment_blocked"] = true
		}
		if after.ExpiredAt != nil && (file.ExpiredAt == nil || after.ExpiredAt.Before(*file.ExpiredAt)) {
			caps["admin_deadline"] = gorm.Expr("CASE WHEN admin_deadline IS NULL OR admin_deadline > ? THEN ? ELSE admin_deadline END", *after.ExpiredAt, *after.ExpiredAt)
		}
		if after.ExpiredCount >= 0 && (file.ExpiredCount < 0 || after.ExpiredCount < file.ExpiredCount) {
			// Do not permit an administrative legacy integer to overflow the
			// total. Normal valid shares have nonnegative, bounded used_count.
			if file.UsedCount < 0 || after.ExpiredCount > int(^uint(0)>>1)-file.UsedCount {
				return ErrShareAdjustment
			}
			total := file.UsedCount + after.ExpiredCount
			caps["admin_total_limit"] = gorm.Expr("CASE WHEN admin_total_limit IS NULL OR admin_total_limit > ? THEN ? ELSE admin_total_limit END", total, total)
		}
		if len(caps) > 0 {
			if err := tx.Model(&model.ShareManagement{}).Where("file_id = ?", id).Updates(caps).Error; err != nil {
				return err
			}
		}
		return tx.Model(&file).Updates(updates).Error
	})
}
