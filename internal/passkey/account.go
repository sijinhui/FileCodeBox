// Package passkey holds the single administrator's WebAuthn credentials and
// revocable sessions. Published accounts are immutable configuration snapshots.
package passkey

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"filecodebox/pkg/token"
	"github.com/go-webauthn/webauthn/protocol"
	wa "github.com/go-webauthn/webauthn/webauthn"
)

const MaxKeys = 32

type Key struct {
	Name       string        `json:"name"`
	Created    int64         `json:"created"`
	LastUsed   int64         `json:"last_used"`
	Credential wa.Credential `json:"credential"`
}

func (k Key) ID() string { return base64.RawURLEncoding.EncodeToString(k.Credential.ID) }

type Account struct {
	Origin   string           `json:"origin"`
	Handle   []byte           `json:"handle"`
	Revision string           `json:"revision"`
	Keys     []Key            `json:"keys"`
	Recovery []string         `json:"recovery"`
	Sessions map[string]int64 `json:"sessions"`
}

func New(origin string) *Account {
	handle := make([]byte, 32)
	rand.Read(handle)
	return &Account{Origin: origin, Handle: handle, Revision: rand.Text()}
}

func (a *Account) Copy() *Account {
	out := *a
	out.Keys = slices.Clone(a.Keys)
	out.Recovery = slices.Clone(a.Recovery)
	out.Sessions = maps.Clone(a.Sessions)
	return &out
}

func (a *Account) WebAuthnID() []byte          { return a.Handle }
func (a *Account) WebAuthnName() string        { return "admin" }
func (a *Account) WebAuthnDisplayName() string { return "FileCodeBox 管理员" }
func (a *Account) WebAuthnCredentials() []wa.Credential {
	result := make([]wa.Credential, 0, len(a.Keys))
	for _, key := range a.Keys {
		result = append(result, key.Credential)
	}
	return result
}

func (a *Account) RelyingParty() (*wa.WebAuthn, error) {
	u, err := url.Parse(a.Origin)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost")) ||
		len(a.Handle) != 32 || a.Revision == "" {
		return nil, errors.New("通行密钥需要固定的 HTTPS 站点来源，开发时可用 http://localhost")
	}
	return wa.New(&wa.Config{RPID: u.Hostname(), RPOrigins: []string{a.Origin}, RPDisplayName: "FileCodeBox",
		AuthenticatorSelection: protocol.AuthenticatorSelection{UserVerification: protocol.VerificationRequired, ResidentKey: protocol.ResidentKeyRequirementRequired},
	})
}

func Digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Each code carries 160 random bits. Separators are for transcription only.
func NewCode() string {
	var raw [20]byte
	rand.Read(raw[:])
	s := base32.StdEncoding.EncodeToString(raw[:])
	var groups []string
	for len(s) > 0 {
		groups = append(groups, s[:4])
		s = s[4:]
	}
	return strings.Join(groups, "-")
}

func CodeHash(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	code = strings.NewReplacer("-", "", " ", "").Replace(code)
	return Digest("filecodebox/recovery/v1/" + code)
}

func (a *Account) ResetCodes() []string {
	codes := make([]string, 10)
	a.Recovery = make([]string, len(codes))
	for i := range codes {
		codes[i] = NewCode()
		a.Recovery[i] = CodeHash(codes[i])
	}
	return codes
}

func (a *Account) CodeIndex(hash string) int {
	for i, v := range a.Recovery {
		if subtle.ConstantTimeCompare([]byte(v), []byte(hash)) == 1 {
			return i
		}
	}
	return -1
}

func (a *Account) SignIn(secret string, lifetime int) (string, int64, error) {
	if lifetime <= 0 {
		lifetime = 30 * 86400
	}
	raw, expires, err := token.CreateAdminToken(secret, lifetime, string(a.Handle))
	if err != nil {
		return "", 0, err
	}
	if a.Sessions == nil {
		a.Sessions = make(map[string]int64)
	}
	now := time.Now().Unix()
	maps.DeleteFunc(a.Sessions, func(_ string, exp int64) bool { return exp <= now })
	if len(a.Sessions) >= 128 {
		var oldest string
		for key, exp := range a.Sessions {
			if oldest == "" || exp < a.Sessions[oldest] {
				oldest = key
			}
		}
		delete(a.Sessions, oldest)
	}
	a.Sessions[Digest(raw)] = expires
	return raw, expires, nil
}

func (a *Account) Verify(raw, secret string) (*token.AdminClaims, error) {
	// An allowlist also invalidates all password-era JWTs on migration.
	if a.Sessions[Digest(raw)] <= time.Now().Unix() {
		return nil, errors.New("管理员会话已失效")
	}
	claims, err := token.VerifyAdminToken(raw, secret, string(a.Handle))
	if err != nil {
		return nil, err
	}
	if claims.TokenGuard == "" || claims.ID == "" || claims.ExpiresAt == nil {
		return nil, errors.New("管理员令牌缺少会话信息")
	}
	return claims, nil
}
