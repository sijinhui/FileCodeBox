package admin

import (
	"net/http"
	"strings"

	"filecodebox/internal/api/middleware"
	"filecodebox/internal/config"
	"filecodebox/internal/passkey"
	"filecodebox/internal/service"
	"filecodebox/pkg/hash"
	"filecodebox/pkg/response"
	"filecodebox/pkg/token"

	"filecodebox/internal/api/httpx"
	wa "github.com/go-webauthn/webauthn/webauthn"
	"gorm.io/gorm"
)

type AuthHandler struct {
	rp     *wa.WebAuthn
	flows  ceremonies
	db     *gorm.DB
	cfgMgr *config.ConfigManager
}

func NewAuthHandler(db *gorm.DB, cfgMgr *config.ConfigManager) *AuthHandler {
	return &AuthHandler{db: db, cfgMgr: cfgMgr}
}

type LoginRequest struct {
	Password string `json:"password" binding:"required"`
}

// Login 处理 POST /admin/login 管理员密码登录
func (h *AuthHandler) Login(c *httpx.Context) {
	if h.cfgMgr.Get().Passkeys != nil {
		c.JSON(403, response.Error(403, "已禁用密码登录，请使用通行密钥"))
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var req LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	ip := middleware.GetClientIP(c)
	cfg := h.cfgMgr.Get()

	// 密码校验 (兼容 scrypt, sha256 与历史明文)
	if !hash.VerifyPassword(req.Password, cfg.AdminToken) {
		middleware.RecordIPAction("login", ip)
		c.JSON(http.StatusUnauthorized, response.Error(401, "密码错误"))
		return
	}

	// 透明升级重哈希为 scrypt
	if hash.PasswordNeedsRehash(cfg.AdminToken) {
		if newHashed, err := hash.HashPassword(req.Password); err == nil {
			_ = service.UpdateAdminConfig(h.db, h.cfgMgr, map[string]interface{}{
				"admin_token": newHashed,
			})
			cfg = h.cfgMgr.Get()
		}
	}

	expiresIn := cfg.AdminSessionExpire
	if expiresIn <= 0 {
		expiresIn = 2592000 // 默认 30 天
	}

	tokenStr, exp, err := token.CreateAdminToken(cfg.JWTSecret, expiresIn, cfg.AdminToken)
	if err != nil {
		c.JSON(http.StatusInternalServerError, response.Error(500, "生成登录凭据失败"))
		return
	}

	c.JSON(http.StatusOK, response.Success(httpx.H{
		"id":         "admin",
		"username":   "admin",
		"token":      tokenStr,
		"token_type": "Bearer",
		"expires_at": exp,
		"expires_in": expiresIn,
	}))
}

// Verify 处理 GET /admin/verify 校验管理员 Token 并返回会话详情
func (h *AuthHandler) Verify(c *httpx.Context) {
	claimsVal, exists := c.Get("admin_claims")
	if !exists {
		c.JSON(http.StatusUnauthorized, response.Error(401, "未授权或授权校验失败"))
		return
	}
	claims, ok := claimsVal.(*token.AdminClaims)
	if !ok || claims == nil {
		c.JSON(http.StatusUnauthorized, response.Error(401, "未授权或授权校验失败"))
		return
	}

	authHeader := c.GetHeader("Authorization")
	tokenStr := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))

	var exp int64
	if claims.ExpiresAt != nil {
		exp = claims.ExpiresAt.Unix()
	}

	c.JSON(http.StatusOK, response.Success(httpx.H{
		"id":         "admin",
		"username":   "admin",
		"token":      tokenStr,
		"token_type": "Bearer",
		"expires_at": exp,
	}))
}

// Logout 处理 POST /admin/logout 退出管理员登录
func (h *AuthHandler) Logout(c *httpx.Context) {
	if h.cfgMgr.Get().Passkeys != nil {
		if err := h.mutate(func(cfg *config.DynamicConfig, _ *gorm.DB) error {
			delete(cfg.Passkeys.Sessions, passkey.Digest(bearer(c)))
			return nil
		}); err != nil {
			c.JSON(500, response.Error(500, "无法注销会话"))
			return
		}
	}
	c.JSON(http.StatusOK, response.Success(httpx.H{"ok": true}))
}

func (h *AuthHandler) ConfigurePasskeys() error {
	a := h.cfgMgr.Get().Passkeys
	if a == nil {
		return nil
	}
	rp, err := a.RelyingParty()
	h.rp = rp
	return err
}
