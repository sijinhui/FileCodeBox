package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"

	"gorm.io/gorm"
)

const (
	UploadProtocolVersion  = 2
	UploadAbsoluteLifetime = 72 * time.Hour
	UploadResultRetention  = 7 * 24 * time.Hour
	UploadInitWindow       = 15 * time.Minute
	UploadClockSkew        = 5 * time.Minute

	UploadUploading = "uploading"
	UploadVerifying = "verifying"
	UploadReady     = "ready"
	UploadCancelled = "cancelled"
	UploadExpired   = "expired"
	UploadFailed    = "failed"
)

var (
	ErrUploadUpgradeRequired = errors.New("上传协议已更新，请刷新页面后重新上传；旧会话不能仅凭文件指纹恢复")
	ErrUploadCredential      = errors.New("上传会话凭证无效")
	ErrUploadConflict        = errors.New("上传会话参数或已确认分片内容不一致")
	ErrUploadExpired         = errors.New("上传会话或结果保留期已到期，请明确发起新的上传")
	ErrUploadCancelled       = errors.New("上传已终止")
	ErrUploadCompleted       = errors.New("上传已完成，请使用分享管理功能撤回")
	ErrUploadForbidden       = errors.New("当前上传授权已失效")
	ErrChunkDisabled         = errors.New("管理员已关闭新建分片上传")
	ErrFirstChunkRequired    = errors.New("请先上传并校验第一个分片")
	ErrUploadSizePolicy      = errors.New("文件大小超过当前限制")
	ErrUploadExpiryPolicy    = errors.New("当前配置不允许该过期时间类型或数值")
)

type uploadCredentialKey struct{}
type uploadPolicyKey struct{}
type uploadCommitPolicyKey struct{}
type uploadPublishedKey struct{}

// WithUploadCredential accepts a capability, not an administrator identity.
// HTTP callers supply it in X-Upload-Token; it must never appear in a URL.
func WithUploadCredential(ctx context.Context, credential string) context.Context {
	return context.WithValue(ctx, uploadCredentialKey{}, credential)
}

// WithUploadPolicy lets long writes recheck the live configuration and upload
// authorization immediately before durable progress or publication is committed.
func WithUploadPolicy(ctx context.Context, policy func() (config.DynamicConfig, error)) context.Context {
	return context.WithValue(ctx, uploadPolicyKey{}, policy)
}

// WithUploadCommitPolicy holds a consistent configuration through a short
// database commit. Callbacks must not reacquire the same configuration lock.
func WithUploadCommitPolicy(ctx context.Context, policy func(func(config.DynamicConfig) error) error) context.Context {
	return context.WithValue(ctx, uploadCommitPolicyKey{}, policy)
}

func withUploadCommitPolicy(ctx context.Context, fallback config.DynamicConfig, action func(config.DynamicConfig) error) error {
	if policy, ok := ctx.Value(uploadCommitPolicyKey{}).(func(func(config.DynamicConfig) error) error); ok {
		return policy(action)
	}
	cfg, err := currentUploadConfig(ctx, fallback)
	if err != nil {
		return err
	}
	return action(cfg)
}

// A collection already owns the configuration lock and database transaction.
func withFixedUploadPolicy(ctx context.Context, cfg config.DynamicConfig) context.Context {
	ctx = WithUploadPolicy(ctx, func() (config.DynamicConfig, error) { return cfg, nil })
	return WithUploadCommitPolicy(ctx, func(action func(config.DynamicConfig) error) error { return action(cfg) })
}

func WithUploadPublished(ctx context.Context, published func()) context.Context {
	return context.WithValue(ctx, uploadPublishedKey{}, published)
}

func notifyUploadPublished(ctx context.Context) {
	if published, ok := ctx.Value(uploadPublishedKey{}).(func()); ok {
		published()
	}
}

