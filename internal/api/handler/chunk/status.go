package chunk

import (
	"filecodebox/internal/api/middleware"
	"net/http"

	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type StatusHandler struct {
	db      *gorm.DB
	storage storage.Driver
}

func NewStatusHandler(db *gorm.DB, driver storage.Driver) *StatusHandler {
	return &StatusHandler{db: db, storage: driver}
}

// GetStatus 处理 GET /chunk/upload/status/{upload_id}
func (h *StatusHandler) GetStatus(c *httpx.Context) {
	uploadID := c.Param("upload_id")
	status, err := service.GetUploadStatus(c.Request.Context(), h.db, uploadID)
	if err != nil {
		uploadError(c, err)
		return
	}

	status.UploadID = middleware.ClientUploadID(c, status.UploadID)
	c.JSON(http.StatusOK, response.Success(status))
}

func (h *StatusHandler) GetCurrent(c *httpx.Context) {
	status, err := service.LookupChunkUpload(c.Request.Context(), h.db)
	if err != nil {
		uploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.Success(status))
}

func (h *StatusHandler) CancelCurrent(c *httpx.Context) {
	status, err := service.CancelCurrentChunkUpload(c.Request.Context(), h.db, h.storage)
	if err != nil {
		uploadError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.Success(status))
}

// CancelUpload 处理 DELETE /chunk/upload/{upload_id}
func (h *StatusHandler) CancelUpload(c *httpx.Context) {
	uploadID := c.Param("upload_id")
	err := service.CancelUpload(c.Request.Context(), h.db, h.storage, uploadID)
	if err != nil {
		uploadError(c, err)
		return
	}

	h.GetStatus(c)
}
