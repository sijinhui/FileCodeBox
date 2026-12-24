package token

import (
	"testing"
)

func TestSelectToken(t *testing.T) {
	code := "12345"
	secret := "test_secret_123"

	// 生成当前窗口 token
	tok := GetSelectToken(code, secret, 0)
	if tok == "" {
		t.Fatal("generated token is empty")
	}

	// 验证应该通过
	if !VerifySelectToken(tok, code, secret) {
		t.Fatal("verification failed for valid token")
	}

	// 错误 code 应该失败
	if VerifySelectToken(tok, "54321", secret) {
		t.Fatal("verification should fail for wrong code")
	}

	// 错误 secret 应该失败
	if VerifySelectToken(tok, code, "wrong_secret") {
		t.Fatal("verification should fail for wrong secret")
	}

	// 验证 offset=1 (上一窗口) 生成的 token 也应该被校验通过（边界容差）
	tokPrev := GetSelectToken(code, secret, 1)
	if !VerifySelectToken(tokPrev, code, secret) {
		t.Fatal("verification failed for offset=1 token")
	}
}

func TestAdminJWT(t *testing.T) {
	secret := "jwt_secret_key_abcdef"
	tok, exp, err := CreateAdminToken(secret, 3600)
	if err != nil {
		t.Fatalf("CreateAdminToken failed: %v", err)
	}
	if exp <= 0 || tok == "" {
		t.Fatal("invalid token or exp")
	}

	claims, err := VerifyAdminToken(tok, secret)
	if err != nil {
		t.Fatalf("VerifyAdminToken failed: %v", err)
	}
	if !claims.IsAdmin {
		t.Fatal("expected IsAdmin to be true")
	}

	// 错误 secret 验证应该失败
	_, err = VerifyAdminToken(tok, "wrong_jwt_secret")
	if err == nil {
		t.Fatal("expected error with wrong secret")
	}
}
