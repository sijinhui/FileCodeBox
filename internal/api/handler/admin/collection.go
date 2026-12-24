package admin

import (
	"errors"
	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"gorm.io/gorm"
	"strconv"
)

func adminCollectionError(c *httpx.Context, err error) {
	status, code := 500, "COLLECTION_OPERATION_FAILED"
	if errors.Is(err, service.ErrAdminCollectionInput) {
		status, code = 400, "COLLECTION_INPUT_INVALID"
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		status, code = 404, "COLLECTION_NOT_FOUND"
	}
	body := response.Error(status, "集合操作未完成，请刷新后核实状态")
	body.ErrorCode = code
	c.JSON(status, body)
}

func (h *FileHandler) Collections(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	result, err := service.ListAdminCollections(h.db.WithContext(c.Request.Context()), page, size, c.Query("keyword"), c.Query("state"))
	if err != nil {
		adminCollectionError(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *FileHandler) Collection(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.AdminCollection(h.db.WithContext(c.Request.Context()), c.Query("id"))
	if err != nil {
		adminCollectionError(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *FileHandler) RevokeCollection(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	var input struct {
		ID string `json:"id"`
	}
	if err := upload.BindStrict(c, &input, "id"); err != nil {
		adminCollectionError(c, service.ErrAdminCollectionInput)
		return
	}
	result, err := service.RevokeAdminCollection(c.Request.Context(), h.db, h.storage, input.ID)
	if err != nil {
		adminCollectionError(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
