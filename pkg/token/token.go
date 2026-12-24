package token

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// GetSelectToken 计算下载防盗链签名 Token
// 采用与原版一致的算法: sha256(f"{code}{time_factor}000{token}")
// 每个时间窗口 1000 秒，offset 为窗口偏移量 (0 代表当前窗口，1 代表上一窗口)
func GetSelectToken(code string, secret string, offset int) string {
	if secret == "" {
		return ""
	}
	timeFactor := int64(time.Now().Unix()/1000) - int64(offset)
	raw := fmt.Sprintf("%s%d000%s", code, timeFactor, secret)
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

// VerifySelectToken 校验下载 Token，同时接受当前窗口与上一窗口，使用常量时间比对防御时序侧信道
func VerifySelectToken(key string, code string, secret string) bool {
	if key == "" || code == "" || secret == "" {
		return false
	}
	// 计算当前窗口与前一窗口的候选 token
	candidate0 := GetSelectToken(code, secret, 0)
	candidate1 := GetSelectToken(code, secret, 1)

	// 使用 subtle.ConstantTimeCompare 避免时序分析攻击
	match0 := subtle.ConstantTimeCompare([]byte(key), []byte(candidate0)) == 1
	match1 := subtle.ConstantTimeCompare([]byte(key), []byte(candidate1)) == 1
	return match0 || match1
}

// AdminClaims 管理员 JWT Claims
type AdminClaims struct {
	IsAdmin    bool   `json:"is_admin"`
	Username   string `json:"username"`
	TokenGuard string `json:"tg,omitempty"`
	jwt.RegisteredClaims
}

func adminTokenGuard(adminTokenHash string) string {
	if adminTokenHash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("fcb-admin-guard:" + adminTokenHash))
	return hex.EncodeToString(sum[:8])
}

// CreateAdminToken 创建管理员登录 JWT Token
func CreateAdminToken(secret string, expiresInSeconds int, adminTokens ...string) (string, int64, error) {
	if secret == "" {
		return "", 0, errors.New("jwt secret is empty")
	}
	now := time.Now()
	exp := now.Add(time.Duration(expiresInSeconds) * time.Second)
	var guard string
	if len(adminTokens) > 0 {
		guard = adminTokenGuard(adminTokens[0])
	}

	claims := AdminClaims{
		IsAdmin:    true,
		Username:   "admin",
		TokenGuard: guard,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        rand.Text(),
			ExpiresAt: jwt.NewNumericDate(exp),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			Issuer:    "filecodebox",
			Subject:   "admin",
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signedToken, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", 0, err
	}
	return signedToken, exp.Unix(), nil
}

// VerifyAdminToken 验证管理员 JWT Token 并返回 Claims
func VerifyAdminToken(tokenString string, secret string, adminTokens ...string) (*AdminClaims, error) {
	if secret == "" {
		return nil, errors.New("jwt secret is empty")
	}
	parsedToken, err := jwt.ParseWithClaims(tokenString, &AdminClaims{}, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	})
	if err != nil {
		return nil, err
	}

	if claims, ok := parsedToken.Claims.(*AdminClaims); ok && parsedToken.Valid {
		if !claims.IsAdmin {
			return nil, errors.New("not an admin token")
		}
		if len(adminTokens) > 0 && adminTokens[0] != "" {
			expected := adminTokenGuard(adminTokens[0])
			if claims.TokenGuard != "" && subtle.ConstantTimeCompare([]byte(claims.TokenGuard), []byte(expected)) != 1 {
				return nil, errors.New("admin credentials changed")
			}
		}
		return claims, nil
	}

	return nil, errors.New("invalid token")
}

// GenerateJWTSecret 生成符合安全性要求的高强度随机 JWT Secret (48字节 urlsafe-base64)
func GenerateJWTSecret() string {
	b := make([]byte, 48)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// IsPlaceholderSecret 识别早期版本的公开模板密钥，升级时必须轮换。
func IsPlaceholderSecret(secret string) bool {
	switch strings.TrimSpace(secret) {
	case "", "filecodebox_default_secret_key_change_me", "change_this_to_a_random_secret_string":
		return true
	default:
		return false
	}
}
