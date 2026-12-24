package share

import (
	"strings"

	"filecodebox/internal/api/download"
	"filecodebox/internal/api/middleware"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"
	"filecodebox/pkg/token"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type DownloadHandler struct {
	db        *gorm.DB
	cfgMgr    *config.ConfigManager
	storage   storage.Driver
	localRoot string
}

func NewDownloadHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver, localRoot string) *DownloadHandler {
	return &DownloadHandler{db: db, cfgMgr: cfgMgr, storage: driver, localRoot: localRoot}
}

// DownloadFile accepts either a bounded claim or the old signed entry link.
// An old link creates a new claim for that request, never an IP-based reuse.
func (h *DownloadHandler) DownloadFile(c *httpx.Context) {
	defer download.Begin(c, h.cfgMgr)()
	code := strings.TrimSpace(c.Query("code"))
	credential := c.Query("claim")
	if credential == "" {
		credential = c.GetHeader("X-Claim-Token")
	}
	key := strings.TrimSpace(c.Query("key"))
	if code == "" || (credential == "" && key == "") {
		c.JSON(400, response.Error(400, "缺少取件码或领取凭证"))
		return
	}
	if credential == "" {
		if !token.VerifySelectToken(key, code, h.cfgMgr.Get().JWTSecret) {
			middleware.RecordIPAction("error", middleware.GetClientIP(c))
			download.Fail(c, service.ErrDownloadCredential)
			return
		}
		access, err := service.CreateDownloadClaim(c.Request.Context(), h.db, code, "")
		if err != nil {
			download.Fail(c, err)
			return
		}
		credential = access.Token
	}
	read, err := service.OpenClaimDownload(c.Request.Context(), h.db, h.storage, code, credential, h.localRoot)
	if err != nil {
		download.Fail(c, err)
		return
	}
	if read.File.Text != nil {
		download.SendReadJSON(c, read, *read.File.Text)
		return
	}
	download.SendRead(c, read)
}
