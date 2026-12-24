package router_test

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filecodebox/internal/api/router"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var uploadHTTPIP atomic.Uint32

type uploadHTTPApp struct {
	engine *httpx.Engine
	db     *gorm.DB
	cfg    *config.ConfigManager
	ip     string
	driver *local.Driver
}

func newUploadHTTPApp(t *testing.T) *uploadHTTPApp {
	return newUploadHTTPAppAt(t, "/", nil)
}

func newUploadHTTPAppAt(t *testing.T, basePath string, decorate func(storage.Driver) storage.Driver) *uploadHTTPApp {
	t.Helper()
	root := t.TempDir()
	db, err := repository.InitDB(filepath.Join(root, "upload.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.Logger = logger.Default.LogMode(logger.Silent)
	conn, _ := db.DB()
	t.Cleanup(func() { _ = conn.Close() })
	cfg := config.DefaultDynamicConfig()
	cfg.AdminToken, cfg.JWTSecret = "upload-fixture-admin", "upload-fixture-secret"
	cfg.EnableChunk, cfg.OpenUpload, cfg.UploadCount = 1, 1, 1000
	mgr := config.NewConfigManager(cfg)
	static := config.DefaultStaticConfig()
	static.Server.BasePath = basePath
	static.Storage.Local.RootPath = filepath.Join(root, "files")
	static.Storage.Local.TempPath = filepath.Join(root, "parts")
	static.Storage.Local.DataRoot = root
	driver, err := local.NewDriver(static.GetLocalRoot(), static.Storage.Local.TempPath)
	if err != nil {
		t.Fatal(err)
	}
	engine := httpx.New()
	var effective storage.Driver = driver
	if decorate != nil {
		effective = decorate(driver)
	}
	if err := router.SetupRouter(engine, db, mgr, effective, static, time.Now()); err != nil {
		t.Fatal(err)
	}
	return &uploadHTTPApp{engine: engine, db: db, cfg: mgr, driver: driver, ip: fmt.Sprintf("[2001:db8:2::%x]:1234", uploadHTTPIP.Add(1))}
}

func uploadHTTPCapability(t *testing.T) string {
	t.Helper()
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("v2.%d.%x", time.Now().UnixMilli(), secret)
}

func (a *uploadHTTPApp) call(method, path, credential, contentType string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	req.RemoteAddr = a.ip
	if credential != "" {
		req.Header.Set("X-Upload-Protocol", "2")
		req.Header.Set("X-Upload-Token", credential)
	}
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	a.engine.ServeHTTP(rec, req)
	return rec
}

func uploadHTTPStatus(t *testing.T, rec *httptest.ResponseRecorder) service.UploadStatusResult {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Detail service.UploadStatusResult `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("upload result can be cached")
	}
	return body.Detail
}

func (a *uploadHTTPApp) init(t *testing.T, credential string) service.UploadStatusResult {
	t.Helper()
	return uploadHTTPStatus(t, a.call("POST", "/chunk/upload/init/", credential, "application/json",
		strings.NewReader(`{"file_name":"http.txt","file_size":6,"chunk_size":4,"file_hash":"same"}`)))
}

type observedUploadBody struct{ reads int }

func (r *observedUploadBody) Read(p []byte) (int, error) { r.reads++; return 0, io.EOF }

func (a *uploadHTTPApp) part(t *testing.T, id, capability string, index int, data string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("chunk", "part")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return a.call("POST", fmt.Sprintf("/chunk/upload/chunk/%s/%d", id, index), capability, writer.FormDataContentType(), &body)
}

func TestChunkHTTPRejectsForeignAndLegacyRequestsBeforeBody(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner, stranger := uploadHTTPCapability(t), uploadHTTPCapability(t)
	init := a.init(t, owner)
	other := a.init(t, stranger)
	if init.UploadID == other.UploadID {
		t.Fatal("same fingerprint adopted another visitor's upload")
	}
	for _, tc := range []struct {
		label, method, path, credential string
		want                            int
	}{
		{"legacy", "POST", "/chunk/upload/chunk/" + init.UploadID + "/0", "", 426},
		{"foreign body", "POST", "/chunk/upload/chunk/" + init.UploadID + "/0", stranger, 403},
		{"foreign status", "GET", "/chunk/upload/status/" + init.UploadID, stranger, 403},
		{"foreign cancel", "DELETE", "/chunk/upload/" + init.UploadID, stranger, 403},
		{"first part required", "POST", "/chunk/upload/chunk/" + init.UploadID + "/1", owner, 409},
		{"invalid index", "POST", "/chunk/upload/chunk/" + init.UploadID + "/100", owner, 400},
	} {
		t.Run(tc.label, func(t *testing.T) {
			body := &observedUploadBody{}
			rec := a.call(tc.method, tc.path, tc.credential, "multipart/form-data; boundary=unread", body)
			if rec.Code != tc.want || body.reads != 0 {
				t.Fatalf("status=%d, body reads=%d: %s", rec.Code, body.reads, rec.Body.String())
			}
			var payload struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Error == "" {
				t.Fatal("missing machine-readable error")
			}
		})
	}
	lookup := uploadHTTPStatus(t, a.call("GET", "/api/ext/uploads/current", owner, "", nil))
	if lookup.UploadID != init.UploadID {
		t.Fatal("lost init reply cannot be recovered by capability")
	}
	if rec := a.part(t, init.UploadID, owner, 0, "abc"); rec.Code != 400 {
		t.Fatalf("short part accepted: %s", rec.Body.String())
	}
	for i, data := range []string{"abcd", "ef"} {
		if rec := a.part(t, init.UploadID, owner, i, data); rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	foreign := a.call("POST", "/chunk/upload/complete/"+init.UploadID, stranger, "application/json", strings.NewReader(`{}`))
	if foreign.Code != 403 {
		t.Fatalf("foreign complete: %s", foreign.Body.String())
	}
}

func TestChunkHTTPReplayAndRevokedGuestPolicy(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	init := a.init(t, owner)
	for i, data := range []string{"abcd", "ef"} {
		if rec := a.part(t, init.UploadID, owner, i, data); rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	if _, err := a.cfg.Update(map[string]interface{}{"enable_chunk": 0}); err != nil {
		t.Fatal(err)
	}
	result := uploadHTTPStatus(t, a.call("POST", "/chunk/upload/complete/"+init.UploadID, owner, "application/json", strings.NewReader(`{"expire_value":1,"expire_style":"day"}`)))
	if result.State != service.UploadReady || result.Code == "" || result.ExpiredAt == nil {
		t.Fatalf("invalid result: %+v", result)
	}
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 0}); err != nil {
		t.Fatal(err)
	}
	again := uploadHTTPStatus(t, a.call("POST", "/chunk/upload/complete/"+init.UploadID, owner, "application/json", strings.NewReader(`{"expire_value":2,"expire_style":"day"}`)))
	if again.Code != result.Code || !again.ExpiredAt.Equal(*result.ExpiredAt) {
		t.Fatal("replay changed the result after guest authorization expired")
	}
	var count int64
	if err := a.db.Model(&model.FileCode{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("publication count=%d, %v", count, err)
	}
	if _, err := a.cfg.Update(map[string]interface{}{"enable_chunk": 1, "open_upload": 1}); err != nil {
		t.Fatal(err)
	}
	secondOwner := uploadHTTPCapability(t)
	second := a.init(t, secondOwner)
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 0}); err != nil {
		t.Fatal(err)
	}
	if rec := a.part(t, second.UploadID, secondOwner, 0, "abcd"); rec.Code != 403 {
		t.Fatal("revoked guest can still write")
	}
	if rec := a.call("POST", "/chunk/upload/complete/"+second.UploadID, secondOwner, "application/json", strings.NewReader(`{}`)); rec.Code != 403 {
		t.Fatal("revoked guest can still publish")
	}
	uploadHTTPStatus(t, a.call("GET", "/chunk/upload/status/"+second.UploadID, secondOwner, "", nil))
	cancelled := uploadHTTPStatus(t, a.call("DELETE", "/chunk/upload/"+second.UploadID, secondOwner, "", nil))
	if cancelled.State != service.UploadCancelled {
		t.Fatalf("owner cannot cancel: %+v", cancelled)
	}
}

func TestChunkHTTPInitializationRetriesAreRateLimited(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	for i := 0; i < 30; i++ {
		a.init(t, owner)
	}
	body := &observedUploadBody{}
	limited := a.call("POST", "/chunk/upload/init/", owner, "application/json", body)
	if limited.Code != 429 || limited.Header().Get("Retry-After") == "" || body.reads != 0 {
		t.Fatalf("unbounded retries: %d %s", limited.Code, limited.Body.String())
	}
	var sessions int64
	if err := a.db.Model(&model.UploadSession{}).Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("retries created %d sessions: %v", sessions, err)
	}
}

func TestChunkHTTPCancelWithoutInitReplyPreventsLateInitialization(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	cancelled := uploadHTTPStatus(t, a.call("DELETE", "/api/ext/uploads/current", owner, "", nil))
	if cancelled.State != service.UploadCancelled {
		t.Fatal("initialization cancellation was not durable")
	}
	late := a.call("POST", "/chunk/upload/init/", owner, "application/json", strings.NewReader(`{"file_name":"late.txt","file_size":6,"chunk_size":4}`))
	if late.Code != 410 {
		t.Fatalf("late init created a cancelled upload: %d %s", late.Code, late.Body.String())
	}
	var count int64
	if err := a.db.Model(&model.StorageReservation{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("cancel-before-init reserved capacity")
	}
	status := uploadHTTPStatus(t, a.call("GET", "/api/ext/uploads/current", owner, "", nil))
	if status.State != service.UploadCancelled {
		t.Fatal("late request changed terminal state")
	}
}
