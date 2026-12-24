package codegen

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// GenerateNumberCode 生成 5 位安全随机数字 (10000~99999)
func GenerateNumberCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(90000))
	if err != nil {
		return "", fmt.Errorf("failed to generate random number: %w", err)
	}
	return fmt.Sprintf("%05d", n.Int64()+10000), nil
}

// GenerateSecretCode 生成 5 位大写英数组合随机取件码
func GenerateSecretCode() (string, error) {
	result := make([]byte, 5)
	charsetLen := big.NewInt(int64(len(charset)))
	for i := 0; i < 5; i++ {
		idx, err := rand.Int(rand.Reader, charsetLen)
		if err != nil {
			return "", fmt.Errorf("failed to generate random char: %w", err)
		}
		result[i] = charset[idx.Int64()]
	}
	return string(result), nil
}

// GenerateCode 根据风格生成提取码: "number" 为纯数字，其余为英数字符
func GenerateCode(style string) (string, error) {
	if style == "number" || style == "num" {
		return GenerateNumberCode()
	}
	return GenerateSecretCode()
}
