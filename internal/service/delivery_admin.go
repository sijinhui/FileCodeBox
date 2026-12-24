package service

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"filecodebox/internal/config"
	"filecodebox/internal/model"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type DeliveryInput struct {
	MaxFileSize      int64     `json:"max_file_size"`
	AllowedFileTypes []string  `json:"allowed_file_types"`
	Remark           string    `json:"remark"`
	ExpiresAt        time.Time `json:"expires_at"`
	MaxCount         int       `json:"max_count"`
}

type DeliverySummary struct {
	model.DeliveryCode
	ReservedCount int64  `json:"reserved_count"`
	State         string `json:"state"`
	Exhaustion    string `json:"exhaustion,omitempty"`
}

type DeliveryList struct {
	Items []DeliverySummary `json:"items"`
	Total int64             `json:"total"`
	Page  int               `json:"page"`
	Size  int               `json:"size"`
}

func validateDeliveryInput(input DeliveryInput) error {
	if input.MaxCount < 1 || input.MaxCount > 1000000000 || utf8.RuneCountInString(input.Remark) > 240 ||
		!input.ExpiresAt.After(time.Now().UTC()) || input.ExpiresAt.Year() > 9999 {
		return ErrDeliveryInput
	}
	return nil
}

func newDeliverySecret() (string, error) {
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func CreateDeliveryCode(db *gorm.DB, input DeliveryInput, configs ...config.DynamicConfig) (*DeliverySummary, error) {
	cfg := *config.DefaultDynamicConfig()
	if len(configs) > 0 {
		cfg = configs[0]
	}
	if err := normalizeDeliveryFileRules(&input, cfg); err != nil {
		return nil, err
	}
	if err := validateDeliveryInput(input); err != nil {
		return nil, err
	}
	secret, err := newDeliverySecret()
	if err != nil {
		return nil, err
	}
	code := model.DeliveryCode{Secret: secret, Remark: strings.TrimSpace(input.Remark), ExpiresAt: input.ExpiresAt.UTC(),
		MaxCount: input.MaxCount, Enabled: true, AuthVersion: 1, MaxFileSize: input.MaxFileSize, AllowedFileTypes: input.AllowedFileTypes}
	if err := db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).Create(&code).Error; err != nil {
		return nil, err
	}
	return GetDeliveryCode(db, code.ID)
}

func buildDeliverySummary(code model.DeliveryCode, reserved int64, now time.Time) DeliverySummary {
	state := "active"
	switch {
	case code.ArchivedAt != nil:
		state = "archived"
	case !code.Enabled:
		state = "disabled"
	case !code.ExpiresAt.After(now):
		state = "expired"
	case int64(code.UsedCount)+reserved >= int64(code.MaxCount):
		state = "exhausted"
	}
	code.Secret = ""
	exhaustion := ""
	if state == "exhausted" {
		exhaustion = "reserved"
		if code.UsedCount >= code.MaxCount {
			exhaustion = "consumed"
		}
	}
	return DeliverySummary{DeliveryCode: code, ReservedCount: reserved, State: state, Exhaustion: exhaustion}
}

func deliverySummary(db *gorm.DB, code model.DeliveryCode, now time.Time) (*DeliverySummary, error) {
	reserved, err := countDeliveryReservations(db, &code, now)
	if err != nil {
		return nil, err
	}
	summary := buildDeliverySummary(code, reserved, now)
	return &summary, nil
}

func deliverySummaries(db *gorm.DB, codes []model.DeliveryCode, now time.Time) ([]DeliverySummary, error) {
	counts, err := countDeliveryReservationsBatch(db, codes, now)
	if err != nil {
		return nil, err
	}
	items := make([]DeliverySummary, 0, len(codes))
	for _, code := range codes {
		items = append(items, buildDeliverySummary(code, counts[code.ID], now))
	}
	return items, nil
}

func GetDeliveryCode(db *gorm.DB, id uint) (*DeliverySummary, error) {
	var result *DeliverySummary
	err := db.Transaction(func(tx *gorm.DB) error {
		var code model.DeliveryCode
		if err := tx.Omit("secret").First(&code, id).Error; err != nil {
			return err
		}
		var err error
		result, err = deliverySummary(tx, code, time.Now().UTC())
		return err
	})
	return result, err
}

type DeliveryFilter struct {
	Keyword string
	State   string
}

