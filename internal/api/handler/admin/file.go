package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"filecodebox/internal/api/download"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type FileHandler struct {
	db        *gorm.DB
	cfgMgr    *config.ConfigManager
	storage   storage.Driver
	localRoot string
}

func NewFileHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver, localRoot string) *FileHandler {
	return &FileHandler{
		db:        db,
		cfgMgr:    cfgMgr,
		storage:   driver,
		localRoot: localRoot,
	}
}

// ListFiles 处理 GET /admin/file/list
func (h *FileHandler) ListFiles(c *httpx.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "10"))
	keyword := strings.TrimSpace(c.Query("keyword"))
	status := strings.TrimSpace(c.Query("status"))
	fileType := strings.TrimSpace(c.Query("type"))
	health := strings.TrimSpace(c.Query("health"))
	sortBy := strings.TrimSpace(c.DefaultQuery("sort_by", "created_at"))
	sortOrder := strings.TrimSpace(c.DefaultQuery("sort_order", "desc"))

	var deliveryIDs []uint
	if raw, present := c.GetQuery("delivery_id"); present {
		id, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || id == 0 {
			c.JSON(400, response.Error(400, "寄件码 ID 无效"))
			return
		}
		deliveryIDs = []uint{uint(id)}
	}
	result, err := service.ListFiles(h.db, page, size, keyword, status, fileType, health, sortBy, sortOrder, deliveryIDs...)
	if err != nil {
		c.JSON(http.StatusInternalServerError, response.Error(500, "获取文件列表失败"))
		return
	}
	c.JSON(http.StatusOK, response.Success(result))
}

type IDRequest struct {
	ID uint `json:"id" form:"id"`
}

// GetFileDetail 处理 GET /admin/file/detail 与 POST /admin/file/detail
func (h *FileHandler) GetFileDetail(c *httpx.Context) {
	var fileID uint
	if c.Request.Method == http.MethodGet {
		idVal, _ := strconv.Atoi(c.Query("id"))
		fileID = uint(idVal)
	} else {
		var req IDRequest
		if err := c.ShouldBind(&req); err == nil {
			fileID = req.ID
		}
	}

	if fileID == 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "缺少文件 ID"))
		return
	}

	cfg := h.cfgMgr.Get()
	detail, err := service.GetFileDetail(h.db, fileID, cfg)
	if err != nil {
		c.JSON(http.StatusNotFound, response.Error(404, err.Error()))
		return
	}
	c.JSON(http.StatusOK, response.Success(detail))
}

// DeleteFile 处理 DELETE /admin/file/delete 单文件物理销毁
func (h *FileHandler) DeleteFile(c *httpx.Context) {
	var req IDRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "缺少文件 ID"))
		return
	}

	if err := service.DeleteFilePhysical(c.Request.Context(), h.db, h.storage, req.ID); err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success(nil))
}

type IDsRequest struct {
	IDs []uint `json:"ids" binding:"required"`
}

// BatchDeleteFiles 处理 DELETE /admin/file/batch-delete 与 POST /admin/file/batch-delete
func (h *FileHandler) BatchDeleteFiles(c *httpx.Context) {
	var req IDsRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "请选择要删除的文件"))
		return
	}

	result, err := service.BatchDeleteFiles(c.Request.Context(), h.db, h.storage, req.IDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success(result))
}

// OptionalString 区分缺省字段、显式 null 和实际字符串。
type OptionalString struct {
	Set   bool
	Value *string
}

func (p *OptionalString) UnmarshalJSON(data []byte) error {
	p.Set = true
	return json.Unmarshal(data, &p.Value)
}

func (p OptionalString) Pointer() *string {
	if !p.Set {
		return nil
	}
	if p.Value != nil {
		return p.Value
	}
	empty := ""
	return &empty
}

