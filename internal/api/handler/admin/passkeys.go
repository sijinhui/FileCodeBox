package admin

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/api/middleware"
	"filecodebox/internal/config"
	"filecodebox/internal/passkey"
	"filecodebox/internal/repository"
	"filecodebox/pkg/response"
	"github.com/go-webauthn/webauthn/protocol"
	wa "github.com/go-webauthn/webauthn/webauthn"
	"gorm.io/gorm"
)

const challengeLifetime = 3 * time.Minute

type ceremony struct {
	session                                          wa.SessionData
	deadline                                         time.Time
	action, revision, target, label, owner, codeHash string
	emergency                                        bool
}

// In-flight challenges are single use, short lived and deliberately invalid
// after restart. The durable capability is consumed only on successful commit.
type ceremonies struct {
	sync.Mutex
	pending map[string]ceremony
}

func (s *ceremonies) issue(flow ceremony) string {
	s.Lock()
	defer s.Unlock()
	now := time.Now()
	if s.pending == nil {
		s.pending = make(map[string]ceremony)
	}
	for k, item := range s.pending {
		if !item.deadline.After(now) {
			delete(s.pending, k)
		}
	}
	if len(s.pending) >= 512 {
		return ""
	}
	id := rand.Text()
	flow.deadline = now.Add(challengeLifetime)
	s.pending[id] = flow
	return id
}

func (s *ceremonies) take(id string) (ceremony, bool) {
	s.Lock()
	defer s.Unlock()
	flow, ok := s.pending[id]
	delete(s.pending, id)
	return flow, ok && flow.deadline.After(time.Now())
}

func (h *AuthHandler) PasskeyGuard(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	a := h.cfgMgr.Get().Passkeys
	if a == nil {
		c.AbortWithStatusJSON(404, response.Error(404, "未启用通行密钥"))
		return
	}
	if c.Request.Method == "POST" && (c.ContentType() != "application/json" || c.GetHeader("Origin") != a.Origin || c.GetHeader("Sec-Fetch-Site") == "cross-site") {
		c.AbortWithStatusJSON(403, response.Error(403, "请从绑定的站点使用通行密钥"))
		return
	}
}

func (h *AuthHandler) PasskeyList(c *httpx.Context) {
	a := h.cfgMgr.Get().Passkeys
	keys := make([]httpx.H, 0, len(a.Keys))
	for _, k := range a.Keys {
		keys = append(keys, httpx.H{"id": k.ID(), "name": k.Name, "created": k.Created, "last_used": k.LastUsed})
	}
	c.JSON(200, response.Success(httpx.H{"keys": keys, "remaining": len(a.Recovery)}))
}

func readJSON(c *httpx.Context, dst any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		c.JSON(400, response.Error(400, "请求格式不正确"))
		return false
	}
	return true
}

func bearer(c *httpx.Context) string {
	raw, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(raw)
}

func deny(c *httpx.Context) {
	middleware.RecordIPAction("login", middleware.GetClientIP(c))
	c.JSON(403, response.Error(403, "验证失败或请求已过期，请重新操作"))
}

