package share

import (
	"errors"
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
	maxSize := min(h.cfgMgr.Get().UploadSize, int64(math.MaxInt64-64*1024))
	limit := maxSize + 64*1024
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
	form, err := upload.ReadFileForm(c.Request, maxSize)
	if err != nil {
		if errors.Is(err, service.ErrUploadSizePolicy) {
			upload.Error(c, err)
		} else {
			c.JSON(400, response.Error(400, upload.ErrForm.Error()))
		}
		return
	}
	defer form.Close()
	expireStyle, ok := form.Fields["expire_style"]
	if !ok {
		expireStyle = "day"
	}
	expireValue, err := strconv.Atoi(form.Fields["expire_value"])
	if err != nil || expireValue <= 0 {
		expireValue = 1
	}

	cfg := h.cfgMgr.Get()
	if form.Size > cfg.UploadSize {
		upload.Error(c, service.ErrUploadSizePolicy)
		return
	}

	sanitizedName := validator.SanitizeFilename(form.Name)
	if !validator.IsDeclaredTypeAllowed(sanitizedName, cfg.AllowedFileTypes) {
		c.JSON(403, response.Envelope{
			Code:    403,
			Message: "error",
			Detail:  validator.ErrDisallowedType.Error(),
		})
		return
	}

	fileStream := form.Content
	headerBytes := make([]byte, 64)
	n, _ := io.ReadFull(fileStream, headerBytes)
	_, _ = fileStream.Seek(0, io.SeekStart)

	contentType := form.ContentType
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
		form.Name,
		fileStream,
		form.Size,
		contentType,
		expireValue,
		expireStyle,
		form.Fields["public_note"],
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