type UpdateFileRequest struct {
	ID           uint           `json:"id" binding:"required"`
	Code         *string        `json:"code"`
	Prefix       *string        `json:"prefix"`
	Suffix       *string        `json:"suffix"`
	ExpiredAt    OptionalString `json:"expired_at"`
	ExpiredCount *int           `json:"expired_count"`
}

// UpdateFile 处理 PATCH /admin/file/update
func (h *FileHandler) UpdateFile(c *httpx.Context) {
	var req UpdateFileRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	if err := service.UpdateFile(h.db, req.ID, req.Code, req.Prefix, req.Suffix, req.ExpiredAt.Pointer(), req.ExpiredCount); err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success("更新成功"))
}

type BatchUpdateFileRequest struct {
	IDs            []uint         `json:"ids" binding:"required"`
	ExpiredAt      OptionalString `json:"expired_at"`
	ExpiredCount   *int           `json:"expired_count"`
	ClearExpiredAt *bool          `json:"clear_expired_at"`
}

// BatchUpdateFiles 处理 PATCH /admin/file/batch-update 与 POST /admin/file/batch-update
func (h *FileHandler) BatchUpdateFiles(c *httpx.Context) {
	var req BatchUpdateFileRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "请选择要更新的文件"))
		return
	}

	clearExp := (req.ClearExpiredAt != nil && *req.ClearExpiredAt) || (req.ExpiredAt.Set && (req.ExpiredAt.Value == nil || *req.ExpiredAt.Value == ""))
	result, err := service.BatchUpdateFiles(h.db, req.IDs, req.ExpiredAt.Pointer(), req.ExpiredCount, clearExp)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success(result))
}

type PolicyActionRequest struct {
	ID            uint   `json:"id" binding:"required"`
	Action        string `json:"action" binding:"required"`
	DownloadLimit *int   `json:"download_limit"`
}

// PolicyAction 处理 PATCH /admin/file/policy-action 与 POST /admin/file/policy-action
func (h *FileHandler) PolicyAction(c *httpx.Context) {
	var req PolicyActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	result, err := service.ApplyFilePolicyAction(h.db, req.ID, req.Action, req.DownloadLimit)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success(result))
}

type BatchPolicyActionRequest struct {
	IDs           []uint `json:"ids" binding:"required"`
	Action        string `json:"action" binding:"required"`
	DownloadLimit *int   `json:"download_limit"`
}

// BatchPolicyAction 处理 PATCH /admin/file/batch-policy-action 与 POST /admin/file/batch-policy-action
func (h *FileHandler) BatchPolicyAction(c *httpx.Context) {
	var req BatchPolicyActionRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "请选择要更新的文件"))
		return
	}

	result, err := service.ApplyFilesPolicyAction(h.db, req.IDs, req.Action, req.DownloadLimit)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success(result))
}

type OptionalTags struct {
	Set   bool
	Value []string
}

func (t *OptionalTags) UnmarshalJSON(data []byte) error {
	t.Set = true
	if string(data) == "null" {
		t.Value = []string{}
		return nil
	}
	var values []string
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	t.Value = values
	return nil
}

type MetadataRequest struct {
	ID   uint           `json:"id"`
	Note OptionalString `json:"note"`
	Tags OptionalTags   `json:"tags"`
}

// UpdateMetadata 处理 PATCH /admin/file/metadata 与 POST /admin/file/metadata
func (h *FileHandler) UpdateMetadata(c *httpx.Context) {
	var req MetadataRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}
	if req.ID == 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "缺少文件 ID"))
		return
	}
	if !req.Note.Set && !req.Tags.Set {
		c.JSON(http.StatusBadRequest, response.Error(400, "请选择要更新的元数据"))
		return
	}

	meta, err := service.UpdateFileMetadata(h.db, req.ID, req.Note.Pointer(), req.Tags.Value, req.Note.Set, req.Tags.Set)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	// 重新拉取完整详情返回
	cfg := h.cfgMgr.Get()
	detail, _ := service.GetFileDetail(h.db, req.ID, cfg)
	if detail == nil {
		detail = map[string]interface{}{"metadata": meta}
	}
	c.JSON(http.StatusOK, response.Success(detail))
}

