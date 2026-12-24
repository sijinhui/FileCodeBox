package admin

import (
	"net/http"
	"strings"

	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type LocalHandler struct {
	db        *gorm.DB
	cfgMgr    *config.ConfigManager
	localRoot string
}

func NewLocalHandler(db *gorm.DB, cfgMgr *config.ConfigManager, localRoot string) *LocalHandler {
	return &LocalHandler{
		db:        db,
		cfgMgr:    cfgMgr,
		localRoot: localRoot,
	}
}

// ListFiles 处理 GET /admin/local/lists 安全浏览服务器 NAS 目录
func (h *LocalHandler) ListFiles(c *httpx.Context) {
	path := strings.TrimSpace(c.Query("path"))
	result, err := service.ListLocalFiles(h.localRoot, path)
	if err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, err.Error()))
		return
	}
	c.JSON(http.StatusOK, response.Success(result))
}

type LocalShareRequest struct {
	ExpireValue int    `json:"expire_value"`
	ExpireStyle string `json:"expire_style"`
	Filename    string `json:"filename" binding:"required"`
}

// ShareFile 处理 POST /admin/local/share 将 NAS 本地文件零复制创建为分享
func (h *LocalHandler) ShareFile(c *httpx.Context) {
	var req LocalShareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	if req.ExpireStyle == "" {
		req.ExpireStyle = "day"
	}
	if req.ExpireValue <= 0 {
		req.ExpireValue = 1
	}

	result, err := service.ShareLocalFile(h.db, h.localRoot, req.Filename, req.ExpireValue, req.ExpireStyle, h.cfgMgr.Get())
	if err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, err.Error()))
		return
	}

	_, _ = service.RecordAdminActivity(
		h.db,
		"local_file.share",
		"file",
		result["id"],
		req.Filename,
		1,
		map[string]interface{}{
			"expire_value": req.ExpireValue,
			"expire_style": req.ExpireStyle,
		},
	)

	c.JSON(http.StatusOK, response.Success(result))
}

type LocalDeleteRequest struct {
	Filename string `json:"filename" binding:"required"`
}

// DeleteFile 处理 DELETE /admin/local/delete 删除指定 NAS 本地文件
func (h *LocalHandler) DeleteFile(c *httpx.Context) {
	var req LocalDeleteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	if err := service.DeleteLocalFile(h.localRoot, req.Filename, h.db); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, err.Error()))
		return
	}

	_, _ = service.RecordAdminActivity(
		h.db,
		"local_file.delete",
		"local_file",
		nil,
		req.Filename,
		1,
		map[string]interface{}{"success": true},
	)

	c.JSON(http.StatusOK, response.Success("删除成功"))
}
