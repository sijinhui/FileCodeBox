package passkey

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSessionAndRecoverySnapshots(t *testing.T) {
	a := New("https://files.example.com")
	codes := a.ResetCodes()
	if len(codes) != 10 || a.CodeIndex(CodeHash(strings.ToLower(strings.ReplaceAll(codes[0], "-", "")))) != 0 {
		t.Fatal("code format")
	}
	secret := rand.Text()
	first, _, err := a.SignIn(secret, 60)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := a.SignIn(secret, 60)
	if err != nil || first == second {
		t.Fatal("expected distinct sessions")
	}
	raw, err := json.Marshal(a)
	if err != nil || strings.Contains(string(raw), first) || strings.Contains(string(raw), codes[0]) {
		t.Fatal("secret serialization")
	}
	b := a.Copy()
	b.ResetCodes()
	delete(b.Sessions, Digest(first))
	if _, err := a.Verify(first, secret); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Verify(first, secret); err == nil || b.CodeIndex(CodeHash(codes[0])) != -1 {
		t.Fatal("revoked session or code accepted")
	}
	if _, err := b.Verify(second, rand.Text()); err == nil {
		t.Fatal("wrong JWT key")
	}
	b.Sessions[Digest(second)] = time.Now().Unix()
	if _, err := b.Verify(second, secret); err == nil {
		t.Fatal("session expired")
	}
	for range 140 {
		if _, _, err := a.SignIn(secret, 60); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.Sessions) != 128 {
		t.Fatal("session limit")
	}
}
