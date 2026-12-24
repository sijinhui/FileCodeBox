package admin

import (
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
)

func (h *DashboardHandler) Capacity(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	var result *service.CapacityOverview
	err := h.cfgMgr.WithSnapshot(func(cfg config.DynamicConfig) error {
		var err error
		result, err = service.BuildCapacityOverview(h.db.WithContext(c.Request.Context()), cfg)
		return err
	})
	if err != nil {
		c.JSON(500, response.Error(500, "读取容量概览失败"))
		return
	}
	c.JSON(200, response.Success(result))
}
