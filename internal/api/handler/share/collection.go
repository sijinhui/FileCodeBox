package share

import (
	"archive/zip"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"

	"filecodebox/internal/api/download"
	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"filecodebox/pkg/validator"
)

func (h *SelectHandler) InitCollection(c *httpx.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128*1024)
	var input service.CollectionInput
	if err := upload.Bind(c, &input, "files", "expire_value", "expire_style", "public_note"); err != nil {
		c.JSON(400, response.Error(400, "集合清单格式错误"))
		return
	}
	result, err := service.InitCollection(c.Request.Context(), h.db, h.cfgMgr.Get(), h.storage, input)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *SelectHandler) CurrentCollection(c *httpx.Context) {
	result, err := service.CurrentCollection(c.Request.Context(), h.db)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *SelectHandler) PublishCollection(c *httpx.Context) {
	var req upload.PublicNoteRequest
	if err := upload.BindPublicNote(c, &req); err != nil {
		c.JSON(400, response.Error(400, "请求体格式错误"))
		return
	}
	result, err := service.PublishCollection(c.Request.Context(), h.db, h.cfgMgr.Get(), req.Notes()...)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *SelectHandler) CancelCollection(c *httpx.Context) {
	result, err := service.CancelCollection(c.Request.Context(), h.db, h.storage)
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *SelectHandler) SelectCollection(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.PublicCollection(h.db, c.Query("code"), c.Query("publication_id"))
	if err != nil {
		c.JSON(404, response.Error(404, "集合不存在或已过期"))
		return
	}
	c.JSON(200, response.Success(result))
}
func (h *SelectHandler) ManageCollection(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.ManagedCollection(h.db, c.GetHeader("X-Management-Token"))
	if err != nil {
		c.JSON(404, response.Error(404, service.ErrManagementCredential.Error()))
		return
	}
	c.JSON(200, response.Success(collectionManagement(result)))
}
func (h *SelectHandler) RevokeCollection(c *httpx.Context) {
	c.Header("Cache-Control", "no-store")
	result, err := service.RevokeManagedCollection(c.Request.Context(), h.db, h.storage, c.GetHeader("X-Management-Token"))
	if err != nil {
		upload.Error(c, err)
		return
	}
	c.JSON(200, response.Success(collectionManagement(result)))
}

// ZIP keeps one open member and reuses a buffer selected at admission. The
// bounded collection authority covers members not yet opened after expiry.
func (h *SelectHandler) CollectionZip(c *httpx.Context) {
	defer download.Begin(c, h.cfgMgr)()
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if c.GetHeader("Range") != "" {
		c.Status(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	read, err := service.OpenCollectionRead(c.Request.Context(), h.db, h.storage, c.Query("code"), c.Query("publication_id"), h.localRoot, h.cfgMgr.Get().CollectionZipConcurrency)
	if err != nil {
		download.Fail(c, err)
		return
	}
	defer read.Close()
	defer download.Observe(c, read.Context, read.TransferObservation())()
	defer download.Wrap(c, read.Context, true)()
	collection := read.Collection
	var writer *zip.Writer
	buffer := make([]byte, service.ZipBufferSize(collection.Members))
	for _, member := range collection.Members {
		err := func() error {
			file, err := read.OpenMember(h.storage, member.Position, h.localRoot)
			if err != nil {
				return err
			}
			defer file.Close()
			if err := file.Activate(); err != nil {
				return err
			}
			if writer == nil {
				c.Header("Content-Type", "application/zip")
				c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "collection-" + collection.Code + ".zip"}))
				writer = zip.NewWriter(c.Writer)
			}
			name := validator.SanitizeFilename(path.Base(strings.ReplaceAll(member.Name, "\\", "/")))
			entry, err := writer.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%02d-%s", member.Position+1, name), Method: zip.Store})
			if err != nil {
				return err
			}
			written, err := io.CopyBuffer(entry, io.LimitReader(file.Payload.Stream, member.Size+1), buffer)
			if err != nil {
				return err
			}
			if written != member.Size {
				return service.ErrDownloadChanged
			}
			return file.Context.Err()
		}()
		if err != nil {
			if writer == nil {
				download.Fail(c, err)
				return
			}
			slog.Warn(fmt.Sprintf("collection ZIP interrupted collection=%s", collection.ID))
			// Never finish a partial archive or append a JSON success envelope.
			panic(http.ErrAbortHandler)
		}
	}
	if writer == nil {
		download.Fail(c, service.ErrFileNotFound)
		return
	}
	if err := writer.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
}

type collectionManagementStatus struct {
	ID string `json:"id"`
	*model.ShareManagement
}

func collectionManagement(result *service.CollectionStatus) *collectionManagementStatus {
	return &collectionManagementStatus{ID: result.ID, ShareManagement: &model.ShareManagement{
		Code: result.Code, Name: fmt.Sprintf("%d files", len(result.Members)), State: result.State,
		UsedCount: result.UsedCount, ExpiredCount: -1, ExpiredAt: result.ExpiredAt, CleanupPending: result.CleanupPending, RetainUntil: &result.RetainUntil}}
}
