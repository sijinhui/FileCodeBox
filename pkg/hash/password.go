package hash

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"filecodebox/internal/memory"
	"golang.org/x/crypto/scrypt"
)

const (
	scryptN      = 16384 // 2**14
	scryptR      = 8
	scryptP      = 1
	scryptKeyLen = 64
)

// A standard scrypt call needs 16 MiB of scratch space. Avoid overlapping
// allocations during bursts of logins without changing any hash parameters.
var scryptMu sync.Mutex

func deriveKey(password, salt string, n, r, p, size int) ([]byte, error) {
	if memory.Constrained() {
		scryptMu.Lock()
		defer scryptMu.Unlock()
		// The next verification should not have to coexist with this scratch
		// space. Only force collection on memory-constrained instances.
		defer debug.FreeOSMemory()
	}
	return scrypt.Key([]byte(password), []byte(salt), n, r, p, size)
}

// HashPassword 对密码进行 scrypt 哈希，格式与 Python 官方保持一致:
// scrypt$<n>$<r>$<p>$<salt>$<hash>
func HashPassword(password string) (string, error) {
	saltBytes := make([]byte, 16)
	if _, err := rand.Read(saltBytes); err != nil {
		return "", err
	}
	salt := hex.EncodeToString(saltBytes)

	derivedKey, err := deriveKey(password, salt, scryptN, scryptR, scryptP, scryptKeyLen)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s", scryptN, scryptR, scryptP, salt, hex.EncodeToString(derivedKey)), nil
}

// VerifyPassword 校验密码，支持三种格式:
// 1. scrypt: scrypt$n$r$p$salt$hash (现行标准)
// 2. sha256: sha256$salt$hash (历史兼容)
// 3. plaintext: 明文直接比对 (最早版本兼容)
func VerifyPassword(password, storedHash string) bool {
	if storedHash == "" {
		return false
	}

	if strings.HasPrefix(storedHash, "scrypt$") {
		parts := strings.Split(storedHash, "$")
		if len(parts) != 6 {
			return false
		}
		n, err := strconv.Atoi(parts[1])
		if err != nil {
			return false
		}
		r, err := strconv.Atoi(parts[2])
		if err != nil {
			return false
		}
		p, err := strconv.Atoi(parts[3])
		if err != nil {
			return false
		}
		salt := parts[4]
		expectedHex := parts[5]

		keyLen := len(expectedHex) / 2
		// Cap resource use before processing a legacy hash supplied through configuration.
		if keyLen < 16 || keyLen > 128 || n < 2 || n > 1<<18 || r < 1 || r > 32 || p < 1 || p > 8 || n*r > 1<<20 {
			return false
		}

		derivedKey, err := deriveKey(password, salt, n, r, p, keyLen)
		if err != nil {
			return false
		}

		actualHex := hex.EncodeToString(derivedKey)
		return subtle.ConstantTimeCompare([]byte(actualHex), []byte(expectedHex)) == 1
	}

	if strings.HasPrefix(storedHash, "sha256$") {
		parts := strings.Split(storedHash, "$")
		if len(parts) != 3 {
			return false
		}
		salt := parts[1]
		expectedHash := parts[2]
		h := sha256.Sum256([]byte(salt + password))
		actualHash := hex.EncodeToString(h[:])
		return subtle.ConstantTimeCompare([]byte(actualHash), []byte(expectedHash)) == 1
	}

	// 历史明文对比
	return subtle.ConstantTimeCompare([]byte(password), []byte(storedHash)) == 1
}

// PasswordNeedsRehash 检查旧口令是否需要升级为 scrypt
func PasswordNeedsRehash(storedHash string) bool {
	return !strings.HasPrefix(storedHash, "scrypt$")
}

// IsPasswordHashed 判断字符串是否已经是格式合法的已哈希口令（scrypt 或 sha256）
func IsPasswordHashed(token string) bool {
	if strings.HasPrefix(token, "scrypt$") {
		parts := strings.Split(token, "$")
		if len(parts) != 6 || parts[4] == "" || len(parts[5]) < 32 || len(parts[5])%2 != 0 {
			return false
		}
		n, errN := strconv.Atoi(parts[1])
		r, errR := strconv.Atoi(parts[2])
		p, errP := strconv.Atoi(parts[3])
		if errN != nil || errR != nil || errP != nil || n <= 1 || (n&(n-1)) != 0 || r <= 0 || p <= 0 {
			return false
		}
		_, errSalt := hex.DecodeString(parts[4])
		_, errHash := hex.DecodeString(parts[5])
		return errSalt == nil && errHash == nil
	}
	if strings.HasPrefix(token, "sha256$") {
		parts := strings.Split(token, "$")
		if len(parts) != 3 || parts[1] == "" || len(parts[2]) != 64 {
			return false
		}
		_, errHash := hex.DecodeString(parts[2])
		return errHash == nil
	}
	return false
}
