package hash

import (
	"strings"
	"testing"
)

func TestScryptPasswordHashAndVerify(t *testing.T) {
	password := "my_secret_admin_pass"
	hashed, err := HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}

	if !strings.HasPrefix(hashed, "scrypt$16384$8$1$") {
		t.Fatalf("unexpected hash format: %s", hashed)
	}

	// 验证正确密码
	if !VerifyPassword(password, hashed) {
		t.Fatal("password verification failed for correct password")
	}

	// 验证错误密码
	if VerifyPassword("wrong_password", hashed) {
		t.Fatal("password verification should fail for wrong password")
	}

	// 验证旧版 sha256 格式
	legacySha256 := "sha256$salt123$bb3a2eca7cd6383d4914586d14b5976e511591216745de8a810a3a2f887868d7" // sha256("salt123" + "admin")
	if !VerifyPassword("admin", legacySha256) {
		t.Fatal("legacy sha256 verification failed")
	}

	// 验证历史明文格式
	if !VerifyPassword("plaintext_pass", "plaintext_pass") {
		t.Fatal("plaintext verification failed")
	}
}
