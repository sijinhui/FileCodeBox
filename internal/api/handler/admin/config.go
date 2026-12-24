package admin

import (
	"encoding/json"
	"io"
	"net/http"

	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type ConfigHandler struct {
	db     *gorm.DB
	cfgMgr *config.ConfigManager
}

func NewConfigHandler(db *gorm.DB, cfgMgr *config.ConfigManager) *ConfigHandler {
	return &ConfigHandler{db: db, cfgMgr: cfgMgr}
}

// GetConfig 处理 GET /admin/config/get 获取全量系统配置
func (h *ConfigHandler) GetConfig(c *httpx.Context) {
	cfg, err := service.GetAdminConfig(h.cfgMgr)
	if err != nil {
		c.JSON(http.StatusInternalServerError, response.Error(500, "获取系统配置失败"))
		return
	}
	c.JSON(http.StatusOK, response.Success(cfg))
}

// UpdateConfig 处理 PATCH /admin/config/update 动态热更新系统配置
func (h *ConfigHandler) UpdateConfig(c *httpx.Context) {
	var patch map[string]interface{}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	decoder.UseNumber()
	if err := decoder.Decode(&patch); err != nil || patch == nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	if err := service.UpdateAdminConfig(h.db, h.cfgMgr, patch); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, err.Error()))
		return
	}

	c.JSON(http.StatusOK, response.Success(nil))
}
