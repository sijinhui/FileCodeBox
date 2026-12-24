package router

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"

	"filecodebox/internal/api/httpx"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open sqlite in-memory db: %v", err)
	}
	if err := db.AutoMigrate(&model.KeyValue{}, &model.FileCode{}, &model.ShareManagement{}, &model.PickupReservation{}, &model.Collection{}, &model.CollectionMember{}, &model.UploadChunk{}, &model.PresignUploadSession{}, &model.StorageReservation{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStaticAndSPARouting(t *testing.T) {
	db := setupTestDB(t)

	dynCfg := config.DefaultDynamicConfig()
	dynCfg.AdminToken = "scrypt$sampletoken123" // 已初始化状态
	dynCfg.Name = "Test Custom Portal"
	dynCfg.Description = "SEO Description 123"
	cfgMgr := config.NewConfigManager(dynCfg)

	staticCfg := config.DefaultStaticConfig()
	r := httpx.New()
	if err := SetupRouter(r, db, cfgMgr, nil, staticCfg, time.Now()); err != nil {
		t.Fatal(err)
	}

	// 1. GET / 渲染嵌入的 index.html 并替换 SEO 变量
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for index.html, got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "<title>Test Custom Portal</title>") {
		t.Errorf("expected title to be replaced in index.html, got %s", body)
	}
	if !strings.Contains(body, `content="SEO Description 123"`) {
		t.Errorf("expected description to be replaced in index.html")
	}

	// 2. GET /assets/DingTalk-CT5a5scH.ttf 应该正确返回二进制字体资源
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/DingTalk-CT5a5scH.ttf", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for embedded asset, got %d", w.Code)
	}
	if w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("expected cache-control header on assets, got %s", w.Header().Get("Cache-Control"))
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on embedded asset")
	}
	assetBytes := w.Body.Len()
	if assetBytes == 0 {
		t.Fatalf("expected non-empty embedded asset body")
	}

	// 2b. If-None-Match 命中同一 ETag 应直接返回 304 且不重复传输正文
	w304 := httptest.NewRecorder()
	req304 := httptest.NewRequest(http.MethodGet, "/assets/DingTalk-CT5a5scH.ttf", nil)
	req304.Header.Set("If-None-Match", etag)
	r.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified || w304.Body.Len() != 0 {
		t.Fatalf("expected 304 empty body on matching ETag, got status=%d len=%d", w304.Code, w304.Body.Len())
	}

	// 3. SPA 路由兜底：浏览器导航至 /#/admin 或未知前端路径 (例如 /manage/settings)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/manage/settings", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for SPA HTML fallback, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "<title>Test Custom Portal</title>") {
		t.Errorf("expected index.html fallback for SPA navigation")
	}

	// 4. API 客户端请求未知资源应返回 404 JSON
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/non_existent", nil)
	req.Header.Set("Accept", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for non-existent API route, got %d", w.Code)
	}
	var notFound map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &notFound)
	if notFound["code"] != float64(404) {
		t.Errorf("expected code 404 JSON response, got %v", notFound["code"])
	}
}

// Backend unit tests run on a clean checkout before the Vue build.
func init() {
	if _, err := fs.Stat(themeFiles, "themes/2024/index.html"); err == nil {
		return
	}
	fixture := fstest.MapFS{}
	for _, theme := range config.Themes() {
		fixture[theme.Key+"/index.html"] = &fstest.MapFile{Data: []byte(`<head><title>{{title}}</title><meta content="{{description}}"></head><div data-background="{{background}}"></div>`)}
		fixture[theme.Key+"/assets/DingTalk-CT5a5scH.ttf"] = &fstest.MapFile{Data: []byte("test asset")}
	}
	themeFiles = fixture
}
