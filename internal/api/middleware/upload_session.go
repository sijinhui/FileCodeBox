package middleware

import (
	"net/http"
	"strings"

	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"filecodebox/pkg/token"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

// UploadSessionProtocol only attaches the client's capability. Status/cancel
// remain available to its holder after ordinary upload authorization expires.
func UploadSessionProtocol(db *gorm.DB, cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		c.Header("Cache-Control", "no-store")
		if c.GetHeader("X-Upload-Protocol") != "2" {
			body := response.Error(426, service.ErrUploadUpgradeRequired.Error())
			body.ErrorCode = "UPLOAD_PROTOCOL_REQUIRED"
			c.AbortWithStatusJSON(426, body)
			return
		}
		attachUploadPolicy(c, db, cfgMgr)
		c.Next()
	}
}

// Parse short access tokens once per HTTP request. Long transfers recheck the
// grant/version, not the short token's expiry; they keep the original deadline.
func attachUploadPolicy(c *httpx.Context, db *gorm.DB, cfgMgr *config.ConfigManager) func() (config.DynamicConfig, error) {
	if existing, ok := c.Get("upload_policy"); ok {
		return existing.(func() (config.DynamicConfig, error))
	}
	authorization := c.GetHeader("Authorization")
	_, explicitDelivery := c.Request.Header[http.CanonicalHeaderKey("X-Delivery-Token")]
	ctx := service.WithUploadCredential(c.Request.Context(), c.GetHeader("X-Upload-Token"))
	ctx = service.WithManagementCredential(ctx, c.GetHeader("X-Management-Token"))
	var delivery service.DeliveryAuthorization
	var deliveryErr error
	if explicitDelivery {
		claims, err := token.VerifyDeliveryToken(c.GetHeader("X-Delivery-Token"), cfgMgr.Get().JWTSecret, false)
		deliveryErr = err
		if err == nil {
			delivery = service.DeliveryAuthorizationForClaims(claims)
			ctx = service.WithDeliveryAuthorization(ctx, delivery)
		}
	}
	check := func(cfg config.DynamicConfig) error {
		if explicitDelivery {
			if deliveryErr != nil {
				return deliveryErr
			}
			_, err := service.ValidateDeliveryAuthorization(db, delivery)
			return err
		}
		if cfg.OpenUpload == 1 {
			return nil
		}
		if strings.HasPrefix(authorization, "Bearer ") {
			claims, err := token.VerifyAdminToken(strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer ")), cfg.JWTSecret, cfg.AdminToken)
			if err == nil && claims.IsAdmin {
				return nil
			}
		}
		return service.ErrUploadForbidden
	}
	policy := func() (config.DynamicConfig, error) {
		cfg := cfgMgr.Get()
		return cfg, check(cfg)
	}
	ctx = service.WithUploadPolicy(ctx, policy)
	ctx = service.WithUploadCommitPolicy(ctx, func(action func(config.DynamicConfig) error) error {
		return cfgMgr.WithSnapshot(func(cfg config.DynamicConfig) error {
			if err := check(cfg); err != nil {
				return err
			}
			return action(cfg)
		})
	})
	ip := GetClientIP(c)
	ctx = service.WithUploadPublished(ctx, func() { RecordIPAction("upload", ip) })
	c.Request = c.Request.WithContext(ctx)
	c.Set("upload_policy", policy)
	return policy
}
