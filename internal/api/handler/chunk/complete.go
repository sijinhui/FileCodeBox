package chunk

import (
	"filecodebox/internal/api/middleware"
	"net/http"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type CompleteChunkHandler struct {
	db      *gorm.DB
	cfgMgr  *config.ConfigManager
	storage storage.Driver
}

func NewCompleteChunkHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver) *CompleteChunkHandler {
	return &CompleteChunkHandler{db: db, cfgMgr: cfgMgr, storage: driver}
}

type CompleteChunkRequest struct {
	upload.PublicNoteRequest
	ExpireValue int    `json:"expire_value" form:"expire_value"`
	ExpireStyle string `json:"expire_style" form:"expire_style"`
}

// CompleteUpload 处理 POST /chunk/upload/complete/{upload_id}
func (h *CompleteChunkHandler) CompleteUpload(c *httpx.Context) {
	uploadID := c.Param("upload_id")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	var req CompleteChunkRequest
	if err := upload.Bind(c, &req, "expire_value", "expire_style", "public_note"); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "请求体格式错误"))
		return
	}
	if req.ExpireValue <= 0 {
		req.ExpireValue = 1
	}
	if req.ExpireStyle == "" {
		req.ExpireStyle = "day"
	}

	cfg := h.cfgMgr.Get()
	_, _, err := service.CompleteChunkUpload(
		c.Request.Context(),
		h.db,
		cfg,
		h.storage,
		uploadID,
		req.ExpireValue,
		req.ExpireStyle,
		req.Notes()...,
	)
	if err != nil {
		uploadError(c, err)
		return
	}

	result, err := service.GetUploadStatus(c.Request.Context(), h.db, uploadID)
	if err != nil {
		uploadError(c, err)
		return
	}
	result.UploadID = middleware.ClientUploadID(c, result.UploadID)
	c.JSON(http.StatusOK, response.Success(result))
}
