package presign

import (
	"context"
	"filecodebox/internal/api/middleware"
	"math"
	"net/http"
	"strings"
	"time"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/api/urls"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type PresignHandler struct {
	db      *gorm.DB
	cfgMgr  *config.ConfigManager
	storage storage.Driver
}

func NewPresignHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver) *PresignHandler {
	return &PresignHandler{db: db, cfgMgr: cfgMgr, storage: driver}
}

type InitPresignRequest struct {
	PublicNote  string `json:"public_note" form:"public_note"`
	FileName    string `json:"file_name" form:"file_name"`
	FileSize    int64  `json:"file_size" form:"file_size"`
	ExpireValue int    `json:"expire_value" form:"expire_value"`
	ExpireStyle string `json:"expire_style" form:"expire_style"`
}

func (h *PresignHandler) InitUpload(c *httpx.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	var req InitPresignRequest
	if err := upload.Bind(c, &req, "file_name", "file_size", "expire_value", "expire_style", "public_note"); err != nil {
		c.JSON(400, response.Error(400, "请求体格式错误"))
		return
	}
	if req.ExpireValue <= 0 {
		req.ExpireValue = 1
	}
	if req.ExpireStyle == "" {
		req.ExpireStyle = "day"
	}
	result, err := service.InitPresignUpload(c.Request.Context(), h.db, h.cfgMgr.Get(), h.storage,
		req.FileName, req.FileSize, req.ExpireValue, req.ExpireStyle, req.PublicNote)
	if err != nil {
		upload.Error(c, err)
		return
	}
	if c.GetString("legacy_upload") != "" && h.cfgMgr.Get().FileStorage == "s3" {
		// If this S3 endpoint cannot sign PUT requests, keep the proxy URL.
		_ = service.OfferStagedUpload(c.Request.Context(), h.db, h.storage, result)
	}
	sendStatus(c, result)
}

// Proxy admission precedes multipart parsing. The body streams to the selected
// backend without net/http's whole-file memory buffer or multipart temp file.
var proxyIngress = make(chan struct{}, 2)

func (h *PresignHandler) ProxyUpload(c *httpx.Context) {
	id := c.Param("upload_id")
	ctx, stopDelivery := service.BeginDeliveryOperation(c.Request.Context(), h.db)
	defer stopDelivery()
	c.Request = c.Request.WithContext(ctx)
	status, err := service.GetPresignStatus(c.Request.Context(), h.db, id)
	if err != nil {
		upload.Error(c, err)
		return
	}
	if status.State == service.UploadReady {
		sendStatus(c, status)
		return
	}
	session, err := service.CheckPresignUpload(c.Request.Context(), h.db, h.cfgMgr.Get(), id)
	if err != nil {
		upload.Error(c, err)
		return
	}
	if session.FileSize > math.MaxInt64-64*1024 || c.Request.ContentLength > session.FileSize+64*1024 {
		upload.Error(c, service.ErrUploadSizeMismatch)
		return
	}
	select {
	case proxyIngress <- struct{}{}:
		defer func() { <-proxyIngress }()
	default:
		c.Header("Retry-After", "1")
		body := response.Error(429, "上传请求繁忙，请稍后重试")
		body.ErrorCode = "UPLOAD_BUSY"
		c.JSON(429, body)
		return
	}
	deadline := time.Now().Add(service.PresignTransferTimeout)
	if session.ExpiresAt.Before(deadline) {
		deadline = session.ExpiresAt
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetReadDeadline(deadline)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, session.FileSize+64*1024)
	body := c.Request.Body
	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = controller.SetReadDeadline(time.Now())
		_ = body.Close()
	})
	defer func() {
		if !stopInterrupt() {
			<-interrupted
		}
		_ = controller.SetReadDeadline(time.Time{})
	}()
	stream, mimeType, err := upload.SingleFileStream(c.Request, "file")
	if err != nil {
		upload.Error(c, err)
		return
	}
	_, err = service.CommitProxyUpload(ctx, h.db, h.cfgMgr.Get(), h.storage, session,
		stream, session.FileSize, mimeType)
	if err != nil {
		upload.Error(c, err)
		return
	}
	h.GetStatus(c)
}

func (h *PresignHandler) ConfirmUpload(c *httpx.Context) {
	// Check the capability before parsing or starting object storage I/O.
	status, err := service.GetPresignStatus(c.Request.Context(), h.db, c.Param("upload_id"))
	if err != nil {
		upload.Error(c, err)
		return
	}
	if status.State != service.UploadReady && status.Mode != "direct" {
		upload.Error(c, service.ErrUploadDirectUnavailable)
		return
	}
	var req struct {
		upload.PublicNoteRequest
		// Accepted for older clients, but publication retains initialized expiry.
		ExpireValue int    `json:"expire_value" form:"expire_value"`
		ExpireStyle string `json:"expire_style" form:"expire_style"`
	}
	if err := upload.BindPublicNote(c, &req, "expire_value", "expire_style"); err != nil {
		c.JSON(400, response.Error(400, "请求体格式错误"))
		return
	}
	_, err = service.ConfirmDirectUpload(c.Request.Context(), h.db, h.cfgMgr.Get(), h.storage,
		&model.PresignUploadSession{UploadID: c.Param("upload_id")}, req.Notes()...)
	if err != nil {
		upload.Error(c, err)
		return
	}
	h.GetStatus(c)
}

func (h *PresignHandler) GetStatus(c *httpx.Context) {
	result, err := service.GetPresignStatus(c.Request.Context(), h.db, c.Param("upload_id"))
	if err != nil {
		upload.Error(c, err)
		return
	}
	sendStatus(c, result)
}

func (h *PresignHandler) GetCurrent(c *httpx.Context) {
	result, err := service.LookupPresignUpload(c.Request.Context(), h.db)
	if err != nil {
		upload.Error(c, err)
		return
	}
	sendStatus(c, result)
}

func (h *PresignHandler) CancelUpload(c *httpx.Context) {
	if err := service.CancelPresignUpload(c.Request.Context(), h.db, h.storage, c.Param("upload_id")); err != nil {
		upload.Error(c, err)
		return
	}
	h.GetStatus(c)
}

func (h *PresignHandler) CancelCurrent(c *httpx.Context) {
	result, err := service.CancelCurrentPresignUpload(c.Request.Context(), h.db, h.storage)
	if err != nil {
		upload.Error(c, err)
		return
	}
	sendStatus(c, result)
}

func sendStatus(c *httpx.Context, result *service.PresignStatusResult) {
	clientID := middleware.ClientUploadID(c, result.UploadID)
	for _, field := range []*string{&result.UploadURL, &result.ProxyUploadURL, &result.LegacyProxyUploadURL} {
		if strings.HasPrefix(*field, "/") {
			*field = urls.AppPath(c, strings.Replace(*field, result.UploadID, clientID, 1))
		}
	}
	result.UploadID = clientID
	c.JSON(200, response.Success(result))
}