// ListViewPresets 处理 GET /admin/file/view-presets
func (h *FileHandler) ListViewPresets(c *httpx.Context) {
	result, err := service.ListViewPresets(h.db)
	if err != nil {
		c.JSON(http.StatusInternalServerError, response.Error(500, "获取视图预设失败"))
		return
	}
	c.JSON(http.StatusOK, response.Success(result))
}

type ViewPresetRequest struct {
	ID      string                 `json:"id"`
	Name    string                 `json:"name" binding:"required"`
	Filters map[string]interface{} `json:"filters"`
	Params  map[string]interface{} `json:"params"`
}

// SaveViewPreset 处理 POST /admin/file/view-presets 与 PATCH /admin/file/view-presets
func (h *FileHandler) SaveViewPreset(c *httpx.Context) {
	var req ViewPresetRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, response.Error(400, "参数格式错误"))
		return
	}

	filters := req.Filters
	if filters == nil {
		filters = req.Params
	}

	preset, err := service.SaveViewPreset(h.db, req.ID, req.Name, filters)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	action := "file.view_preset_create"
	if req.ID != "" {
		action = "file.view_preset_update"
	}
	_, _ = service.RecordAdminActivity(
		h.db,
		action,
		"view_preset",
		preset.ID,
		preset.Name,
		1,
		map[string]interface{}{"filters": filters},
	)

	c.JSON(http.StatusOK, response.Success(preset))
}

type DeleteViewPresetRequest struct {
	ID string `json:"id" binding:"required"`
}

// DeleteViewPreset 处理 DELETE /admin/file/view-presets 与 POST /admin/file/view-presets/delete
func (h *FileHandler) DeleteViewPreset(c *httpx.Context) {
	var req DeleteViewPresetRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.ID == "" {
		c.JSON(http.StatusBadRequest, response.Error(400, "请选择要删除的视图预设"))
		return
	}

	result, err := service.DeleteViewPreset(h.db, req.ID)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	_, _ = service.RecordAdminActivity(
		h.db,
		"file.view_preset_delete",
		"view_preset",
		req.ID,
		"",
		1,
		nil,
	)

	c.JSON(http.StatusOK, response.Success(result))
}

// PreviewFile 处理 GET /admin/file/preview
func (h *FileHandler) PreviewFile(c *httpx.Context) {
	idVal, _ := strconv.Atoi(c.Query("id"))
	if idVal <= 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "缺少文件 ID"))
		return
	}

	maxChars, _ := strconv.Atoi(c.DefaultQuery("max_chars", "4000"))
	result, err := service.PreviewFile(h.db, uint(idVal), maxChars)
	if err != nil {
		c.JSON(http.StatusBadRequest, adminFileError(err))
		return
	}

	c.JSON(http.StatusOK, response.Success(result))
}

// DownloadFile 处理 GET /admin/file/download 管理员下载
func (h *FileHandler) DownloadFile(c *httpx.Context) {
	defer download.Begin(c, h.cfgMgr)()
	idVal, _ := strconv.Atoi(c.Query("id"))
	if idVal <= 0 {
		c.JSON(http.StatusBadRequest, response.Error(400, "缺少文件 ID"))
		return
	}

	read, err := service.OpenAdminDownload(c.Request.Context(), h.db, h.storage, uint(idVal), h.localRoot)
	if err != nil {
		download.Fail(c, err)
		return
	}

	download.SendRead(c, read)
}

func adminFileError(err error) response.Envelope {
	body := response.Error(400, err.Error())
	if errors.Is(err, service.ErrCollectionMemberOperation) {
		body.ErrorCode = "COLLECTION_MEMBER_OPERATION"
	}
	return body
}
