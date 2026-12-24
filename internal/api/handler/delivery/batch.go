package delivery

import (
	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
)

func (h *Handler) CreateBatch(c *httpx.Context) {
	var input service.DeliveryBatchInput
	if err := upload.BindStrict(c, &input, "key", "count", "remark", "expires_at", "max_count", "max_file_size", "allowed_file_types"); err != nil {
		c.JSON(400, response.Error(400, "批量创建参数格式错误"))
		return
	}
	var result *service.DeliveryBatchResult
	err := h.cfg.WithSnapshot(func(cfg config.DynamicConfig) error {
		var err error
		result, err = service.CreateDeliveryBatch(c.Request.Context(), h.db, input, cfg)
		return err
	})
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *Handler) BatchAction(c *httpx.Context) {
	var input struct {
		IDs    []uint `json:"ids"`
		Action string `json:"action"`
	}
	if err := upload.BindStrict(c, &input, "ids", "action"); err != nil {
		c.JSON(400, response.Error(400, "批量操作参数格式错误"))
		return
	}
	result, err := service.ChangeDeliveryBatch(c.Request.Context(), h.db, input.IDs, input.Action)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(map[string]interface{}{"results": result}))
}
