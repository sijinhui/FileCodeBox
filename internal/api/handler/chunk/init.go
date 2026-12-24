package chunk

import (
	"filecodebox/internal/api/middleware"
	"net/http"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type ChunkHandler struct {
	db     *gorm.DB
	cfgMgr *config.ConfigManager
}

func NewChunkHandler(db *gorm.DB, cfgMgr *config.ConfigManager) *ChunkHandler {
	return &ChunkHandler{db: db, cfgMgr: cfgMgr}
}

type InitChunkRequest struct {
	PublicNote string `json:"public_note" form:"public_note"`
	FileName   string `json:"file_name" form:"file_name"`
	FileSize   int64  `json:"file_size" form:"file_size"`
	ChunkSize  int    `json:"chunk_size" form:"chunk_size"`
	FileHash   string `json:"file_hash" form:"file_hash"`
}

// InitChunkUpload 处理 POST /chunk/upload/init/
func (h *ChunkHandler) InitChunkUpload(c *httpx.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	var req InitChunkRequest
	if err := upload.Bind(c, &req, "file_name", "file_size", "chunk_size", "file_hash", "public_note"); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "请求体格式错误"))
		return
	}

	cfg := h.cfgMgr.Get()
	res, err := service.InitChunkUpload(
		c.Request.Context(),
		h.db,
		cfg,
		req.FileName,
		req.FileSize,
		req.ChunkSize,
		req.FileHash,
		req.PublicNote,
	)
	if err != nil {
		uploadError(c, err)
		return
	}

	res.UploadID = middleware.ClientUploadID(c, res.UploadID)
	c.JSON(http.StatusOK, response.Success(res))
}
