package service

import (
	"context"
	"errors"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/pkg/token"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var (
	ErrDeliveryInvalid  = errors.New("寄件码已失效、停用或归档")
	ErrDeliveryQuota    = errors.New("寄件次数已用完或已被进行中的上传预留")
	ErrDeliverySession  = errors.New("寄件授权与上传会话不匹配")
	ErrDeliveryBackend  = errors.New("当前存储暂不支持寄件码，请联系管理员使用 Local 存储")
	ErrDeliveryInput    = errors.New("请填写有效期限、正整数次数和不超过 240 字的备注")
	ErrDeliveryLimit    = errors.New("次数上限不能低于已用次数与有效上传预留之和")
	ErrDeliveryArchived = errors.New("已归档寄件码只读，请创建新的寄件码")
)

type DeliveryAuthorization struct {
	ID       uint
	Version  int64
	Deadline time.Time
}

type deliveryAuthorizationKey struct{}

func WithDeliveryAuthorization(ctx context.Context, auth DeliveryAuthorization) context.Context {
	return context.WithValue(ctx, deliveryAuthorizationKey{}, auth)
}

func DeliveryAuthorizationFrom(ctx context.Context) (DeliveryAuthorization, bool) {
	auth, ok := ctx.Value(deliveryAuthorizationKey{}).(DeliveryAuthorization)
	return auth, ok
}

func DeliveryAuthorizationForClaims(claims *token.DeliveryClaims) DeliveryAuthorization {
	return DeliveryAuthorization{ID: claims.DeliveryID, Version: claims.Version, Deadline: time.Unix(claims.Deadline, 0).UTC()}
}

// Never SELECT a readable secret on ordinary auth, status or list requests.
func ValidateDeliveryAuthorization(db *gorm.DB, auth DeliveryAuthorization) (*model.DeliveryCode, error) {
	now := time.Now().UTC()
	if auth.ID == 0 || auth.Version <= 0 || !auth.Deadline.After(now) {
		return nil, ErrDeliveryInvalid
	}
	var code model.DeliveryCode
	err := db.Omit("secret").Where("id = ?", auth.ID).Take(&code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrDeliveryInvalid
	}
	if err != nil {
		return nil, err
	}
	if !code.Enabled || code.ArchivedAt != nil || code.AuthVersion != auth.Version || !code.ExpiresAt.After(now) {
		return nil, ErrDeliveryInvalid
	}
	return &code, nil
}

func requireDeliverySession(ctx context.Context, db *gorm.DB, state *model.UploadSession) error {
	if state.CollectionID != "" && state.State != UploadReady && ctx.Value(collectionKey{}) != state.CollectionID {
		if err := requireCollectionUpload(db, state); err != nil {
			return err
		}
	}
	auth, provided := DeliveryAuthorizationFrom(ctx)
	if state.DeliveryID == nil {
		if provided {
			return ErrDeliverySession
		}
		return nil
	}
	if !provided || auth.ID != *state.DeliveryID || auth.Version != state.DeliveryVersion {
		return ErrDeliverySession
	}
	_, err := ValidateDeliveryAuthorization(db, auth)
	return err
}

func bindDeliverySession(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, state *model.UploadSession) error {
	auth, provided := DeliveryAuthorizationFrom(ctx)
	if !provided {
		return nil
	}
	if cfg.FileStorage != "local" {
		return ErrDeliveryBackend
	}
	code, err := ValidateDeliveryAuthorization(db, auth)
	if err != nil {
		return err
	}
	state.DeliveryID, state.DeliveryVersion = &auth.ID, auth.Version
	state.AbsoluteExpiresAt = minTime(state.AbsoluteExpiresAt, auth.Deadline, code.ExpiresAt)
	state.IdleExpiresAt = minTime(state.IdleExpiresAt, state.AbsoluteExpiresAt)
	state.RetainUntil = state.AbsoluteExpiresAt.Add(UploadResultRetention)
	return nil
}

type DeliveryAccess struct {
	MaxFileSize            int64     `json:"max_file_size"`
	AllowedFileTypes       []string  `json:"allowed_file_types"`
	GlobalAllowedFileTypes []string  `json:"global_allowed_file_types"`
	DeliveryID             uint      `json:"delivery_id"`
	AuthVersion            int64     `json:"auth_version"`
	AccessToken            string    `json:"access_token"`
	AccessExpiresAt        time.Time `json:"access_expires_at"`
	GrantExpiresAt         time.Time `json:"grant_expires_at"`
	Remaining              int64     `json:"remaining"`
}

func deliveryAccess(db *gorm.DB, cfg config.DynamicConfig, auth DeliveryAuthorization) (*DeliveryAccess, error) {
	code, err := ValidateDeliveryAuthorization(db, auth)
	if err != nil {
		return nil, err
	}
	// An edit can shorten a grant; extending the code never extends it.
	auth.Deadline = minTime(auth.Deadline, code.ExpiresAt)
	access, expires, err := token.CreateDeliveryToken(cfg.JWTSecret, auth.ID, auth.Version, auth.Deadline)
	if err != nil {
		return nil, err
	}
	reserved, err := countDeliveryReservations(db, code, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	maximum := cfg.UploadSize
	if code.MaxFileSize > 0 {
		maximum = min(maximum, code.MaxFileSize)
	}
	return &DeliveryAccess{MaxFileSize: maximum, AllowedFileTypes: append([]string{}, code.AllowedFileTypes...), GlobalAllowedFileTypes: append([]string{}, cfg.AllowedFileTypes...), DeliveryID: code.ID, AuthVersion: code.AuthVersion, AccessToken: access,
		AccessExpiresAt: expires, GrantExpiresAt: auth.Deadline.Truncate(time.Second),
		Remaining: max(0, int64(code.MaxCount-code.UsedCount)-reserved)}, nil
}

func ExchangeDeliveryCode(db *gorm.DB, cfg config.DynamicConfig, secret string) (*DeliveryAccess, error) {
	if cfg.FileStorage != "local" {
		return nil, ErrDeliveryBackend
	}
	if len(secret) != 43 {
		return nil, ErrDeliveryInvalid
	}
	var code model.DeliveryCode
	// GORM's normal error/slow-query logger interpolates bound values. Never
	// allow the readable secret into that logger, including failed lookups.
	err := db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)}).
		Select("id", "auth_version", "expires_at").Where("secret = ?", secret).Take(&code).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrDeliveryInvalid
	}
	if err != nil {
		return nil, err
	}
	return deliveryAccess(db, cfg, DeliveryAuthorization{ID: code.ID, Version: code.AuthVersion, Deadline: code.ExpiresAt})
}

func RefreshDeliveryAccess(db *gorm.DB, cfg config.DynamicConfig, raw string) (*DeliveryAccess, error) {
	claims, err := token.VerifyDeliveryToken(raw, cfg.JWTSecret, true)
	if err != nil {
		return nil, err
	}
	return deliveryAccess(db, cfg, DeliveryAuthorizationForClaims(claims))
}
