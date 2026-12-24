package download

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/api/urls"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/internal/transfer"
	"filecodebox/pkg/response"
)

func failure(err error) (int, string, string) {
	switch {
	case errors.Is(err, service.ErrCollectionNotReady):
		return 409, err.Error(), "COLLECTION_NOT_READY"
	case errors.Is(err, service.ErrDownloadCredential):
		return 403, err.Error(), "DOWNLOAD_CREDENTIAL_INVALID"
	case errors.Is(err, service.ErrDownloadExpired):
		return 410, err.Error(), "DOWNLOAD_CLAIM_EXPIRED"
	case errors.Is(err, service.ErrDownloadChanged):
		return 409, err.Error(), "DOWNLOAD_CONTENT_CHANGED"
	case errors.Is(err, service.ErrFileRevoked):
		return 410, err.Error(), "SHARE_REVOKED"
	case errors.Is(err, service.ErrDownloadBusy):
		return 429, err.Error(), "DOWNLOAD_BUSY"
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, service.ErrFileNotFound), errors.Is(err, service.ErrFileExpired):
		return 404, "文件不存在或已过期", "DOWNLOAD_NOT_FOUND"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return 408, "下载传输已取消或超过时限", "DOWNLOAD_TIMEOUT"
	default:
		return 502, "存储暂时不可用，请稍后重试", "DOWNLOAD_TEMPORARY_FAILURE"
	}
}

func writeFailure(w http.ResponseWriter, err error) {
	status, message, code := failure(err)
	for _, name := range []string{"Content-Length", "Content-Range", "Content-Disposition", "ETag", "Last-Modified", "Accept-Ranges"} {
		w.Header().Del(name)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if status == 429 {
		w.Header().Set("Retry-After", "1")
	}
	body := response.Error(status, message)
	body.ErrorCode = code
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Fail distinguishes a missing object from a temporarily unavailable backend.
func Fail(c *httpx.Context, err error) { writeFailure(c.Writer, err) }

// bodyGate delays consumption until ServeContent has validated preconditions,
// selected its range response and is about to send a successful body header.
type bodyGate struct {
	http.ResponseWriter
	method   string
	activate func() error
	sent     bool
	blocked  error
}

func (w *bodyGate) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *bodyGate) WriteHeader(status int) {
	if w.sent {
		return
	}
	if status < 200 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.sent = true
	if w.method != http.MethodHead && (status == 200 || status == 206) && w.activate != nil {
		if err := w.activate(); err != nil {
			w.blocked = err
			writeFailure(w.ResponseWriter, err)
			return
		}
	}
	w.ResponseWriter.WriteHeader(status)
}
func (w *bodyGate) Write(data []byte) (int, error) {
	if !w.sent {
		w.WriteHeader(200)
	}
	if w.blocked != nil {
		return 0, w.blocked
	}
	return w.ResponseWriter.Write(data)
}

func readHeaders(c *httpx.Context, read *service.FileRead) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if read.Access != nil {
		c.Header("X-Claim-Token", read.Access.Token)
		c.Header("X-Claim-Expires", read.Access.Claim.ExpiresAt.UTC().Format(time.RFC3339Nano))
		c.Header("Content-Location", urls.AppPath(c, service.DownloadClaimURL(read.Access)))
	}
}

func withRead(c *httpx.Context, read *service.FileRead, limited bool, send func()) {
	defer read.Close()
	mode := "file"
	if !limited {
		mode = "text"
		if read.File.Text == nil {
			mode = "link"
		}
	}
	defer Observe(c, read.Context, read.TransferObservation(mode, c.GetHeader("Range") != ""))()
	c.Request = c.Request.WithContext(read.Context)
	readHeaders(c, read)
	if transfer.FromContext(read.Context) != nil {
		defer Wrap(c, read.Context, limited)()
		send()
		return
	}
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(read.Deadline)
	interrupted := make(chan struct{})
	stop := context.AfterFunc(read.Context, func() { _ = controller.SetWriteDeadline(time.Now()); close(interrupted) })
	defer func() {
		if !stop() {
			<-interrupted
		}
		_ = controller.SetWriteDeadline(time.Time{})
	}()
	send()
}

func SendRead(c *httpx.Context, read *service.FileRead) {
	withRead(c, read, true, func() { sendPayload(c, read.Payload, read.Activate) })
}

