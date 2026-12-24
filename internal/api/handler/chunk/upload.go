package chunk

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type UploadChunkHandler struct {
	db      *gorm.DB
	cfgMgr  *config.ConfigManager
	storage storage.Driver
}

func NewUploadChunkHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver) *UploadChunkHandler {
	return &UploadChunkHandler{db: db, cfgMgr: cfgMgr, storage: driver}
}

// UploadChunk 处理 POST /chunk/upload/chunk/{upload_id}/{chunk_index}
func (h *UploadChunkHandler) UploadChunk(c *httpx.Context) {
	uploadID := c.Param("upload_id")
	chunkIndexStr := c.Param("chunk_index")
	chunkIndex, err := strconv.Atoi(chunkIndexStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "无效的分片索引"))
		return
	}

	cfg := h.cfgMgr.Get()
	write, err := service.BeginChunkWrite(c.Request.Context(), h.db, cfg, uploadID, chunkIndex)
	if err != nil {
		uploadError(c, err)
		return
	}
	defer write.Close()
	expected := write.ExpectedSize()
	if c.Request.ContentLength > expected+64*1024 {
		uploadError(c, service.ErrUploadSizeMismatch)
		return
	}
	ctx := write.Context()
	c.Request = c.Request.WithContext(ctx)
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetReadDeadline(deadline)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, expected+64*1024)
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
	stream, _, err := upload.SingleFileStream(c.Request, "chunk")
	if err != nil {
		uploadError(c, err)
		return
	}
	chunkHash, skipped, err := write.Upload(h.storage, stream)
	if err != nil {
		uploadError(c, err)
		return
	}

	res := map[string]interface{}{
		"chunk_hash": chunkHash,
	}
	if skipped {
		res["skipped"] = true
	}

	c.JSON(http.StatusOK, response.Success(res))
}
