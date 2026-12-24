package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const MaxDeliveryBatch = 100
const DeliveryBatchRetention = 7 * 24 * time.Hour

var ErrDeliveryBatchConflict = errors.New("批量标识已用于另一组创建参数")
var ErrDeliveryBatchExpired = errors.New("批量标识已过首次创建或结果找回期限，请先核实原批次结果")

type DeliveryBatchInput struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
	DeliveryInput
}
type DeliveryBatchResult struct {
	Items       []DeliverySummary `json:"items"`
	RetainUntil time.Time         `json:"retain_until"`
}

func deliveryBatchKey(raw string) (string, time.Time, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] != "b1" || len(parts[1]) != 13 || len(parts[2]) != 64 || parts[2] != strings.ToLower(parts[2]) {
		return "", time.Time{}, ErrDeliveryInput
	}
	if _, err := hex.DecodeString(parts[2]); err != nil {
		return "", time.Time{}, ErrDeliveryInput
	}
	millis, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, ErrDeliveryInput
	}
	issued := time.UnixMilli(millis).UTC()
	if issued.After(time.Now().UTC().Add(5 * time.Minute)) {
		return "", time.Time{}, ErrDeliveryInput
	}
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:]), issued, nil
}

func CreateDeliveryBatch(ctx context.Context, db *gorm.DB, input DeliveryBatchInput, configs ...config.DynamicConfig) (*DeliveryBatchResult, error) {
	cfg := *config.DefaultDynamicConfig()
	if len(configs) > 0 {
		cfg = configs[0]
	}
	key, issued, err := deliveryBatchKey(input.Key)
	if err != nil {
		return nil, err
	}
	if input.Count < 1 || input.Count > MaxDeliveryBatch {
		return nil, ErrDeliveryInput
	}
	if err := normalizeDeliveryFileRuleSyntax(&input.DeliveryInput); err != nil {
		return nil, err
	}
	input.Remark = strings.TrimSpace(input.Remark)
	input.ExpiresAt = input.ExpiresAt.UTC()
	// The key identifies the operation; only normalized creation parameters
	// belong in its immutable parameter digest.
	encoded, err := json.Marshal(struct {
		Count int
		Input DeliveryInput
	}{input.Count, input.DeliveryInput})
	if err != nil {
		return nil, ErrDeliveryInput
	}
	digest := sha256.Sum256(encoded)
	inputHash := hex.EncodeToString(digest[:])
	result := &DeliveryBatchResult{Items: []DeliverySummary{}}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, "delivery:batch"); err != nil {
			return err
		}
		now := time.Now().UTC()
		var batch model.DeliveryBatch
		err := tx.First(&batch, "key_hash = ?", key).Error
		var ids []uint
		if err == nil {
			if batch.InputHash != inputHash {
				return ErrDeliveryBatchConflict
			}
			if !batch.RetainUntil.After(now) {
				return ErrDeliveryBatchExpired
			}
			if err := json.Unmarshal([]byte(batch.ResultIDs), &ids); err != nil || len(ids) != input.Count {
				return errors.New("批次结果记录无效")
			}
		} else {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if now.Sub(issued) >= 15*time.Minute {
				return ErrDeliveryBatchExpired
			}
			if err := normalizeDeliveryFileRules(&input.DeliveryInput, cfg); err != nil {
				return err
			}
			if err := validateDeliveryInput(input.DeliveryInput); err != nil {
				return err
			}
			if utf8.RuneCountInString(input.Remark)+len(strconv.Itoa(input.Count))+2 > 240 {
				return ErrDeliveryInput
			}
			codes := make([]model.DeliveryCode, 0, input.Count)
			for i := 1; i <= input.Count; i++ {
				secret, err := newDeliverySecret()
				if err != nil {
					return err
				}
				codes = append(codes, model.DeliveryCode{
					Secret:           secret,
					Remark:           strings.TrimSpace(fmt.Sprintf("%s #%d", input.Remark, i)),
					ExpiresAt:        input.ExpiresAt,
					MaxCount:         input.MaxCount,
					Enabled:          true,
					AuthVersion:      1,
					MaxFileSize:      input.MaxFileSize,
					AllowedFileTypes: input.AllowedFileTypes,
				})
			}
			if err := tx.Session(&gorm.Session{Logger: logger.Discard}).CreateInBatches(&codes, MaxDeliveryBatch).Error; err != nil {
				return err
			}
			ids = make([]uint, len(codes))
			for i := range codes {
				ids[i] = codes[i].ID
			}
			encoded, _ := json.Marshal(ids)
			batch = model.DeliveryBatch{KeyHash: key, InputHash: inputHash, ResultIDs: string(encoded), RetainUntil: now.Add(DeliveryBatchRetention)}
			if err := tx.Create(&batch).Error; err != nil {
				return err
			}
			result.RetainUntil = batch.RetainUntil
			result.Items = make([]DeliverySummary, 0, len(codes))
			for _, code := range codes {
				result.Items = append(result.Items, buildDeliverySummary(code, 0, now))
			}
			return nil
		}
		result.RetainUntil = batch.RetainUntil
		var codes []model.DeliveryCode
		if err := tx.Omit("secret").Where("id IN ?", ids).Find(&codes).Error; err != nil {
			return err
		}
		byID := make(map[uint]model.DeliveryCode, len(codes))
		for _, code := range codes {
			byID[code.ID] = code
		}
		ordered := make([]model.DeliveryCode, 0, len(ids))
		for _, id := range ids {
			code, ok := byID[id]
			if !ok {
				return gorm.ErrRecordNotFound
			}
			ordered = append(ordered, code)
		}
		summaries, err := deliverySummaries(tx, ordered, now)
		if err != nil {
			return err
		}
		result.Items = summaries
		return nil
	})
	return result, err
}

type DeliveryBatchActionResult struct {
	ID        uint   `json:"id"`
	Success   bool   `json:"success"`
	ErrorCode string `json:"error_code,omitempty"`
}

func ChangeDeliveryBatch(ctx context.Context, db *gorm.DB, ids []uint, action string) ([]DeliveryBatchActionResult, error) {
	if len(ids) < 1 || len(ids) > MaxDeliveryBatch || (action != "disable" && action != "archive") {
		return nil, ErrDeliveryInput
	}
	seen := map[uint]bool{}
	for _, id := range ids {
		if id == 0 || seen[id] {
			return nil, ErrDeliveryInput
		}
		seen[id] = true
	}
	results := make([]DeliveryBatchActionResult, 0, len(ids))
	for _, id := range ids {
		_, err := ChangeDeliveryCode(db.WithContext(ctx), id, action)
		item := DeliveryBatchActionResult{ID: id, Success: err == nil}
		if err != nil {
			item.ErrorCode = "DELIVERY_OPERATION_FAILED"
			if errors.Is(err, gorm.ErrRecordNotFound) {
				item.ErrorCode = "DELIVERY_NOT_FOUND"
			}
			if errors.Is(err, ErrDeliveryArchived) {
				item.ErrorCode = "DELIVERY_EDIT_CONFLICT"
			}
		}
		results = append(results, item)
	}
	return results, nil
}

func CleanupDeliveryBatches(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Where("retain_until <= ?", time.Now().UTC()).Delete(&model.DeliveryBatch{}).Error
}
