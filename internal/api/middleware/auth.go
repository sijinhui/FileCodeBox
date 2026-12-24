package middleware

import (
	"net/http"
	"strings"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"filecodebox/pkg/token"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

// RequireUploadAuth accepts a current delivery grant, an administrator, or an
// open guest policy. An explicit delivery header never falls back to another role.
func RequireUploadAuth(db *gorm.DB, cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		c.Header("Cache-Control", "no-store")
		policy := attachUploadPolicy(c, db, cfgMgr)
		if _, err := policy(); err != nil {
			upload.Error(c, err)
			c.Abort()
			return
		}
		if _, delivery := service.DeliveryAuthorizationFrom(c.Request.Context()); delivery && c.GetHeader("X-Upload-Protocol") != "2" {
			upload.Error(c, service.ErrUploadUpgradeRequired)
			c.Abort()
			return
		}
		c.Next()
	}
}

// UploadResultReplayAuth lets capability holders retrieve an already published
// result after ordinary upload authorization expires. The service still checks
// live policy and delivery ownership before reading a body or publishing. An
// explicit delivery header is always validated, even for a result replay.
func UploadResultReplayAuth(db *gorm.DB, cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		c.Header("Cache-Control", "no-store")
		policy := attachUploadPolicy(c, db, cfgMgr)
		if _, explicit := c.Request.Header[http.CanonicalHeaderKey("X-Delivery-Token")]; explicit {
			if _, err := policy(); err != nil {
				upload.Error(c, err)
				c.Abort()
				return
			}
		}
		c.Next()
	}
}

// RequireAdminAuth 严格要求管理员权限的中间件 (用于后台管理接口)
func RequireAdminAuth(cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
			c.AbortWithStatusJSON(401, response.Envelope{
				Code:    401,
				Message: "error",
				Detail:  "未授权或授权校验失败",
			})
			return
		}

		cfg := cfgMgr.Get()
		tokenStr := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		claims, err := token.VerifyAdminToken(tokenStr, cfg.JWTSecret, cfg.AdminToken)
		if err != nil || !claims.IsAdmin {
			c.AbortWithStatusJSON(401, response.Envelope{
				Code:    401,
				Message: "error",
				Detail:  "未授权或授权校验失败",
			})
			return
		}

		c.Set("admin_claims", claims)
		c.Next()
	}
}