func currentUploadConfig(ctx context.Context, fallback config.DynamicConfig) (config.DynamicConfig, error) {
	if policy, ok := ctx.Value(uploadPolicyKey{}).(func() (config.DynamicConfig, error)); ok {
		return policy()
	}
	if _, provided := DeliveryAuthorizationFrom(ctx); provided {
		return fallback, nil
	}
	if fallback.OpenUpload != 1 {
		return fallback, ErrUploadForbidden
	}
	return fallback, nil
}

// The issuance time prevents a pruned idempotency key from creating a new
// upload. Its 32 random bytes provide the capability's entropy; time is public.
// The client saves v2.<Unix milliseconds>.<64 lowercase hex characters> before
// the first request, so a lost initialization response is recoverable.
func uploadIdentity(ctx context.Context) (digest string, issued time.Time, err error) {
	raw, _ := ctx.Value(uploadCredentialKey{}).(string)
	if raw == "" {
		return "", time.Time{}, ErrUploadUpgradeRequired
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] != "v2" || len(parts[1]) != 13 || len(parts[2]) != 64 {
		return "", time.Time{}, ErrUploadCredential
	}
	if _, err := hex.DecodeString(parts[2]); err != nil || parts[2] != strings.ToLower(parts[2]) {
		return "", time.Time{}, ErrUploadCredential
	}
	stamp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", time.Time{}, ErrUploadCredential
	}
	issued = time.UnixMilli(stamp).UTC()
	if issued.After(time.Now().UTC().Add(UploadClockSkew)) {
		return "", time.Time{}, ErrUploadCredential
	}
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:]), issued, nil
}

func getUploadSession(ctx context.Context, db *gorm.DB, uploadID, kind string) (*model.UploadSession, error) {
	digest, issued, err := uploadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	var session model.UploadSession
	if err := db.Where("upload_id = ? AND kind = ?", uploadID, kind).Take(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if time.Since(issued) >= UploadInitWindow {
				return nil, ErrUploadExpired
			}
			return nil, ErrUploadCredential
		}
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(digest), []byte(session.CredentialHash)) != 1 {
		return nil, ErrUploadCredential
	}
	if !session.RetainUntil.After(time.Now().UTC()) {
		return nil, ErrUploadExpired
	}
	return &session, nil
}

func effectiveUploadState(session *model.UploadSession, now time.Time) string {
	if (session.State == UploadUploading || session.State == UploadVerifying) &&
		(!session.IdleExpiresAt.After(now) || !session.AbsoluteExpiresAt.After(now)) {
		return UploadExpired
	}
	return session.State
}

func requireActiveUpload(session *model.UploadSession) error {
	switch effectiveUploadState(session, time.Now().UTC()) {
	case UploadUploading, UploadVerifying:
		return nil
	case UploadReady:
		return ErrUploadCompleted
	case UploadExpired:
		return ErrUploadExpired
	default:
		return ErrUploadCancelled
	}
}

func uploadDeadline(now time.Time, idle time.Duration, absolute time.Time) time.Time {
	deadline := now.Add(idle)
	if deadline.After(absolute) {
		deadline = absolute
	}
	return deadline
}

func markUploadTerminal(db *gorm.DB, session *model.UploadSession, state string) error {
	now := time.Now().UTC()
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockQuota(tx, session.Kind+":"+session.UploadID); err != nil {
			return err
		}
		result := tx.Model(&model.UploadSession{}).
			Where("id = ? AND state IN ?", session.ID, []string{UploadUploading, UploadVerifying}).
			Updates(map[string]interface{}{"state": state, "cleanup_pending": true, "retain_until": now.Add(UploadResultRetention)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrUploadConflict
		}
		if err := tx.Model(&model.PickupReservation{}).Where("upload_id = ?", session.UploadID).Updates(map[string]interface{}{"state": state, "retain_until": now.Add(UploadResultRetention)}).Error; err != nil {
			return err
		}
		return releaseDeliverySlot(tx, session)
	})
	if err != nil {
		return err
	}
	session.State, session.CleanupPending, session.RetainUntil = state, true, now.Add(UploadResultRetention)
	return nil
}
