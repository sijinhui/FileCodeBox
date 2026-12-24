package admin

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type DashboardHandler struct {
	db        *gorm.DB
	cfgMgr    *config.ConfigManager
	startTime time.Time
}

func NewDashboardHandler(db *gorm.DB, cfgMgr *config.ConfigManager, startTime time.Time) *DashboardHandler {
	return &DashboardHandler{
		db:        db,
		cfgMgr:    cfgMgr,
		startTime: startTime,
	}
}

// Dashboard 处理 GET /admin/dashboard 获取统计看板全量数据
func (h *DashboardHandler) Dashboard(c *httpx.Context) {
	cfg := h.cfgMgr.Get()
	data, err := service.BuildDashboard(h.db, cfg, h.startTime)
	if err != nil {
		c.JSON(http.StatusInternalServerError, response.Error(500, "加载管理看板统计数据失败"))
		return
	}
	c.JSON(http.StatusOK, response.Success(data))
}

// Activities 处理 GET /admin/activities 获取审计日志流水
func (h *DashboardHandler) Activities(c *httpx.Context) {
	limitStr := c.DefaultQuery("limit", "20")
	limit, _ := strconv.Atoi(limitStr)
	if limit <= 0 {
		limit = 20
	}

	action := strings.TrimSpace(c.Query("action"))
	targetType := strings.TrimSpace(c.Query("target_type"))
	if targetType == "" {
		targetType = strings.TrimSpace(c.Query("targetType"))
	}
	keyword := strings.TrimSpace(c.Query("keyword"))

	result, err := service.ListAdminActivities(h.db, limit, action, targetType, keyword)
	if err != nil {
		c.JSON(http.StatusInternalServerError, response.Error(500, "获取审计日志失败"))
		return
	}

	c.JSON(http.StatusOK, response.Success(result))
}
