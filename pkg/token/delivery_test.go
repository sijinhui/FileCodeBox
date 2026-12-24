package token

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestDeliveryTokensArePurposeSeparatedAndStrictlySigned(t *testing.T) {
	secret := "token-purpose-test"
	raw, _, err := CreateDeliveryToken(secret, 7, 2, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	claims, err := VerifyDeliveryToken(raw, secret, false)
	if err != nil || claims.DeliveryID != 7 || claims.Version != 2 {
		t.Fatalf("claims: %+v %v", claims, err)
	}
	if _, err := VerifyAdminToken(raw, secret); err == nil {
		t.Fatal("delivery token became admin")
	}
	admin, _, _ := CreateAdminToken(secret, 3600)
	if _, err := VerifyDeliveryToken(admin, secret, true); err == nil {
		t.Fatal("admin token became delivery")
	}
	for _, method := range []*jwt.SigningMethodHMAC{jwt.SigningMethodHS384, jwt.SigningMethodHS512} {
		forged, _ := jwt.NewWithClaims(method, claims).SignedString(deliverySigningKey(secret))
		if _, err := VerifyDeliveryToken(forged, secret, true); err == nil {
			t.Fatal("accepted wrong algorithm")
		}
	}
	claims.Audience = jwt.ClaimStrings{"filecodebox:admin"}
	forged, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(deliverySigningKey(secret))
	if _, err := VerifyDeliveryToken(forged, secret, true); err == nil {
		t.Fatal("accepted wrong audience")
	}
}

func TestDeliveryAccessRenewalCannotResurrectExpiredOriginalGrant(t *testing.T) {
	secret := "token-renewal-test"
	raw, _, _ := CreateDeliveryToken(secret, 1, 1, time.Now().Add(time.Hour))
	claims, _ := VerifyDeliveryToken(raw, secret, false)
	now := time.Now().UTC()
	claims.IssuedAt, claims.NotBefore = jwt.NewNumericDate(now.Add(-2*time.Minute)), jwt.NewNumericDate(now.Add(-2*time.Minute))
	claims.ExpiresAt = jwt.NewNumericDate(now.Add(-time.Minute))
	expired, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(deliverySigningKey(secret))
	if _, err := VerifyDeliveryToken(expired, secret, false); !errors.Is(err, ErrDeliveryAccessExpired) {
		t.Fatal(err)
	}
	if _, err := VerifyDeliveryToken(expired, secret, true); err != nil {
		t.Fatal("short access expiry blocked renewal", err)
	}
	claims.Deadline = now.Add(-30 * time.Second).Unix()
	ended, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(deliverySigningKey(secret))
	if _, err := VerifyDeliveryToken(ended, secret, true); !errors.Is(err, ErrDeliveryToken) {
		t.Fatal("expired original grant revived", err)
	}
}
