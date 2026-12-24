package share

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	"filecodebox/internal/api/handler/presign"
	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/config"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/response"
	"filecodebox/pkg/validator"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

type FileHandler struct {
	db      *gorm.DB
	cfgMgr  *config.ConfigManager
	storage storage.Driver
}

func NewFileHandler(db *gorm.DB, cfgMgr *config.ConfigManager, driver storage.Driver) *FileHandler {
	return &FileHandler{db: db, cfgMgr: cfgMgr, storage: driver}
}

var legacyFormIngress = make(chan struct{}, 2)

const legacyFormMemoryLimit = 8 * 1024 * 1024

// ShareFile 处理 POST /share/file/
func (h *FileHandler) ShareFile(c *httpx.Context) {
	if _, delivery := service.DeliveryAuthorizationFrom(c.Request.Context()); delivery {
		// The compatibility path uses the same negotiated proxy session. A
		// delivery request can never allocate a file by legacy form parsing.
		id := c.GetHeader("X-Upload-ID")
		if id == "" {
			body := response.Error(426, "寄件文件请先初始化代理上传会话，并通过 X-Upload-ID 和 X-Upload-Token 提交文件")
			body.ErrorCode = "UPLOAD_PROTOCOL_REQUIRED"
			c.JSON(426, body)
			return
		}
		c.Params = append(c.Params, httpx.Param{Key: "upload_id", Value: id})
		presign.NewPresignHandler(h.db, h.cfgMgr, h.storage).ProxyUpload(c)
		return
	}
	// The original clients send expiration fields after the file. Bound the
	// request by site policy and spool large parts to a temporary file.
	limit := min(h.cfgMgr.Get().UploadSize, int64(math.MaxInt64-64*1024)) + 64*1024
	if c.Request.ContentLength > limit {
		upload.Error(c, service.ErrUploadSizePolicy)
		return
	}
	select {
	case legacyFormIngress <- struct{}{}:
		defer func() { <-legacyFormIngress }()
	default:
		upload.Error(c, service.ErrUploadBusy)
		return
	}
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetReadDeadline(time.Now().Add(service.PresignTransferTimeout))
	defer controller.SetReadDeadline(time.Time{})
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	if err := c.Request.ParseMultipartForm(legacyFormMemoryLimit); err != nil {
		c.JSON(400, response.Error(400, "文件表单过大或格式错误，请使用新版上传页面"))
		return
	}
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if c.Request.MultipartForm == nil || len(c.Request.MultipartForm.File) != 1 || len(c.Request.MultipartForm.File["file"]) != 1 {
		c.JSON(400, response.Error(400, "每次请求只能上传一个文件"))
		return
	}
	for key, values := range c.Request.Form {
		if (key != "expire_style" && key != "expire_value" && key != "public_note") || len(values) != 1 {
			c.JSON(400, response.Error(400, "文件请求包含不支持的参数"))
			return
		}
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  "请选择需要上传的文件",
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

	// 校验单文件大小限制
	if fileHeader.Size > cfg.UploadSize {
		maxMB := float64(cfg.UploadSize) / (1024 * 1024)
		c.JSON(403, response.Envelope{
			Code:    403,
			Message: "error",
			Detail:  fmt.Sprintf("大小超过限制,最大为%.2f MB", maxMB),
		})
		return
	}

	sanitizedName := validator.SanitizeFilename(fileHeader.Filename)
	if !validator.IsDeclaredTypeAllowed(sanitizedName, cfg.AllowedFileTypes) {
		c.JSON(403, response.Envelope{
			Code:    403,
			Message: "error",
			Detail:  validator.ErrDisallowedType.Error(),
		})
		return
	}

	// 打开文件读取流与前 64 字节魔数进行类型校验
	fileStream, err := fileHeader.Open()
	if err != nil {
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  "打开上传文件流失败",
		})
		return
	}
	defer fileStream.Close()

	headerBytes := make([]byte, 64)
	n, _ := io.ReadFull(fileStream, headerBytes)
	_, _ = fileStream.Seek(0, io.SeekStart)

	contentType := fileHeader.Header.Get("Content-Type")
	if err := validator.ValidateFileMagic(sanitizedName, contentType, headerBytes[:n], cfg.AllowedFileTypes); err != nil {
		c.JSON(403, response.Envelope{
			Code:    403,
			Message: "error",
			Detail:  err.Error(),
		})
		return
	}

	if !validator.ValidateExpireStyle(expireStyle, cfg.ExpireStyle) {
		c.JSON(400, response.Envelope{
			Code:    400,
			Message: "error",
			Detail:  "过期时间类型错误",
		})
		return
	}

	code, retName, err := service.CreateFileShare(
		c.Request.Context(),
		h.db,
		cfg,
		h.storage,
		fileHeader.Filename,
		fileStream,
		fileHeader.Size,
		contentType,
		expireValue,
		expireStyle,
		c.PostForm("public_note"),
	)
	if err != nil {
		if errors.Is(err, service.ErrPublicNote) {
			upload.Error(c, err)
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
			"name": retName,
		},
	})
}
