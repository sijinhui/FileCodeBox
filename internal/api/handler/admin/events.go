package admin

import (
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"strconv"
)

func (h *FileHandler) Events(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	before, err := strconv.ParseUint(c.DefaultQuery("before", "0"), 10, 64)
	if err != nil {
		c.JSON(400, response.Error(400, "事件游标无效"))
		return
	}
	id, err := strconv.ParseUint(c.DefaultQuery("id", "0"), 10, 32)
	collection := c.Query("collection_id")
	if err != nil || (id == 0) == (collection == "") || len(collection) > 32 {
		c.JSON(400, response.Error(400, "指定单个文件或集合"))
		return
	}
	result, err := service.AdminShareEvents(h.db, uint(id), collection, before)
	if err != nil {
		c.JSON(500, response.Error(500, "读取分享事件失败"))
		return
	}
	c.JSON(200, response.Success(result))
}
