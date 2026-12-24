package config

import (
	"fmt"

	"filecodebox/internal/passkey"
	"filecodebox/pkg/token"
)

// EnablePasskeys is called at startup, never from a request. Persist the mode
// so removing the environment variable cannot reopen password setup.
func (c *DynamicConfig) EnablePasskeys(origin string) error {
	if origin != "" {
		normalized, err := NormalizeSiteURL(origin)
		if err != nil || normalized == "" {
			return fmt.Errorf("FCB_PASSKEY_ORIGIN 无效")
		}
		if c.Passkeys == nil {
			c.Passkeys = passkey.New(normalized)
		}
		if c.Passkeys.Origin != normalized {
			return fmt.Errorf("FCB_PASSKEY_ORIGIN 与已绑定的站点不一致")
		}
	}
	if c.Passkeys != nil {
		if _, err := c.Passkeys.RelyingParty(); err != nil {
			return err
		}
		c.AdminToken = ""
	}
	return nil
}

func (c DynamicConfig) VerifyAdmin(raw string) (*token.AdminClaims, error) {
	if c.Passkeys != nil {
		return c.Passkeys.Verify(raw, c.JWTSecret)
	}
	return token.VerifyAdminToken(raw, c.JWTSecret, c.AdminToken)
}