// SendReadJSON preserves the text download envelope. HEAD and conditional GETs
// still avoid consumption, and the same credential can replay a lost body.
func SendReadJSON(c *httpx.Context, read *service.FileRead, value interface{}) {
	SendReadJSONBuild(c, read, func() (interface{}, error) { return value, nil })
}

func SendReadJSONBuild(c *httpx.Context, read *service.FileRead, build func() (interface{}, error)) {
	withRead(c, read, false, func() {
		c.Header("ETag", read.Payload.Headers["ETag"])
		c.Header("Accept-Ranges", "none")
		if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && conditionalStatus(c.Writer, c.Request, read.Payload.ModTime) {
			return
		}
		if c.Request.Method == http.MethodHead {
			c.Status(200)
			return
		}
		if c.Request.Header.Get("Range") != "" {
			c.Status(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if err := read.Activate(); err != nil {
			Fail(c, err)
			return
		}
		value, err := build()
		if err != nil {
			Fail(c, err)
			return
		}
		c.JSON(200, response.Success(value))
	})
}

// Send serves administrator-independent payloads that have no retrieval quota.
func Send(c *httpx.Context, file *storage.StoredDownload) {
	defer file.Close()
	sendPayload(c, file, nil)
}

func sendPayload(c *httpx.Context, file *storage.StoredDownload, activate func() error) {
	for key, value := range file.Headers {
		c.Header(key, value)
	}
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Filename}))
	if file.MediaType != "" {
		c.Header("Content-Type", file.MediaType)
	}
	writer := &bodyGate{ResponseWriter: c.Writer, method: c.Request.Method, activate: activate}
	requestedRange := c.Request.Header.Get("Range")
	if len(requestedRange) > 8192 || strings.Count(requestedRange, ",") >= 16 {
		c.Header("Content-Range", fmtRangeSize(file.ContentSize))
		writer.WriteHeader(416)
		return
	}
	if seeker, ok := file.Stream.(io.ReadSeeker); ok {
		http.ServeContent(writer, c.Request, file.Filename, file.ModTime, seeker)
		return
	}
	c.Header("Accept-Ranges", "none")
	if conditionalStatus(writer, c.Request, file.ModTime) {
		return
	}
	if requestedRange != "" {
		c.Header("Content-Range", fmtRangeSize(file.ContentSize))
		writer.WriteHeader(416)
		return
	}
	if file.ContentSize >= 0 {
		c.Header("Content-Length", strconv.FormatInt(file.ContentSize, 10))
	}
	writer.WriteHeader(200)
	if c.Request.Method != http.MethodHead && writer.blocked == nil {
		if _, err := io.Copy(writer, file.Stream); err != nil {
			c.Set("download.send-failed", true)
		}
	}
}
func fmtRangeSize(size int64) string { return "bytes */" + strconv.FormatInt(size, 10) }

func etagMatches(list, etag string, weak bool) bool {
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "*" {
			return true
		}
		candidate, target := item, etag
		if weak {
			candidate = strings.TrimPrefix(candidate, "W/")
			target = strings.TrimPrefix(target, "W/")
		}
		if candidate == target && candidate != "" && (weak || !strings.HasPrefix(candidate, "W/")) {
			return true
		}
	}
	return false
}

// Sequential cloud streams cannot seek, but retain HTTP validation and HEAD
// behavior. Range remains explicitly unavailable until each driver is adapted.
func conditionalStatus(w http.ResponseWriter, r *http.Request, modified time.Time) bool {
	etag := w.Header().Get("ETag")
	if !modified.IsZero() {
		w.Header().Set("Last-Modified", modified.UTC().Format(http.TimeFormat))
	}
	if value := r.Header.Get("If-Match"); value != "" {
		if !etagMatches(value, etag, false) {
			w.WriteHeader(412)
			return true
		}
	} else if value := r.Header.Get("If-Unmodified-Since"); value != "" && !modified.IsZero() {
		if cutoff, err := http.ParseTime(value); err == nil && modified.Truncate(time.Second).After(cutoff) {
			w.WriteHeader(412)
			return true
		}
	}
	if value := r.Header.Get("If-None-Match"); value != "" {
		if etagMatches(value, etag, true) {
			w.WriteHeader(304)
			return true
		}
	} else if value := r.Header.Get("If-Modified-Since"); value != "" && !modified.IsZero() {
		if cutoff, err := http.ParseTime(value); err == nil && !modified.Truncate(time.Second).After(cutoff) {
			w.WriteHeader(304)
			return true
		}
	}
	return false
}
