package delivery

import (
	"net/http"
	"strconv"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type Handler struct {
	db  *gorm.DB
	cfg *config.ConfigManager
}

func NewHandler(db *gorm.DB, cfg *config.ConfigManager) *Handler { return &Handler{db: db, cfg: cfg} }

func NoStore(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Next()
}

func (h *Handler) Authorize(c *httpx.Context) {
	var request struct {
		Code string `json:"code" form:"code"`
	}
	if err := upload.BindStrict(c, &request, "code"); err != nil {
		c.JSON(400, response.Error(400, "寄件码参数格式错误"))
		return
	}
	result, err := service.ExchangeDeliveryCode(h.db, h.cfg.Get(), request.Code)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *Handler) Refresh(c *httpx.Context) {
	result, err := service.RefreshDeliveryAccess(h.db, h.cfg.Get(), c.GetHeader("X-Delivery-Token"))
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *Handler) List(c *httpx.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	result, err := service.ListDeliveryCodes(h.db, page, size, c.Query("archived") == "true", service.DeliveryFilter{Keyword: c.Query("keyword"), State: c.Query("state")})
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}

func deliveryID(c *httpx.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || id == 0 {
		c.JSON(400, response.Error(400, "无效寄件码 ID"))
		return 0, false
	}
	return uint(id), true
}

func (h *Handler) Create(c *httpx.Context) {
	var input service.DeliveryInput
	if err := upload.BindStrict(c, &input, "remark", "expires_at", "max_count", "max_file_size", "allowed_file_types"); err != nil {
		c.JSON(400, response.Error(400, "寄件码参数格式错误"))
		return
	}
	var result *service.DeliverySummary
	err := h.cfg.WithSnapshot(func(cfg config.DynamicConfig) error {
		var err error
		result, err = service.CreateDeliveryCode(h.db, input, cfg)
		return err
	})
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(http.StatusOK, response.Success(result))
}

func (h *Handler) Update(c *httpx.Context) {
	id, ok := deliveryID(c)
	if !ok {
		return
	}
	var input service.DeliveryInput
	if err := upload.BindStrict(c, &input, "remark", "expires_at", "max_count", "max_file_size", "allowed_file_types"); err != nil {
		c.JSON(400, response.Error(400, "寄件码参数格式错误"))
		return
	}
	var result *service.DeliverySummary
	err := h.cfg.WithSnapshot(func(cfg config.DynamicConfig) error {
		var err error
		result, err = service.UpdateDeliveryCode(h.db, id, input, cfg)
		return err
	})
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *Handler) Action(c *httpx.Context) {
	id, ok := deliveryID(c)
	if !ok {
		return
	}
	var input struct {
		Action string `json:"action" form:"action"`
	}
	if err := upload.BindStrict(c, &input, "action"); err != nil {
		c.JSON(400, response.Error(400, "寄件码操作格式错误"))
		return
	}
	result, err := service.ChangeDeliveryCode(h.db, id, input.Action)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *Handler) Secret(c *httpx.Context) {
	id, ok := deliveryID(c)
	if !ok {
		return
	}
	secret, err := service.ReadDeliverySecret(h.db, id)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(map[string]string{"code": secret}))
}
