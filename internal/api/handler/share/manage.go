package share

import (
	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
)

func (h *SelectHandler) Manage(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.ManagedShare(h.db, c.GetHeader("X-Management-Token"), h.cfgMgr.Get())
	if err != nil {
		c.JSON(404, response.Error(404, service.ErrManagementCredential.Error()))
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *SelectHandler) Revoke(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.RevokeManagedShare(c.Request.Context(), h.db, h.storage, c.GetHeader("X-Management-Token"))
	if err != nil {
		c.JSON(400, response.Error(400, err.Error()))
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *SelectHandler) PickupStatus(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.PublicPickupStatus(h.db, c.Query("code"), c.Query("publication_id"))
	if err != nil {
		c.JSON(404, response.Error(404, "等待链接不存在或已过期"))
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *SelectHandler) Adjust(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	if _, err := service.ManagedShare(h.db, c.GetHeader("X-Management-Token")); err != nil {
		c.JSON(404, response.Error(404, service.ErrManagementCredential.Error()))
		return
	}
	var input service.ShareAdjustmentInput
	if err := upload.BindStrict(c, &input, "expired_at", "total_count"); err != nil {
		c.JSON(400, response.Error(400, "调整参数格式错误"))
		return
	}
	result, err := service.AdjustManagedShare(c.Request.Context(), h.db, h.cfgMgr, c.GetHeader("X-Management-Token"), input)
	if err != nil {
		body := response.Error(409, err.Error())
		body.ErrorCode = "SHARE_ADJUSTMENT_DENIED"
		c.JSON(409, body)
		return
	}
	c.JSON(200, response.Success(result))
}