func (h *AuthHandler) Begin(c *httpx.Context) {
	var req struct {
		Action string `json:"action"`
		Code   string `json:"code"`
		Target string `json:"target"`
		Label  string `json:"label"`
	}
	if !readJSON(c, &req, 4096) {
		return
	}
	cfg := h.cfgMgr.Get()
	a := cfg.Passkeys
	f := ceremony{revision: a.Revision, action: req.Action, target: req.Target, label: strings.TrimSpace(req.Label)}
	if f.action != "remove" {
		f.target = ""
	}
	if utf8.RuneCountInString(f.label) > 60 {
		c.JSON(400, response.Error(400, "名称最多 60 个字符"))
		return
	}
	switch f.action {
	case "login":
		if len(a.Keys) == 0 {
			c.JSON(409, response.Error(409, "尚未绑定通行密钥，请使用 SSH 一次性绑定码"))
			return
		}
	case "recover":
		f.codeHash = passkey.CodeHash(req.Code)
		if a.CodeIndex(f.codeHash) < 0 {
			if !repository.CheckEmergency(h.db, f.codeHash) {
				deny(c)
				return
			}
			f.emergency = true
		}
		h.registration(c, a, f)
		return
	case "add", "remove", "codes":
		raw := bearer(c)
		if _, err := cfg.VerifyAdmin(raw); err != nil {
			c.JSON(401, response.Error(401, "请重新登录"))
			return
		}
		f.owner = passkey.Digest(raw)
		if f.action == "remove" && (len(a.Keys) <= 1 || !slices.ContainsFunc(a.Keys, func(k passkey.Key) bool { return k.ID() == f.target })) {
			c.JSON(409, response.Error(409, "至少保留一把通行密钥"))
			return
		}
		if f.action == "add" && len(a.Keys) >= passkey.MaxKeys {
			c.JSON(409, response.Error(409, "请先移除不再使用的密钥"))
			return
		}
	default:
		c.JSON(400, response.Error(400, "无效操作"))
		return
	}
	options, session, err := h.rp.BeginDiscoverableLogin(wa.WithUserVerification(protocol.VerificationRequired))
	h.sendOptions(c, f, "get", options, session, err)
}

func (h *AuthHandler) registration(c *httpx.Context, a *passkey.Account, f ceremony) {
	options, session, err := h.rp.BeginRegistration(a, wa.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired), wa.WithExclusions(wa.Credentials(a.WebAuthnCredentials()).CredentialDescriptors()))
	h.sendOptions(c, f, "create", options, session, err)
}

func (h *AuthHandler) sendOptions(c *httpx.Context, f ceremony, operation string, options any, session *wa.SessionData, err error) {
	if err != nil {
		c.JSON(500, response.Error(500, "无法生成通行密钥请求"))
		return
	}
	f.session = *session
	id := h.flows.issue(f)
	if id == "" {
		c.JSON(429, response.Error(429, "请稍后再试"))
		return
	}
	c.JSON(200, response.Success(httpx.H{"flow": id, "operation": operation, "options": options}))
}

var errProof = errors.New("invalid passkey proof")

// Serialize credential changes with admin settings. Never mutate an account
// visible to in-flight requests or publish credentials before SQLite commits.
func (h *AuthHandler) mutate(change func(*config.DynamicConfig, *gorm.DB) error) error {
	_, err := h.cfgMgr.UpdatePersisted(nil, func(_ *config.DynamicConfig, next *config.DynamicConfig) error {
		if next.Passkeys == nil {
			return errProof
		}
		next.Passkeys = next.Passkeys.Copy()
		return h.db.Transaction(func(tx *gorm.DB) error {
			if err := change(next, tx); err != nil {
				return err
			}
			return repository.SaveDynamicConfig(tx, next)
		})
	})
	return err
}

