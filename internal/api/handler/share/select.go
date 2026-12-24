package share

import (
	"net/http"
	"strings"
	"time"

	"filecodebox/internal/api/download"
	"filecodebox/internal/api/middleware"
	"filecodebox/internal/api/urls"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type SelectHandler struct {
	db        *gorm.DB
	cfgMgr    *config.ConfigManager
	storage   storage.Driver
	localRoot string
}

func NewSelectHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver, localRoots ...string) *SelectHandler {
	localRoot := ""
	if len(localRoots) > 0 {
		localRoot = localRoots[0]
	}
	return &SelectHandler{db: db, cfgMgr: cfgMgr, storage: driver, localRoot: localRoot}
}

type selectRequest struct {
	Code string `json:"code" form:"code"`
}

// SelectFile keeps the legacy detail shape while sharing the claim authority
// used by direct GET, signed downloads and Range retries.
func (h *SelectHandler) SelectFile(c *httpx.Context) {
	defer download.Begin(c, h.cfgMgr)()
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	var req selectRequest
	if err := c.ShouldBind(&req); err != nil || strings.TrimSpace(req.Code) == "" {
		c.JSON(400, response.Error(400, "取件码不能为空"))
		return
	}
	access, err := service.CreateDownloadClaim(c.Request.Context(), h.db, req.Code, c.GetHeader("X-Claim-Token"), c.GetHeader("X-Publication-ID"))
	if err != nil {
		middleware.RecordIPAction("error", middleware.GetClientIP(c))
		download.Fail(c, err)
		return
	}
	detail, err := service.BuildSelectDetail(c.Request.Context(), &access.File, h.storage, h.cfgMgr.Get().JWTSecret)
	if err != nil {
		download.Fail(c, err)
		return
	}
	addClaimDetail(c, detail, access)
	proxy, _ := detail["download_via_proxy"].(bool)
	if access.File.Text == nil && proxy {
		detail["download_url"] = urls.AppPath(c, service.DownloadClaimURL(access))
		detail["text"] = detail["download_url"]
		c.JSON(200, response.Success(detail))
		return
	}
	// Text bodies and non-counted cloud download URLs are delivered by this
	// response. Open and validate their object before activating the claim.
	read, err := service.OpenClaimDownload(c.Request.Context(), h.db, h.storage, access.File.Code, access.Token, h.localRoot)
	if err != nil {
		download.Fail(c, err)
		return
	}
	download.SendReadJSONBuild(c, read, func() (interface{}, error) {
		for key, value := range service.BuildFileMetadata(&read.File) {
			detail[key] = value
		}
		detail["claim_active"] = true
		return detail, nil
	})
}

func addClaimDetail(c *httpx.Context, detail map[string]interface{}, access *service.DownloadAccess) {
	detail["claim_protocol_version"] = 1
	detail["claim_token"] = access.Token
	detail["claim_expires_at"] = access.Claim.ExpiresAt.UTC().Format(time.RFC3339Nano)
	detail["claim_active"] = access.Claim.ActivatedAt != nil
	c.Header("X-Claim-Token", access.Token)
	c.Header("X-Claim-Expires", access.Claim.ExpiresAt.UTC().Format(time.RFC3339Nano))
}

// CreateClaim creates a pending claim without returning any file/text body.
func (h *SelectHandler) CreateClaim(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	var req selectRequest
	if err := c.ShouldBind(&req); err != nil || strings.TrimSpace(req.Code) == "" {
		c.JSON(400, response.Error(400, "取件码不能为空"))
		return
	}
	access, err := service.CreateDownloadClaim(c.Request.Context(), h.db, req.Code, c.GetHeader("X-Claim-Token"), c.GetHeader("X-Publication-ID"))
	if err != nil {
		middleware.RecordIPAction("error", middleware.GetClientIP(c))
		download.Fail(c, err)
		return
	}
	detail := service.BuildFileMetadata(&access.File)
	addClaimDetail(c, detail, access)
	detail["download_url"] = urls.AppPath(c, service.DownloadClaimURL(access))
	c.JSON(200, response.Success(detail))
}

func (h *SelectHandler) GetClaim(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	access, err := service.GetDownloadClaim(c.Request.Context(), h.db, c.Query("code"), c.GetHeader("X-Claim-Token"))
	if err != nil {
		download.Fail(c, err)
		return
	}
	detail := service.BuildFileMetadata(&access.File)
	addClaimDetail(c, detail, access)
	detail["download_url"] = urls.AppPath(c, service.DownloadClaimURL(access))
	c.JSON(200, response.Success(detail))
}

// GetFileMetadata 处理 GET 与 POST /share/metadata/ (仅查询详情，绝不扣减提取次数)
func (h *SelectHandler) GetFileMetadata(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	var code string
	if c.Request.Method == http.MethodPost {
		var req selectRequest
		_ = c.ShouldBind(&req)
		code = req.Code
	} else {
		code = c.Query("code")
	}

	if strings.TrimSpace(code) == "" {
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  "取件码不能为空",
		})
		return
	}

	ip := middleware.GetClientIP(c)
	fc, err := service.GetPublicationMetadata(h.db, code, c.GetHeader("X-Publication-ID"))
	if err != nil {
		middleware.RecordIPAction("metadata", ip)
		c.JSON(404, response.Envelope{
			Code:    404,
			Message: "error",
			Detail:  err.Error(),
		})
		return
	}

	c.JSON(200, response.Envelope{
		Code:    200,
		Message: "ok",
		Detail:  service.BuildFileMetadata(fc),
	})
}

// GetCodeFile preserves the old direct-body GET. A request without a claim
// receives a fresh claim; it cannot silently reuse another visitor's last use.
func (h *SelectHandler) GetCodeFile(c *httpx.Context) {
	defer download.Begin(c, h.cfgMgr)()
	code := strings.TrimSpace(c.Query("code"))
	if code == "" {
		c.JSON(400, response.Error(400, "取件码不能为空"))
		return
	}
	credential := c.Query("claim")
	if credential == "" {
		credential = c.GetHeader("X-Claim-Token")
	}
	var access *service.DownloadAccess
	var err error
	if credential == "" {
		access, err = service.CreateDownloadClaim(c.Request.Context(), h.db, code, "")
	} else {
		access, err = service.GetDownloadClaim(c.Request.Context(), h.db, code, credential)
	}
	if err != nil {
		middleware.RecordIPAction("error", middleware.GetClientIP(c))
		download.Fail(c, err)
		return
	}
	read, err := service.OpenClaimDownload(c.Request.Context(), h.db, h.storage, code, access.Token, h.localRoot)
	if err != nil {
		download.Fail(c, err)
		return
	}
	download.SendRead(c, read)
}
