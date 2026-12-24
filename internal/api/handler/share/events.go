package share

import (
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"strconv"
)

func (h *SelectHandler) Events(c *httpx.Context)           { h.shareEvents(c, false) }
func (h *SelectHandler) CollectionEvents(c *httpx.Context) { h.shareEvents(c, true) }

func (h *SelectHandler) shareEvents(c *httpx.Context, collection bool) {
	c.Header("Cache-Control", "no-store")
	before, err := strconv.ParseUint(c.DefaultQuery("before", "0"), 10, 64)
	if err != nil {
		c.JSON(400, response.Error(400, "事件游标无效"))
		return
	}
	result, err := service.ManagedShareEvents(h.db, c.GetHeader("X-Management-Token"), collection, before)
	if err != nil {
		c.JSON(404, response.Error(404, service.ErrManagementCredential.Error()))
		return
	}
	c.JSON(200, response.Success(result))
}