func (h *AuthHandler) Finish(c *httpx.Context) {
	var req struct {
		Flow       string          `json:"flow"`
		Credential json.RawMessage `json:"credential"`
	}
	if !readJSON(c, &req, 128<<10) {
		return
	}
	f, ok := h.flows.take(req.Flow)
	if !ok {
		deny(c)
		return
	}
	result := httpx.H{}
	var enrollment *passkey.Account
	err := h.mutate(func(cfg *config.DynamicConfig, tx *gorm.DB) error {
		a := cfg.Passkeys
		if a.Revision != f.revision || !f.deadline.After(time.Now()) {
			return errProof
		}
		if f.owner != "" {
			raw := bearer(c)
			if f.owner != passkey.Digest(raw) {
				return errProof
			}
			if _, err := cfg.VerifyAdmin(raw); err != nil {
				return errProof
			}
		}
		switch f.action {
		case "register", "recover":
			if err := h.register(tx, a, f, req.Credential, result); err != nil {
				return err
			}
			if f.action == "register" {
				return nil
			}
		default:
			id, err := h.assert(a, f, req.Credential)
			if err != nil {
				return err
			}
			switch f.action {
			case "login":
			case "add":
				enrollment = a
				return nil
			case "remove":
				if len(a.Keys) < 2 {
					return errProof
				}
				pos := slices.IndexFunc(a.Keys, func(k passkey.Key) bool { return k.ID() == f.target })
				if pos < 0 {
					return errProof
				}
				a.Keys = slices.Delete(a.Keys, pos, pos+1)
				a.Revision = rand.Text()
				a.Sessions = nil
				if f.target == id {
					result["signed_out"] = true
					return nil
				}
			case "codes":
				a.Revision = rand.Text()
				result["codes"] = a.ResetCodes()
				return repository.ClearEmergency(tx)
			default:
				return errProof
			}
		}
		raw, exp, err := a.SignIn(cfg.JWTSecret, cfg.AdminSessionExpire)
		if err != nil {
			return err
		}
		result["user"] = httpx.H{"id": "admin", "username": "admin", "token": raw, "token_type": "Bearer", "expires_at": exp}
		return nil
	})
	if errors.Is(err, errProof) {
		deny(c)
		return
	}
	if err != nil {
		c.JSON(500, response.Error(500, "保存认证状态失败，请重试"))
		return
	}
	if enrollment != nil {
		f.action = "register"
		h.registration(c, enrollment, f)
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *AuthHandler) assert(a *passkey.Account, f ceremony, raw []byte) (string, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return "", errProof
	}
	_, cred, err := h.rp.ValidatePasskeyLogin(func(_ []byte, handle []byte) (wa.User, error) {
		if !bytes.Equal(handle, a.Handle) {
			return nil, errProof
		}
		return a, nil
	}, f.session, parsed)
	if err != nil || cred.Authenticator.CloneWarning || !cred.Flags.UserVerified {
		return "", errProof
	}
	for i, key := range a.Keys {
		if bytes.Equal(cred.ID, key.Credential.ID) {
			a.Keys[i].Credential = *cred
			a.Keys[i].LastUsed = time.Now().Unix()
			return key.ID(), nil
		}
	}
	return "", errProof
}

func (h *AuthHandler) register(tx *gorm.DB, a *passkey.Account, f ceremony, raw []byte, result httpx.H) error {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
	if err != nil {
		return errProof
	}
	cred, err := h.rp.CreateCredential(a, f.session, parsed)
	if err != nil || !bytes.Equal(parsed.RawID, cred.ID) || !cred.Flags.UserVerified || (cred.Extensions.RK != nil && !*cred.Extensions.RK) {
		return errProof
	}
	for _, k := range a.Keys {
		if bytes.Equal(k.Credential.ID, cred.ID) {
			return errProof
		}
	}
	if f.action == "recover" {
		if f.emergency {
			if err := repository.ConsumeEmergency(tx, f.codeHash); err != nil {
				return errProof
			}
			result["codes"] = a.ResetCodes()
		} else {
			i := a.CodeIndex(f.codeHash)
			if i < 0 {
				return errProof
			}
			a.Recovery = slices.Delete(a.Recovery, i, i+1)
			if err := repository.ClearEmergency(tx); err != nil {
				return err
			}
			if len(a.Recovery) == 0 {
				result["codes"] = a.ResetCodes()
			}
		}
		a.Keys = nil
		a.Sessions = nil
	}
	if len(a.Keys) >= passkey.MaxKeys {
		return errProof
	}
	if f.label == "" {
		f.label = "我的通行密钥"
	}
	a.Keys = append(a.Keys, passkey.Key{Name: f.label, Created: time.Now().Unix(), Credential: *cred})
	a.Revision = rand.Text()
	result["remaining"] = len(a.Recovery)
	return nil
}