func ListDeliveryCodes(db *gorm.DB, page, size int, archived bool, filters ...DeliveryFilter) (*DeliveryList, error) {
	filter := DeliveryFilter{}
	if len(filters) > 0 {
		filter = filters[0]
	}
	filter.Keyword = strings.TrimSpace(filter.Keyword)
	if utf8.RuneCountInString(filter.Keyword) > 240 {
		return nil, ErrDeliveryInput
	}
	switch filter.State {
	case "", "active", "disabled", "expired", "exhausted", "archived":
	default:
		return nil, ErrDeliveryInput
	}
	page, size = max(1, min(page, 10000000)), max(1, min(size, 100))
	result := &DeliveryList{Page: page, Size: size, Items: []DeliverySummary{}}
	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		query := tx.Model(&model.DeliveryCode{}).Where("archived_at IS NULL")
		if filter.State == "archived" || (filter.State == "" && archived) {
			query = tx.Model(&model.DeliveryCode{}).Where("archived_at IS NOT NULL")
		}
		if filter.Keyword != "" {
			pattern := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(filter.Keyword)
			query = query.Where(`remark LIKE ? ESCAPE '\'`, "%"+pattern+"%")
		}
		// The same timestamp and read transaction drive filtering, count and
		// displayed reservations. Apply filters before LIMIT/OFFSET.
		switch filter.State {
		case "disabled":
			query = query.Where("enabled = ?", false)
		case "expired":
			query = query.Where("enabled = ? AND expires_at <= ?", true, now)
		case "active", "exhausted":
			query = query.Where("enabled = ? AND expires_at > ?", true, now)
			reserved := `(SELECT COUNT(*) FROM storage_reservations r WHERE r.delivery_id = delivery_codes.id AND r.delivery_version = delivery_codes.auth_version AND r.delivery_active = ? AND r.expires_at > ? AND r.delivery_deadline > ?)`
			operator := " < "
			if filter.State == "exhausted" {
				operator = " >= "
			}
			query = query.Where("used_count + "+reserved+operator+"max_count", true, now, now)
		}
		if err := query.Session(&gorm.Session{}).Count(&result.Total).Error; err != nil {
			return err
		}
		var codes []model.DeliveryCode
		if err := query.Omit("secret").Order("id DESC").Limit(size).Offset((page - 1) * size).Find(&codes).Error; err != nil {
			return err
		}
		summaries, err := deliverySummaries(tx, codes, now)
		if err != nil {
			return err
		}
		result.Items = summaries
		return nil
	})
	return result, err
}

// ReadDeliverySecret is only exposed through an authenticated, no-store POST.
func ReadDeliverySecret(db *gorm.DB, id uint) (string, error) {
	var code model.DeliveryCode
	if err := db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).
		Select("id", "secret", "archived_at").First(&code, id).Error; err != nil {
		return "", err
	}
	if code.ArchivedAt != nil {
		return "", ErrDeliveryArchived
	}
	return code.Secret, nil
}

func UpdateDeliveryCode(db *gorm.DB, id uint, input DeliveryInput, configs ...config.DynamicConfig) (*DeliverySummary, error) {
	cfg := *config.DefaultDynamicConfig()
	if len(configs) > 0 {
		cfg = configs[0]
	}
	if err := normalizeDeliveryFileRules(&input, cfg); err != nil {
		return nil, err
	}
	if err := validateDeliveryInput(input); err != nil {
		return nil, err
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, "delivery:admin"); err != nil {
			return err
		}
		var code model.DeliveryCode
		if err := tx.Omit("secret").First(&code, id).Error; err != nil {
			return err
		}
		if code.ArchivedAt != nil {
			return ErrDeliveryArchived
		}
		reserved, err := countDeliveryReservations(tx, &code, time.Now().UTC())
		if err != nil {
			return err
		}
		if int64(input.MaxCount) < int64(code.UsedCount)+reserved {
			return ErrDeliveryLimit
		}
		encoded, _ := json.Marshal(input.AllowedFileTypes)
		if err := tx.Model(&code).Updates(map[string]interface{}{"remark": strings.TrimSpace(input.Remark), "max_file_size": input.MaxFileSize, "allowed_file_types": string(encoded),
			"max_count": input.MaxCount, "expires_at": input.ExpiresAt.UTC()}).Error; err != nil {
			return err
		}
		// Min-only updates preserve each original session deadline after edits.
		for column, table := range map[string]interface{}{
			"idle_expires_at": &model.UploadSession{}, "absolute_expires_at": &model.UploadSession{},
			"expires_at": &model.StorageReservation{}, "delivery_deadline": &model.StorageReservation{},
		} {
			if err := tx.Model(table).Where("delivery_id = ? AND "+column+" > ?", id, input.ExpiresAt.UTC()).
				UpdateColumn(column, input.ExpiresAt.UTC()).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return GetDeliveryCode(db, id)
}

func ChangeDeliveryCode(db *gorm.DB, id uint, action string) (*DeliverySummary, error) {
	revoke := action == "disable" || action == "reset" || action == "archive"
	if !revoke && action != "enable" {
		return nil, ErrDeliveryInput
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, "delivery:admin"); err != nil {
			return err
		}
		var code model.DeliveryCode
		if err := tx.Omit("secret").First(&code, id).Error; err != nil {
			return err
		}
		if code.ArchivedAt != nil {
			return ErrDeliveryArchived
		}
		changes := map[string]interface{}{}
		if revoke {
			changes["auth_version"] = gorm.Expr("auth_version + 1")
		}
		now := time.Now().UTC()
		switch action {
		case "enable":
			changes["enabled"] = true
		case "disable":
			changes["enabled"] = false
		case "archive":
			changes["enabled"], changes["archived_at"] = false, now
		case "reset":
			secret, err := newDeliverySecret()
			if err != nil {
				return err
			}
			changes["secret"] = secret
		}
		if err := tx.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).
			Model(&code).Updates(changes).Error; err != nil {
			return err
		}
		if !revoke {
			return nil
		}
		if err := tx.Model(&model.UploadSession{}).
			Where("delivery_id = ? AND state IN ?", id, []string{UploadUploading, UploadVerifying}).
			Updates(map[string]interface{}{"state": UploadCancelled, "cleanup_pending": true,
				"retain_until": now.Add(UploadResultRetention)}).Error; err != nil {
			return err
		}
		return tx.Model(&model.StorageReservation{}).Where("delivery_id = ?", id).Update("delivery_active", false).Error
	})
	if err != nil {
		return nil, err
	}
	if revoke {
		cancelDeliveryOperations(db, id)
	}
	return GetDeliveryCode(db, id)
}
