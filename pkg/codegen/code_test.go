package codegen

import (
	"regexp"
	"testing"
)

func TestGenerateNumberCode(t *testing.T) {
	code, err := GenerateNumberCode()
	if err != nil {
		t.Fatalf("GenerateNumberCode failed: %v", err)
	}
	if len(code) != 5 {
		t.Errorf("expected 5 digits, got %d: %s", len(code), code)
	}
	matched, _ := regexp.MatchString(`^\d{5}$`, code)
	if !matched {
		t.Errorf("expected 5 digits only, got %s", code)
	}
}

func TestGenerateSecretCode(t *testing.T) {
	code, err := GenerateSecretCode()
	if err != nil {
		t.Fatalf("GenerateSecretCode failed: %v", err)
	}
	if len(code) != 5 {
		t.Errorf("expected 5 chars, got %d: %s", len(code), code)
	}
	matched, _ := regexp.MatchString(`^[A-Z0-9]{5}$`, code)
	if !matched {
		t.Errorf("expected 5 alphanumeric uppercase chars, got %s", code)
	}
}
