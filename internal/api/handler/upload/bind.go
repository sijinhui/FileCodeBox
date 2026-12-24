package upload

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"filecodebox/internal/service"

	"filecodebox/internal/api/httpx"
)

// Delivery requests have no per-code user, path or storage overrides. Reject
// unknown fields instead of silently accepting an apparent override.
func Bind(c *httpx.Context, target interface{}, fields ...string) error {
	if _, delivery := service.DeliveryAuthorizationFrom(c.Request.Context()); !delivery {
		return c.ShouldBind(target)
	}
	return BindStrict(c, target, fields...)
}

func BindStrict(c *httpx.Context, target interface{}, fields ...string) error {
	if len(c.Request.URL.Query()) != 0 {
		return errors.New("参数必须放在请求正文中")
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	if c.ContentType() == "application/json" {
		decoder := json.NewDecoder(c.Request.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(target); err != nil {
			return err
		}
		var trailing interface{}
		if err := decoder.Decode(&trailing); err != io.EOF {
			return errors.New("请求包含多余数据")
		}
		return nil
	}
	if c.ContentType() != "application/x-www-form-urlencoded" {
		return errors.New("请使用 JSON 或表单参数")
	}
	if err := c.Request.ParseForm(); err != nil {
		return err
	}
	allowed := make(map[string]bool, len(fields))
	for _, field := range fields {
		allowed[field] = true
	}
	for field, values := range c.Request.PostForm {
		if !allowed[field] || len(values) != 1 {
			return errors.New("请求包含不支持的参数")
		}
	}
	return c.ShouldBind(target)
}
