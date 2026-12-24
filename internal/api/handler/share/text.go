package share

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"filecodebox/pkg/validator"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type TextHandler struct {
	db     *gorm.DB
	cfgMgr *config.ConfigManager
}

func NewTextHandler(db *gorm.DB, cfgMgr *config.ConfigManager) *TextHandler {
	return &TextHandler{db: db, cfgMgr: cfgMgr}
}

// ShareText 处理 POST /share/text/
func (h *TextHandler) ShareText(c *httpx.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024*1024)
	var parseErr error
	if c.ContentType() == "multipart/form-data" {
		parseErr = c.Request.ParseMultipartForm(1024 * 1024)
	} else {
		parseErr = c.Request.ParseForm()
	}
	if parseErr != nil {
		c.JSON(400, response.Error(400, "文本请求过大或格式错误"))
		return
	}
	if c.Request.MultipartForm != nil && len(c.Request.MultipartForm.File) != 0 {
		c.JSON(400, response.Error(400, "文本请求不能包含文件"))
		return
	}
	allowed := map[string]bool{"text": true, "expire_value": true, "expire_style": true}
	for key, values := range c.Request.Form {
		if !allowed[key] || len(values) != 1 {
			c.JSON(400, response.Error(400, "文本请求包含不支持的参数"))
			return
		}
	}
	text := c.PostForm("text")
	if strings.TrimSpace(text) == "" {
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  "文本内容不能为空",
		})
		return
	}

	expireStyle := c.DefaultPostForm("expire_style", "day")
	expireValueStr := c.DefaultPostForm("expire_value", "1")
	expireValue, err := strconv.Atoi(expireValueStr)
	if err != nil || expireValue <= 0 {
		expireValue = 1
	}

	cfg := h.cfgMgr.Get()

	if !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  "过期时间类型错误",
		})
		return
	}

	code, err := service.CreateTextShare(c.Request.Context(), h.db, cfg, text, expireValue, expireStyle)
	if err != nil {
		if _, delivery := service.DeliveryAuthorizationFrom(c.Request.Context()); delivery && !errors.Is(err, service.ErrTextTooLarge) {
			upload.Error(c, err)
			return
		}
		if errors.Is(err, service.ErrTextTooLarge) {
			c.JSON(403, response.Envelope{
				Code:    403,
				Message: "error",
				Detail:  err.Error(),
			})
			return
		}
		if errors.Is(err, service.ErrStorageQuotaExceeded) {
			c.JSON(507, response.Envelope{
				Code:    507,
				Message: "error",
				Detail:  err.Error(),
			})
			return
		}
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  err.Error(),
		})
		return
	}

	c.JSON(200, response.Envelope{
		Code:    200,
		Message: "ok",
		Detail: map[string]string{
			"code": code,
		},
	})
}

func (h *TextHandler) GetCurrent(c *httpx.Context) {
	result, err := service.CurrentTextUpload(c.Request.Context(), h.db, false)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}

func (h *TextHandler) CancelCurrent(c *httpx.Context) {
	result, err := service.CurrentTextUpload(c.Request.Context(), h.db, true)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
