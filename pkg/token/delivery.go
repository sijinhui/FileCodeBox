package token

import (
	"crypto/sha256"
	"errors"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const DeliveryAccessLifetime = 5 * time.Minute

var (
	ErrDeliveryToken         = errors.New("寄件授权无效，请重新输入寄件码")
	ErrDeliveryAccessExpired = errors.New("寄件访问凭证需要续期")
)

type DeliveryClaims struct {
	DeliveryID uint  `json:"delivery_id"`
	Version    int64 `json:"auth_version"`
	// This original grant deadline never moves when access tokens are renewed.
	Deadline int64 `json:"grant_deadline"`
	jwt.RegisteredClaims
}

func deliverySigningKey(secret string) []byte {
	key := sha256.Sum256([]byte("filecodebox:delivery:v1\x00" + secret))
	return key[:]
}

func CreateDeliveryToken(secret string, id uint, version int64, deadline time.Time) (string, time.Time, error) {
	now := time.Now().UTC()
	deadline = deadline.UTC().Truncate(time.Second)
	if secret == "" || id == 0 || version <= 0 || !deadline.After(now) {
		return "", time.Time{}, ErrDeliveryToken
	}
	expires := now.Add(DeliveryAccessLifetime).Truncate(time.Second)
	if expires.After(deadline) {
		expires = deadline
	}
	claims := DeliveryClaims{DeliveryID: id, Version: version, Deadline: deadline.Unix(),
		RegisteredClaims: jwt.RegisteredClaims{Issuer: "filecodebox", Subject: strconv.FormatUint(uint64(id), 10),
			Audience: jwt.ClaimStrings{"filecodebox:delivery"}, IssuedAt: jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(expires)}}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(deliverySigningKey(secret))
	return signed, expires, err
}

// Renewal accepts an expired short access token only within its original grant
// deadline. The service must additionally recheck the live code and version.
func VerifyDeliveryToken(raw, secret string, renewal bool) (*DeliveryClaims, error) {
	if secret == "" || raw == "" || len(raw) > 2048 {
		return nil, ErrDeliveryToken
	}
	claims := &DeliveryClaims{}
	parsed, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (interface{}, error) {
		return deliverySigningKey(secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithoutClaimsValidation())
	if err != nil || !parsed.Valid {
		return nil, ErrDeliveryToken
	}
	now := time.Now().UTC()
	if claims.DeliveryID == 0 || claims.Version <= 0 || claims.Issuer != "filecodebox" ||
		claims.Subject != strconv.FormatUint(uint64(claims.DeliveryID), 10) ||
		len(claims.Audience) != 1 || claims.Audience[0] != "filecodebox:delivery" ||
		claims.ExpiresAt == nil || claims.IssuedAt == nil || claims.NotBefore == nil ||
		claims.IssuedAt.After(now) || claims.NotBefore.After(now) ||
		claims.Deadline <= now.Unix() || claims.ExpiresAt.Unix() > claims.Deadline ||
		!claims.ExpiresAt.After(claims.IssuedAt.Time) || claims.ExpiresAt.Sub(claims.IssuedAt.Time) > DeliveryAccessLifetime {
		return nil, ErrDeliveryToken
	}
	if !renewal && !claims.ExpiresAt.After(now) {
		return nil, ErrDeliveryAccessExpired
	}
	return claims, nil
}
